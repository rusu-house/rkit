import contextlib
import hashlib
import io
import json
import os
import select
import shutil
import signal
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

from runner import ROOT, claude, execute, repo, report, sandbox, stats  # noqa: E402
from runner.trial import Plumbing, Trial  # noqa: E402

FAKE_EVAL = '''
from runner.trial import Plumbing

def run(case, trial):
    if case.get("plumbing"):
        raise Plumbing("serving", "落ちた", retry=case["plumbing"] == "retry")
    if case.get("crash") == "run":
        raise RuntimeError("壊れた")
    return {"answer": case["answers"][trial.arm]}

def grade(case, observed):
    if case.get("crash") == "grade":
        raise ValueError("採点が壊れた")
    if case.get("record_only"):
        return {}
    return {"正解": observed["answer"] == case["want"], "短い": len(observed["answer"]) < 5}

def summarize(rows, cases):
    return [f"- {len(rows)} 回"]
'''


def assistant(content, parent=None, model="claude-opus-5-5", usage=None, mid="m1"):
    ev = {"type": "assistant", "message": {"id": mid, "model": model, "content": content}}
    if usage:
        ev["message"]["usage"] = usage
    if parent:
        ev["parent_tool_use_id"] = parent
    return ev


def skill(name):
    return {"type": "tool_use", "name": "Skill", "input": {"skill": name}}


class SummarizeTest(unittest.TestCase):
    def test_subagent_models_and_skills_are_kept_apart(self):
        s = claude.summarize([assistant([skill("rkit:pr")], parent="t1", model="claude-haiku-5-5", mid="m2"),
                              assistant([skill("rkit:code-review")])])
        self.assertEqual(s["models"], ["claude-opus-5-5"])
        self.assertEqual(s["sub_models"], ["claude-haiku-5-5"])
        self.assertEqual(s["skills"], ["rkit:code-review"])

    def test_last_snapshot_per_message_and_ordered_tool_results(self):
        events = [
            assistant([skill("review")], usage={"input_tokens": 2}),
            assistant([{"type": "tool_use", "name": "Task", "input": {"subagent_type": "reader"}}],
                      usage={"input_tokens": 7, "output_tokens": 3}),
            assistant([skill("nested")], parent="task", mid="child", usage={"input_tokens": 4}),
            {"type": "user", "message": {"content": [
                {"type": "tool_result", "content": [{"text": "one"}, "skip", {"text": "two"}]},
                {"type": "tool_result", "content": "値" * 4001},
            ]}},
        ]
        summary = claude.summarize(events)
        self.assertEqual(summary["usage"]["input_tokens"], 11)
        self.assertEqual(summary["usage"]["output_tokens"], 3)
        self.assertTrue(summary["usage_partial"])
        self.assertEqual(summary["skills"], ["review"])
        self.assertEqual(summary["agents"], ["reader"])
        self.assertEqual(summary["tool_calls"], 3)
        turns = summary["turns"]
        self.assertEqual([t["role"] for t in turns], ["tool_call"] * 3 + ["tool_result"] * 2)
        self.assertEqual(turns[3]["content"], "one\ntwo")
        self.assertEqual(turns[4]["content"], "値" * 4000)

    def test_result_usage_and_cost_win_over_stream_snapshots(self):
        s = claude.summarize([assistant([], usage={"output_tokens": 6}),
                              {"type": "result", "usage": {"input_tokens": 4, "output_tokens": 1021}, "total_cost_usd": 0.5}])
        self.assertEqual(s["usage"]["output_tokens"], 1021)
        self.assertFalse(s["usage_partial"])
        self.assertEqual(s["cost_usd"], 0.5)


@contextlib.contextmanager
def buffered_output():
    """タイマーが始まる前に最初の出力を待つ。読み取りはランナーに任せる。"""
    spawn = subprocess.Popen

    def ready(*args, **kwargs):
        child = spawn(*args, **kwargs)
        if select.select([child.stdout], [], [], 10)[0]:
            return child
        with child:
            child.kill()
        raise AssertionError("test process produced no output")

    with mock.patch.object(subprocess, "Popen", ready):
        yield


class CommandTest(unittest.TestCase):
    def test_mcp_servers_are_configured_and_allowed(self):
        with tempfile.TemporaryDirectory() as tmp:
            work = Path(tmp)
            cmd = claude.command(ROOT, work, "opus", 12, ["Bash", "Skill"], {"claude-artifacts": {"command": "x"}})
            at = cmd.index("--allowedTools")
            self.assertEqual(cmd[at - 2:at], ["--mcp-config", str(work / "mcp.json")])
            self.assertEqual(cmd[at + 1:], ["Bash", "Skill", "mcp__claude-artifacts"])
            self.assertIn("--plugin-dir", cmd)
            settings = json.loads((work / "settings.json").read_text())
            self.assertIn(str(Path.home() / ".claude/CLAUDE.md"), settings["claudeMdExcludes"])

    def test_hook_binary_sha_follows_the_hook_command(self):
        with tempfile.TemporaryDirectory() as tmp:
            plugin, binary = Path(tmp), Path(tmp) / "bin" / "rkit"
            binary.parent.mkdir()
            binary.write_bytes(b"x")
            (plugin / "claude/hooks").mkdir(parents=True)
            hooks = {"hooks": {"PreToolUse": [{"hooks": [{"type": "command", "command": '"$EVAL_TEST_BIN" pre-bash-guard'}]}]}}
            (plugin / "claude/hooks/hooks.json").write_text(json.dumps(hooks))
            with mock.patch.dict(os.environ, EVAL_TEST_BIN=str(binary)):
                self.assertEqual(claude.hook_binary_sha(plugin), hashlib.sha256(b"x").hexdigest())
            with mock.patch.dict(os.environ, EVAL_TEST_BIN=str(plugin / "missing")):
                self.assertIsNone(claude.hook_binary_sha(plugin))

    def test_stop_all_kills_running_children(self):
        import threading
        with tempfile.TemporaryDirectory() as tmp:
            done = []
            command = ["sh", "-c", "sleep 30"]
            prompt = "x" * (1 << 20)

            def run():
                done.append(claude.launch(command, prompt, tmp, None, Path(tmp), 60))

            worker = threading.Thread(target=run)
            writing = threading.Event()
            write = claude._write_prompt

            def signal_start(*args):
                writing.set()
                write(*args)

            try:
                with mock.patch.object(claude, "_write_prompt", signal_start):
                    worker.start()
                    try:
                        self.assertTrue(writing.wait(5))
                        self.assertTrue(claude.RUNNING)
                    finally:
                        claude.stop_all()
                        worker.join(10)
                self.assertFalse(worker.is_alive())
                self.assertEqual(len(done), 1)
                self.assertEqual(claude.RUNNING, set())
                with mock.patch.object(subprocess, "Popen") as start:
                    claude.launch(command, prompt, tmp, None, Path(tmp), 60)
                    start.assert_not_called()
            finally:
                claude.STOPPED.clear()

    def test_timeout_covers_writing_the_prompt(self):
        with tempfile.TemporaryDirectory() as tmp, buffered_output():
            cmd = ["sh", "-c", 'echo "{}"; exec sleep 4']
            events, stopped, _, expired = claude.launch(cmd, "x" * (1 << 20), tmp, None, Path(tmp),
                                                        0.5, stop=lambda event: True)
            self.assertEqual(events, [{}])
            self.assertIsNone(stopped)
            self.assertTrue(expired)
            self.assertFalse(claude.RUNNING)

    def test_unexpected_broken_pipe_is_not_a_timeout(self):
        with tempfile.TemporaryDirectory() as tmp:
            # Closing stdin while the child is alive isolates a broken pipe from
            # the macOS race between process exit and process group cleanup.
            cmd = ["sh", "-c", "exec 0<&-; exec sleep 10"]
            with self.assertRaises(BrokenPipeError):
                claude.launch(cmd, "x" * (1 << 20), tmp, None, Path(tmp), 5)
            self.assertFalse(claude.RUNNING)

    def test_permission_error_is_ignored_only_after_the_child_exits(self):
        proc = mock.Mock()
        with mock.patch.object(os, "killpg", side_effect=PermissionError):
            proc.poll.return_value = None
            with self.assertRaises(PermissionError):
                claude._signal_group(proc, signal.SIGKILL)
            proc.poll.return_value = 1
            claude._signal_group(proc, signal.SIGKILL)

    def test_only_cancellation_allows_a_truncated_last_character(self):
        script = r"printf '{}\n\343\201'"
        with tempfile.TemporaryDirectory() as tmp, buffered_output():
            work = Path(tmp)
            with self.assertRaises(UnicodeDecodeError):
                claude.launch(["sh", "-c", script], "", tmp, None, work, 5)
            cmd = ["sh", "-c", script + "; exec sleep 4"]
            for timeout in (True, False):
                with self.subTest(timeout=timeout):
                    try:
                        events, stopped, _, expired = claude.launch(
                            cmd, "x" * (1 << 20) if timeout else "", tmp, None, work,
                            0.5 if timeout else 5, stop=lambda event: claude.stop_all())
                        self.assertEqual(events, [{}])
                        self.assertEqual((work / "stream.jsonl").read_text(), "{}\n")
                        self.assertIsNone(stopped)
                        self.assertEqual(expired, timeout)
                        self.assertEqual(claude.STOPPED.is_set(), not timeout)
                    finally:
                        claude.STOPPED.clear()

    def test_keeps_raw_lines_but_returns_only_valid_events(self):
        with tempfile.TemporaryDirectory() as tmp:
            output = 'notice\n{"n":1}\n\n{"n":2}'
            cmd = ["sh", "-c", 'printf "%s" "$1"', "emit", output]
            events, stopped, _, expired = claude.launch(cmd, "", tmp, None, Path(tmp), 5)
            self.assertEqual((Path(tmp) / "stream.jsonl").read_text(), output)
            self.assertEqual(events, [{"n": 1}, {"n": 2}])
            self.assertIsNone(stopped)
            self.assertFalse(expired)

    def test_launch_closes_pipes_and_reaps_child(self):
        for mode in ("normal", "stop", "error"):
            with self.subTest(mode=mode):
                self.check_cleanup(mode)

    def check_cleanup(self, mode):
        real = subprocess.Popen
        with tempfile.TemporaryDirectory() as tmp:
            children = []

            def capture(*args, **kwargs):
                children.append(real(*args, **kwargs))
                return children[-1]

            def check(event):
                if mode == "error":
                    raise ValueError("stop failed")
                return mode == "stop"

            cmd = ["sh", "-c", 'cat >/dev/null; echo "{}"' + ("" if mode == "normal" else "; sleep 10")]
            with mock.patch.object(subprocess, "Popen", side_effect=capture):
                if mode == "error":
                    with self.assertRaisesRegex(ValueError, "stop failed"):
                        claude.launch(cmd, "hello", tmp, None, Path(tmp), 4, check)
                else:
                    events, stopped, _, expired = claude.launch(cmd, "hello", tmp, None, Path(tmp), 4, check)
                    self.assertEqual(events, [{}])
                    self.assertEqual(stopped is not None, mode == "stop")
                    self.assertFalse(expired)
            proc, = children
            self.assertTrue(proc.stdin.closed and proc.stdout.closed)
            self.assertIsNotNone(proc.returncode)
            self.assertFalse(claude.RUNNING)

    def test_model_prefix(self):
        self.assertEqual(claude.model_prefix("opus"), "claude-opus")
        self.assertEqual(claude.model_prefix("claude-sonnet-5-5"), "claude-sonnet-5-5")
        self.assertEqual(claude.model_prefix("sonnet[1m]"), "claude-sonnet")

    def test_plugin_sha_covers_hooks_agents_and_skill_assets(self):
        with tempfile.TemporaryDirectory() as tmp:
            copy = Path(tmp) / "rkit"
            for d in ("shared", "claude", ".claude-plugin"):
                shutil.copytree(ROOT / d, copy / d)
            before = claude.plugin_sha(copy)
            for rel in ("claude/hooks/hooks.json", "shared/skills/docs/assets/doc-page.html",
                        "shared/agents/code-reviewer.md", ".claude-plugin/plugin.json"):
                path = copy / rel
                original = path.read_text()
                path.write_text(original + " ")
                self.assertNotEqual(claude.plugin_sha(copy), before, rel)
                path.write_text(original)


class TrialTest(unittest.TestCase):
    def trial(self, tmp, events, stopped_at=None, timed_out=False):
        t = Trial(tmp, ROOT, "after", "opus")
        launched = (events, stopped_at, 3.0, timed_out)
        return t, mock.patch.object(claude, "launch", return_value=launched)

    def test_result_is_returned_and_accounted(self):
        with tempfile.TemporaryDirectory() as tmp:
            t, launch = self.trial(tmp, [assistant([skill("rkit:pr")]),
                                         {"type": "result", "usage": {"input_tokens": 3}, "total_cost_usd": 0.25}])
            with launch:
                s = t.claude("依頼", tmp)
            self.assertFalse(s["stopped"])
            self.assertEqual(s["skills"], ["rkit:pr"])
            self.assertEqual(t.usage["input_tokens"], 3)
            self.assertEqual(t.cost_usd, 0.25)
            self.assertEqual(t.trace[1], {"role": "user", "content": "依頼"})

    def test_stopped_run_has_no_result_and_is_not_an_error(self):
        with tempfile.TemporaryDirectory() as tmp:
            t, launch = self.trial(tmp, [assistant([skill("rkit:pr")])], stopped_at=1.5)
            with launch:
                s = t.claude("依頼", tmp, stop=lambda ev: True)
            self.assertTrue(s["stopped"])
            self.assertIsNone(t.cost_usd)
            self.assertEqual(t.latency_s, 1.5)

    def test_timeout_takes_precedence_over_buffered_stop_event(self):
        with tempfile.TemporaryDirectory() as tmp, buffered_output():
            t = Trial(tmp, ROOT, "after", "opus")
            cmd = ["sh", "-c", 'echo "$1"; exec sleep 4', "trial", json.dumps(assistant([]))]
            with mock.patch.object(claude, "command", return_value=cmd), self.assertRaises(Plumbing) as err:
                t.claude("x" * (1 << 20), tmp, timeout=0.5, stop=lambda ev: True)
            self.assertEqual(err.exception.kind, "timeout")
            self.assertEqual(json.loads((Path(tmp) / "stream.jsonl").read_text()), assistant([]))

    def test_interrupted_diagnostics_are_not_decoded_as_a_service_failure(self):
        with tempfile.TemporaryDirectory() as tmp:
            t = Trial(tmp, ROOT, "after", "opus")
            cmd = ["sh", "-c", r"""printf '\343\201' >&2; echo '{}'; exec sleep 4"""]
            try:
                with mock.patch.object(claude, "command", return_value=cmd), self.assertRaises(Plumbing) as err:
                    t.claude("", tmp, timeout=5, stop=lambda ev: claude.stop_all())
                self.assertEqual(err.exception.kind, "interrupted")
                self.assertFalse(err.exception.retry)
                self.assertEqual((Path(tmp) / "stderr.txt").read_bytes(), b"\xe3\x81")
            finally:
                claude.STOPPED.clear()

    def test_service_diagnostics_remain_strict_after_normal_exit(self):
        with tempfile.TemporaryDirectory() as tmp:
            t, launch = self.trial(tmp, [])
            (Path(tmp) / "stderr.txt").write_bytes(b"\xe3\x81")
            with launch, self.assertRaises(UnicodeDecodeError):
                t.claude("", tmp)

    def test_plumbing_failures(self):
        cases = [
            ([assistant([])], None, True, "timeout", False),
            ([assistant([])], None, False, "serving", True),
            ([assistant([]), {"type": "result", "is_error": True, "subtype": "error_during_execution"}], None, False,
             "serving", True),
            ([assistant([], model="claude-sonnet-5-5"), {"type": "result"}], None, False, "model_mismatch", False),
        ]
        for events, stopped_at, timed_out, kind, retry in cases:
            with tempfile.TemporaryDirectory() as tmp:
                (Path(tmp) / "stderr.txt").write_text("")
                t, launch = self.trial(tmp, events, stopped_at, timed_out)
                with launch, self.assertRaises(Plumbing) as raised:
                    t.claude("依頼", tmp)
                self.assertEqual((raised.exception.kind, raised.exception.retry), (kind, retry))

    def test_turn_cap_is_not_an_error(self):
        with tempfile.TemporaryDirectory() as tmp:
            t, launch = self.trial(tmp, [assistant([]), {"type": "result", "is_error": True, "subtype": "error_max_turns"}])
            with launch:
                self.assertTrue(t.claude("依頼", tmp)["turn_cap_hit"])


class SandboxTest(unittest.TestCase):
    def test_child_env_keeps_auth_and_drops_nesting_git_and_github_vars(self):
        keep = {"CLAUDE_CODE_OAUTH_TOKEN": "x", "CLAUDE_CODE_USE_BEDROCK": "1", "ANTHROPIC_API_KEY": "x"}
        drop = {"CLAUDE_CODE_ENTRYPOINT": "cli", "CLAUDECODE": "1", "HERDR_ENV": "1", "GIT_DIR": "/elsewhere",
                "GH_TOKEN": "x", "GITHUB_TOKEN": "x", "RKIT_RUN_DIR": "/r"}
        with mock.patch.dict(os.environ, **keep, **drop), tempfile.TemporaryDirectory() as tmp:
            env = sandbox.child_env(Path(tmp))
        for k in keep:
            self.assertIn(k, env)
        for k in drop:
            self.assertNotIn(k, env)

    def test_child_cannot_reach_local_herdr_or_github(self):
        with tempfile.TemporaryDirectory() as tmp:
            work = Path(tmp)
            env = sandbox.child_env(work)
            self.assertTrue(env["HERDR_SOCKET_PATH"].startswith(str(work)))
            self.assertTrue(env["GH_CONFIG_DIR"].startswith(str(work)))
            for cmd in (["herdr", "pane", "list"], ["gh", "pr", "comment", "1", "--body", "x"]):
                self.assertEqual(subprocess.run(cmd, env=env, capture_output=True).returncode, 1)
            self.assertEqual((work / "herdr-calls.log").read_text(), "pane list\n")
            self.assertEqual((work / "gh-calls.log").read_text(), "pr comment 1 --body x\n")

    def test_fixture_and_child_git_ignore_user_config_and_hooks(self):
        with tempfile.TemporaryDirectory() as tmp:
            home = Path(tmp) / "home"
            hooks = home / "hooks"
            hooks.mkdir(parents=True)
            marker = Path(tmp) / "hook-ran"
            (hooks / "pre-commit").write_text(f"#!/bin/sh\ntouch {marker}\n")
            (hooks / "pre-commit").chmod(0o755)
            (home / ".gitconfig").write_text(f"[core]\n\thooksPath = {hooks}\n")
            with mock.patch.dict(os.environ, HOME=str(home)):
                os.environ.pop("GIT_CONFIG_GLOBAL", None)
                tree = repo.build({"commits": [("初版", {"a.txt": "a"})]}, Path(tmp) / "fx")
                self.assertFalse(marker.exists())
                env = sandbox.child_env(Path(tmp) / "fx")
                got = subprocess.run(["git", "config", "--get", "core.hooksPath"], cwd=tree, env=env, capture_output=True)
                self.assertEqual(got.returncode, 1)
                name = subprocess.run(["git", "config", "user.name"], cwd=tree, env=env, capture_output=True, text=True)
                self.assertEqual(name.stdout.strip(), "Fixture")


class RepoTest(unittest.TestCase):
    def test_outer_git_dir_is_not_touched(self):
        with tempfile.TemporaryDirectory() as tmp:
            outer = Path(tmp) / "outer"
            outer.mkdir()
            subprocess.run(["git", "init", "-q"], cwd=outer, check=True)
            with mock.patch.dict(os.environ, GIT_DIR=str(outer / ".git"), GIT_WORK_TREE=str(outer)):
                repo.build({"commits": [("初版", {"a.txt": "a"})], "worktree": {"a.txt": "b"}}, Path(tmp) / "run")
            log = subprocess.run(["git", "log", "--oneline"], cwd=outer, capture_output=True, text=True)
            self.assertNotEqual(log.returncode, 0, log.stdout)

    def test_branch_push_staged_worktree_untracked(self):
        spec = {"commits": [("初版", {"a.txt": "a", "b.txt": "b"})],
                "branch": ("feature/x", [("変更", {"a.txt": "a2"})]), "push_branch": True,
                "staged": {"b.txt": "b2"}, "worktree": {"a.txt": "a3"}, "untracked": {"c.txt": "c"}}
        with tempfile.TemporaryDirectory() as tmp:
            tree = repo.build(spec, tmp)

            def git(*args):
                result = subprocess.run(["git", *args], cwd=tree, capture_output=True, text=True, check=True)
                return result.stdout.rstrip()

            self.assertEqual(git("rev-parse", "--abbrev-ref", "@{u}"), "origin/feature/x")
            status = {line[3:]: line[:2] for line in git("status", "--porcelain").splitlines()}
            self.assertEqual(status, {"a.txt": " M", "b.txt": "M ", "c.txt": "??"})


class StatsTest(unittest.TestCase):
    def test_wilson(self):
        self.assertIsNone(stats.wilson(0, 0))
        p, lo, hi = stats.wilson(8, 10)
        self.assertEqual(p, 0.8)
        self.assertLess(lo, 0.8)
        self.assertGreater(hi, 0.8)
        self.assertLessEqual(hi, 1.0)

    def test_paired_diff_and_verdict(self):
        base = {f"c{i}": {0: False, 1: False} for i in range(20)}
        better = {f"c{i}": {0: True, 1: True} for i in range(20)}
        same = dict(base)
        self.assertEqual(stats.verdict(stats.paired_diff(base, better), [0, 0]), "改善")
        self.assertEqual(stats.verdict(stats.paired_diff(better, base), [0, 0]), "悪化")
        self.assertEqual(stats.verdict(stats.paired_diff(base, same), [0, 0]), "差なし")
        self.assertTrue(stats.verdict(stats.paired_diff(base, better), [0, 0.2]).startswith("判定不能"))
        self.assertTrue(stats.verdict(stats.paired_diff(base, {"other": {0: True}}), [0, 0]).startswith("判定不能"))

    def test_paired_diff_uses_only_cases_in_both(self):
        self.assertEqual(stats.paired_diff({"a": {0: False}, "b": {0: True}}, {"a": {0: True}}), (1.0, 1.0, 1.0, 1))

    def test_missing_reps_are_left_out_of_the_pair(self):
        base = {f"c{i}": {0: True, 1: False, 2: True} for i in range(20)}
        other = {f"c{i}": {0: True, 2: True} for i in range(20)}
        self.assertEqual(stats.paired_diff(base, other)[:3], (0.0, 0.0, 0.0))

    def test_few_cases_are_not_judged(self):
        base = {f"c{i}": {0: False} for i in range(9)}
        better = {f"c{i}": {0: True} for i in range(9)}
        self.assertEqual(stats.verdict(stats.paired_diff(base, better), [0, 0]),
                         "判定不能（比べられるケースが 9 件で、10 件に満たない）")

    def test_rounding_does_not_turn_a_zero_bound_into_a_verdict(self):
        counts = [(3, 0), (3, 2), (3, 0), (1, 2), (3, 3), (1, 0), (2, 3), (1, 1), (3, 0), (3, 3)]
        base = {f"c{i}": {r: r < b for r in range(3)} for i, (b, _) in enumerate(counts)}
        other = {f"c{i}": {r: r < o for r in range(3)} for i, (_, o) in enumerate(counts)}
        diff = stats.paired_diff(base, other)
        self.assertEqual(diff[2], 0)
        self.assertEqual(stats.verdict(diff, [0, 0]), "差なし")
        self.assertEqual(stats.verdict(stats.paired_diff(other, base), [0, 0]), "差なし")

    def test_one_case_flip_among_many_is_not_an_improvement(self):
        base = {f"c{i}": {0: True} for i in range(30)}
        base["c0"] = {0: False}
        other = {f"c{i}": {0: True} for i in range(30)}
        self.assertEqual(stats.verdict(stats.paired_diff(base, other), [0, 0]), "差なし")


class ExecuteTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        root = Path(self.tmp.name)
        evals = root / "evals"
        (evals / "runner").mkdir(parents=True)
        (evals / "run.py").write_text("")
        (evals / "fake").mkdir()
        (evals / "fake" / "eval.py").write_text(FAKE_EVAL)

        def answers(before, after):
            return {"before": before, "after": after}

        (evals / "fake" / "cases.json").write_text(json.dumps([
            {"id": "fixed", "want": "ok", "answers": answers("ng", "ok"), "tags": ["t"]},
            {"id": "kept", "want": "ok", "answers": answers("ok", "ok")},
            {"id": "long", "want": "okokok", "answers": answers("okokok", "okokok")},
            {"id": "flaky", "plumbing": "retry", "answers": answers("ok", "ok")},
            {"id": "crash", "crash": "run", "answers": answers("ok", "ok")},
            {"id": "bad-grade", "crash": "grade", "answers": answers("ok", "ok")},
            {"id": "note", "record_only": True, "answers": answers("x", "y")},
        ]))
        (evals / "fake" / "cases-heldout.json").write_text(json.dumps([
            {"id": "heldout-1", "want": "ok", "answers": answers("ng", "ng")}]))
        self.patches = [mock.patch.object(execute, "EVALS", evals),
                        mock.patch.object(execute, "FLOW_ROOT", root / "flow"),
                        mock.patch.object(execute, "APPROVED", root / "flow" / "approved.json"),
                        mock.patch.object(execute.claude, "plugin_sha", side_effect=lambda p: "sha-" + p.name),
                        mock.patch.object(execute.claude, "hook_binary_sha", return_value="rkit-sha"),
                        mock.patch.object(execute.claude, "version", return_value="test"),
                        mock.patch.object(claude.STOPPED, "wait", return_value=False),
                        mock.patch.object(execute, "_modules", {})]
        for p in self.patches:
            p.start()
        self.arms = {"before": root / "rkit-before", "after": root / "rkit-after"}
        self.opts = {"model": "opus", "reps": 2, "jobs": 2, "splits": ["train", "heldout"], "only": set(), "tag": ""}

    def tearDown(self):
        for p in reversed(self.patches):
            p.stop()
        self.tmp.cleanup()

    def quiet(self, fn, *args):
        buf = io.StringIO()
        with contextlib.redirect_stdout(buf):
            result = fn(*args)
        return result, buf.getvalue()

    def test_unapproved_harness_is_refused_and_approval_tracks_changes(self):
        with self.assertRaises(SystemExit):
            self.quiet(execute.start, ["fake"], self.arms, self.opts)
        self.quiet(execute.approve, ["fake"])
        execute.check_approved(["fake"])
        cases = execute.EVALS / "fake" / "cases.json"
        cases.write_text(cases.read_text().replace('"ng"', '"NG"', 1))
        with self.assertRaises(SystemExit):
            execute.check_approved(["fake"])

    def test_approval_and_refusal_do_not_run_eval_code(self):
        marker = execute.EVALS.parent / "imported"
        (execute.EVALS / "fake" / "eval.py").write_text(
            f'SHARED = ["other/data.py"]\nopen({str(marker)!r}, "w").close()\n' + FAKE_EVAL)
        (execute.EVALS / "other").mkdir()
        (execute.EVALS / "other" / "data.py").write_text("X = 1\n")
        with self.assertRaises(SystemExit):
            self.quiet(execute.start, ["fake"], self.arms, self.opts)
        self.quiet(execute.approve, ["fake"])
        execute.check_approved(["fake"])
        self.assertFalse(marker.exists())
        (execute.EVALS / "other" / "data.py").write_text("X = 2\n")
        with self.assertRaises(SystemExit):
            execute.check_approved(["fake"])

    def test_interrupt_while_submitting_starts_no_waiting_trial(self):
        self.quiet(execute.approve, ["fake"])
        real = execute.ThreadPoolExecutor

        class Interrupting(real):
            submitted = 0
            pools = []

            def __init__(self, *a, **k):
                super().__init__(*a, **k)
                Interrupting.pools.append(self)

            def submit(self, *a, **k):
                Interrupting.submitted += 1
                if Interrupting.submitted == 2:
                    raise KeyboardInterrupt
                return super().submit(*a, **k)
        try:
            with mock.patch.object(execute, "ThreadPoolExecutor", Interrupting), self.assertRaises(SystemExit):
                self.quiet(execute.start, ["fake"], self.arms, dict(self.opts, jobs=1))
            self.assertTrue(claude.STOPPED.is_set())
        finally:
            for pool in Interrupting.pools:
                pool.shutdown()
            claude.STOPPED.clear()

    def test_shared_declared_without_value_is_read_from_the_assignment(self):
        (execute.EVALS / "fake" / "eval.py").write_text('SHARED: list[str]\nSHARED = ["other/data.py"]\n' + FAKE_EVAL)
        self.assertEqual(execute.shared("fake"), ["other/data.py"])

    def test_annotated_shared_is_covered_by_approval(self):
        (execute.EVALS / "fake" / "eval.py").write_text('SHARED: list[str] = ["other/data.py"]\n' + FAKE_EVAL)
        (execute.EVALS / "other").mkdir()
        (execute.EVALS / "other" / "data.py").write_text("X = 1\n")
        self.quiet(execute.approve, ["fake"])
        (execute.EVALS / "other" / "data.py").write_text("X = 2\n")
        with self.assertRaises(SystemExit):
            execute.check_approved(["fake"])

    def test_no_matching_cases_is_refused(self):
        self.quiet(execute.approve, ["fake"])
        with self.assertRaises(SystemExit):
            self.quiet(execute.start, ["fake"], self.arms, dict(self.opts, only={"missing"}))
        self.assertEqual(list(execute.FLOW_ROOT.glob("2*")), [])

    def test_stopping_skips_trials_that_have_not_started(self):
        self.quiet(execute.approve, ["fake"])
        with mock.patch.object(claude, "STOPPED") as stopped:
            stopped.is_set.return_value = True
            out, _ = self.quiet(execute.start, ["fake"], self.arms, self.opts)
        self.assertEqual(execute.rows(out / "fake" / "results.jsonl"), [])

    def test_interruption_skips_grading_errors_and_retries(self):
        def interrupt(case, trial):
            claude.stop_all()
            if case["id"] == "serving":
                raise Plumbing("serving", "interrupted", retry=True)
            return {}

        root = Path(self.tmp.name)
        mod = execute.module("fake")
        with mock.patch.object(mod, "run", interrupt), mock.patch.object(mod, "grade") as grade:
            for key in ("serving", "partial"):
                try:
                    execute.one(root, "fake", "train", {"id": key}, 1, "before", self.arms["before"], "opus", root)
                    self.assertTrue(claude.STOPPED.is_set())
                    claude.STOPPED.wait.assert_not_called()
                    grade.assert_not_called()
                    self.assertFalse((root / "fake" / "errors.jsonl").exists())
                    self.assertFalse((root / "fake" / "results.jsonl").exists())
                finally:
                    claude.STOPPED.clear()

    def test_readme_and_tests_do_not_need_approval(self):
        self.quiet(execute.approve, ["fake"])
        (execute.EVALS / "fake" / "README.md").write_text("x")
        (execute.EVALS / "fake" / "test_eval.py").write_text("x")
        execute.check_approved(["fake"])

    def test_run_records_results_errors_traces_and_report(self):
        self.quiet(execute.approve, ["fake"])
        out, printed = self.quiet(execute.start, ["fake"], self.arms, self.opts)
        results = execute.rows(out / "fake" / "results.jsonl")
        errors = execute.rows(out / "fake" / "errors.jsonl")
        self.assertEqual(len(results), (4 + 1) * 2 * 2)
        fixed = [r for r in results if r["case"] == "fixed"]
        self.assertEqual({(r["arm"], r["pass"]) for r in fixed}, {("before", False), ("after", True)})
        self.assertEqual({r["checks"]["短い"] for r in results if r["case"] == "long"}, {False})
        self.assertEqual({r["pass"] for r in results if r["case"] == "note"}, {None})
        self.assertEqual({r["split"] for r in results if r["case"] == "heldout-1"}, {"heldout"})
        flaky = [e for e in errors if e["case"] == "flaky"]
        self.assertEqual(len(flaky), 3 * 2 * 2)
        self.assertEqual({e["kind"] for e in errors if e["case"] == "crash"}, {"eval_error"})
        self.assertEqual(len([e for e in errors if e["case"] == "crash"]), 2 * 2)
        self.assertEqual({e["kind"] for e in errors if e["case"] == "bad-grade"}, {"eval_error"})
        self.assertNotIn("heldout-1", printed)
        self.assertIn("fake after 保留ケース 不合格", printed)
        self.assertEqual({k for k in ("usage_partial", "turn_cap_hit", "models", "tool_calls") if k in results[0]},
                         {"usage_partial", "turn_cap_hit", "models", "tool_calls"})
        self.assertTrue((out / "fake" / "traces" / "after" / "fixed_rep0.json").exists())
        text = (out / "report.md").read_text()
        self.assertIn(text, printed)
        self.assertIn("| 学習用 | before | 2/6（33%）", text)
        self.assertIn("| 学習用 | after | 4/6（67%）", text)
        self.assertIn("判定不能（実行環境の失敗が多い）", text)
        self.assertNotIn("heldout-1", printed.replace(text, ""))
        self.assertIn("| 保留 | after | 0/2（0%）", text)
        self.assertIn("| 正解 | 4/6 | 6/6 |", text)
        self.assertIn("fixed 0/2→2/2", text)
        self.assertNotIn("heldout-1", text)
        self.assertIn("- 8 回", text)
        conditions = json.loads((out / "conditions.json").read_text())
        self.assertEqual(conditions["arms"]["after"]["sha"], "sha-rkit-after")

    def test_resume_runs_only_missing_trials_and_refuses_changed_conditions(self):
        self.quiet(execute.approve, ["fake"])
        out, _ = self.quiet(execute.start, ["fake"], self.arms, dict(self.opts, splits=["train"], only={"fixed", "kept"}))
        path = out / "fake" / "results.jsonl"
        kept = [r for r in execute.rows(path) if not (r["case"] == "fixed" and r["arm"] == "after")]
        path.write_text("".join(json.dumps(r) + "\n" for r in kept))
        _, printed = self.quiet(execute.resume, out, 2)
        self.assertIn("2 件を実行します", printed)
        self.assertEqual(len(execute.rows(path)), 8)
        with mock.patch.object(execute.claude, "plugin_sha", return_value="changed"), self.assertRaises(SystemExit):
            self.quiet(execute.resume, out, 2)

    def test_only_and_tag_select_cases(self):
        self.quiet(execute.approve, ["fake"])
        out, _ = self.quiet(execute.start, ["fake"], {"after": self.arms["after"]}, dict(self.opts, tag="t", reps=1))
        self.assertEqual({r["case"] for r in execute.rows(out / "fake" / "results.jsonl")}, {"fixed"})
        text = (out / "report.md").read_text()
        self.assertIn("tag=t", text)
        self.assertNotIn("− before", text)

    def test_heldout_ids_given_to_only_stay_out_of_the_report(self):
        self.quiet(execute.approve, ["fake"])
        out, printed = self.quiet(execute.start, ["fake"], self.arms, dict(self.opts, only={"fixed", "heldout-1", "missing"}, reps=1))
        text = (out / "report.md").read_text()
        self.assertIn("ケースを絞った: id=fixed（ほかに保留ケース 1 件）", text)
        self.assertNotIn("heldout-1", printed)

    def test_usage_counts_failed_attempts(self):
        ok = {"arm": "a", "usage": {"input_tokens": 10, "output_tokens": 1,
                                   "cache_read_input_tokens": 3, "cache_creation_input_tokens": 2},
              "cost_usd": 0.5, "latency_s": 2, "usage_partial": False, "turn_cap_hit": False}
        failed = {"arm": "a", "kind": "serving", "usage": {"input_tokens": 5, "output_tokens": 2}, "cost_usd": 0.25,
                  "usage_partial": True}
        other = dict(failed, arm="b")
        lines = report._usage(["a"], [ok], [failed, other, {"arm": "a", "kind": "eval_error"}])
        self.assertEqual(lines[2], "| a | 1 | 20 | 3 | $0.75 | 2s | 1 | 0 |")

    def test_usage_of_an_arm_whose_attempts_all_failed_is_shown(self):
        failed = {"arm": "a", "kind": "serving", "usage": {"input_tokens": 5, "output_tokens": 2}, "cost_usd": 0.25,
                  "usage_partial": True, "turn_cap_hit": False}
        lines = report._usage(["a"], [], [failed] * 3)
        self.assertEqual(lines[2], "| a | 0 | 15 | 6 | $0.75 | - | 3 | 0 |")

    def test_regrade_reports_changed_verdicts(self):
        self.quiet(execute.approve, ["fake"])
        out, _ = self.quiet(execute.start, ["fake"], self.arms, dict(self.opts, splits=["train"], only={"fixed"}, reps=1))
        _, printed = self.quiet(execute.regrade, out)
        self.assertIn("fake: 2/2 回で判定が一致", printed)
        path = out / "fake" / "results.jsonl"
        rows = execute.rows(path)
        rows[0]["checks"]["正解"] = not rows[0]["checks"]["正解"]
        path.write_text("".join(json.dumps(r) + "\n" for r in rows))
        _, printed = self.quiet(execute.regrade, out)
        self.assertIn("fake: 1/2 回で判定が一致", printed)
        self.assertIn("正解", printed)

    def test_overfit_and_headroom_notes(self):
        results = []
        for i in range(20):
            for arm, train_pass in (("before", i == 0), ("after", True)):
                results.append({"arm": arm, "split": "train", "case": f"c{i}", "rep": 0, "pass": train_pass,
                                "checks": {"x": train_pass}, "usage": {}, "cost_usd": None, "latency_s": 1})
                results.append({"arm": arm, "split": "heldout", "case": f"h{i}", "rep": 0, "pass": True,
                                "checks": {"x": True}, "usage": {}, "cost_usd": None, "latency_s": 1})
        lines = report._scores(["before", "after"], ["train", "heldout"], results, [])
        self.assertIn("- after は学習用だけが改善し、保留は差なし。ケースへの合わせ込みを疑う。", lines)
        lines = report._scores(["before", "after"], ["train"], [dict(r, arm="before") for r in results if r["arm"] == "after"], [])
        self.assertTrue(any("伸びしろが小さい" in line for line in lines))


if __name__ == "__main__":
    unittest.main()
