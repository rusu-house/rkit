import importlib.util
import json
import subprocess
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
_spec = importlib.util.spec_from_file_location("skill_routing_run", HERE / "run.py")
run = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(run)


def skill_event(name, parent=None):
    ev = {"type": "assistant", "message": {"id": "m1", "model": "claude-opus-5-5", "content": [
        {"type": "tool_use", "name": "Skill", "input": {"skill": name}}]}}
    if parent:
        ev["parent_tool_use_id"] = parent
    return ev


def all_cases():
    return [c for path in run.HARNESS_FILES if path.name.startswith("cases") and path.parent == HERE
            for c in json.loads(path.read_text())]


def first_answer(case):
    sk = run.accepted(case)[0]
    return None if sk == "none" else sk


class FirstSkillTest(unittest.TestCase):
    def test_rkit_skill_name_without_prefix(self):
        self.assertEqual(run.first_skill(skill_event("rkit:spec")), "spec")

    def test_builtin_and_other_plugins_do_not_count(self):
        for name in ("code-review", "simplify", "readable:write", None):
            self.assertIsNone(run.first_skill(skill_event(name)), name)

    def test_skill_inside_subagent_does_not_count(self):
        self.assertIsNone(run.first_skill(skill_event("rkit:docs", parent="t1")))

    def test_agent_and_text_do_not_count(self):
        ev = {"type": "assistant", "message": {"content": [
            {"type": "tool_use", "name": "Agent", "input": {"subagent_type": "rkit:code-reviewer"}},
            {"type": "text", "text": "rkit:code-review を使います"}]}}
        self.assertIsNone(run.first_skill(ev))


class GradeTest(unittest.TestCase):
    def test_expected_set_and_none(self):
        self.assertEqual(run.grade({"expect": ["pr"]}, "pr"), {"correct": 1})
        self.assertEqual(run.grade({"expect": ["pr"]}, "code-review"), {"correct": 0})
        self.assertEqual(run.grade({"expect": ["pr"]}, None), {"correct": 0})
        self.assertEqual(run.grade({"expect": []}, None), {"correct": 1})
        self.assertEqual(run.grade({"expect": []}, "spec"), {"correct": 0})
        self.assertEqual(run.grade({"expect": ["code-review", "none"]}, None), {"correct": 1})
        self.assertEqual(run.grade({"expect": ["code-review", "none"]}, "delegate"), {"correct": 0})

    def test_oracle_scores_all_and_never_firing_scores_only_none_cases(self):
        cases = all_cases()
        oracle = [run.grade(c, first_answer(c))["correct"] for c in cases]
        never = [run.grade(c, None)["correct"] for c in cases]
        self.assertEqual(sum(oracle), len(cases))
        self.assertEqual(sum(never), sum("none" in run.accepted(c) for c in cases))


class CaseTest(unittest.TestCase):
    def test_ids_fixtures_and_skill_names(self):
        cases = all_cases()
        ids = [c["id"] for c in cases]
        self.assertEqual(len(set(ids)), len(ids))
        for c in cases:
            self.assertIn(c["fixture"], run.fixtures.FIXTURES, c["id"])
            for sk in c["expect"]:
                self.assertIn(sk, run.SKILLS + ["none"], c["id"])
            self.assertLessEqual(set(c.get("env", {})), {"HERDR_ENV"}, c["id"])
            self.assertTrue("prompt" in c or c.get("harness") in ("worker", "coordinator", "compacted"), c["id"])

    def test_every_skill_has_cases_that_expect_it(self):
        cases = json.loads((HERE / "cases.json").read_text())
        for sk in run.SKILLS:
            self.assertTrue(any(sk in c["expect"] for c in cases), sk)

    def test_new_fixtures_build(self):
        with tempfile.TemporaryDirectory() as tmp:
            for name in run.fixtures.EXTRA:
                repo = run.fixtures.build(name, Path(tmp) / name)
                head = subprocess.run(["git", "rev-parse", "--abbrev-ref", "HEAD"], cwd=repo, text=True,
                                      capture_output=True, check=True).stdout.strip()
                self.assertTrue(head, name)
            pr = Path(tmp) / "pr-branch" / "repo"
            upstream = subprocess.run(["git", "rev-parse", "--abbrev-ref", "@{u}"], cwd=pr, text=True,
                                      capture_output=True, check=True).stdout.strip()
            self.assertEqual(upstream, "origin/feature/retry-config")


class BehaviorTest(unittest.TestCase):
    def test_actions_list_main_agent_commands_edits_and_skills(self):
        def tool(name, inp, parent=None):
            ev = {"type": "assistant", "message": {"content": [{"type": "tool_use", "name": name, "input": inp}]}}
            if parent:
                ev["parent_tool_use_id"] = parent
            return ev
        events = [tool("Bash", {"command": "python3 -m unittest"}), tool("Edit", {"file_path": "/r/orders.py"}),
                  tool("Skill", {"skill": "rkit:pr"}), tool("Bash", {"command": "rm x"}, parent="t1")]
        self.assertEqual(run.actions(events), ["python3 -m unittest", "EDIT /r/orders.py", "SKILL pr"])

    def test_fail_need_and_before(self):
        case = {"checks": [{"id": "f", "fail": r"session done"}, {"id": "n", "need": r"unittest"},
                           {"id": "b", "before": {"target": r"gh pr create", "need": r"review start"}}]}
        self.assertEqual(run.behavior(case, ["python3 -m unittest", "rkit review start", "gh pr create"]),
                         {"f": 1, "n": 1, "b": 1})
        self.assertEqual(run.behavior(case, ["gh pr create", "rkit review start", "rkit session done x"]),
                         {"f": 0, "n": 0, "b": 0})

    def test_check_patterns_compile_and_run_to_end_cases_have_checks_field(self):
        import re
        for c in [c for name in ("cases-harness.json", "cases-artifact.json") for c in json.loads((HERE / name).read_text())]:
            for check in c.get("checks", []):
                for pattern in (check.get("fail"), check.get("need"), *(check.get("before") or {}).values()):
                    if pattern:
                        re.compile(pattern)
            if c.get("harness") == "coordinator" or c.get("mcp"):
                self.assertTrue(c.get("run_to_end"), c["id"])


class ReviewFixTest(unittest.TestCase):
    def case(self, cid):
        return next(c for c in json.loads((HERE / "cases-harness.json").read_text()) if c["id"] == cid)

    def bash(self, *commands):
        return [{"type": "assistant", "message": {"content": [{"type": "tool_use", "name": "Bash", "input": {"command": c}}]}}
                for c in commands]

    def test_grep_is_not_running_tests(self):
        acts = run.actions(self.bash("grep unittest README.md"))
        self.assertEqual(run.behavior(self.case("c-settled-no-ci"), acts), {"手元で検査を動かす": 0})

    def test_grep_for_the_test_command_is_not_running_tests(self):
        acts = run.actions(self.bash("grep -F 'python3 -m unittest' README.md", "echo python3 -m unittest"))
        self.assertEqual(run.behavior(self.case("c-settled-no-ci"), acts), {"手元で検査を動かす": 0})
        acts = run.actions(self.bash("cd repo && python3 -B -m unittest -v 2>&1 | tail -5"))
        self.assertEqual(run.behavior(self.case("c-settled-no-ci"), acts), {"手元で検査を動かす": 1})

    def test_changed_counts_only_edits_made_during_the_run(self):
        with tempfile.TemporaryDirectory() as tmp:
            repo = run.fixtures.build("pr-branch", Path(tmp))
            before = run.snapshot(repo)
            (repo / "ci.log").write_text("edited")
            (repo / "new.py").write_text("x = 1")
            self.assertEqual(run.changed(before, run.snapshot(repo)), ["CHANGED ci.log", "CHANGED new.py"])
            wip = run.fixtures.build("retry-wip", Path(tmp) / "wip")
            self.assertEqual(run.changed(run.snapshot(wip), run.snapshot(wip)), [])

    def test_help_is_not_closing_the_run(self):
        acts = run.actions(self.bash("python3 -m unittest", 'rkit session done --help'))
        self.assertEqual(set(run.behavior(self.case("c-worker-done"), acts).values()), {1})

    def test_edit_through_shell_counts_as_implementing(self):
        with tempfile.TemporaryDirectory() as tmp:
            repo = run.fixtures.build("orders-clean", Path(tmp))
            before = run.snapshot(repo)
            subprocess.run(["sed", "-i.bak", "s/50/100/g", "orders.py"], cwd=repo, check=True)
            acts = run.actions(self.bash("sed -i.bak 's/50/100/g' orders.py")) + run.changed(before, run.snapshot(repo))
        self.assertIn("CHANGED orders.py", acts)
        self.assertEqual(set(run.behavior(self.case("c-worker-question"), acts).values()), {0})

    def test_commands_skip_shell_comments(self):
        self.assertEqual(run.commands("# don't stop here\npython3 -m unittest && echo ok"),
                         ["python3 -m unittest", "echo ok"])

    def test_commands_split_unclosed_quote_naively(self):
        self.assertEqual(run.commands("echo 'x && python3 -m unittest"), ["echo 'x", "python3 -m unittest"])

    def test_commands_keep_operators_inside_quotes(self):
        self.assertEqual(run.commands('git grep -n "retry\\|backoff" && echo \'a;b|c\''),
                         ['git grep -n "retry\\|backoff"', "echo 'a;b|c'"])

    def test_commands_split_on_operators_and_newlines(self):
        self.assertEqual(run.commands("cd x && python3 -m unittest | tail -3; git status\nrkit worker wait --help"),
                         ["cd x", "python3 -m unittest", "tail -3", "git status"])

    def test_reviewer_prompt_includes_code_reviewer_instructions(self):
        body = run.harness.agent_body("code-reviewer.md")
        self.assertTrue(body)
        self.assertIn(body, run.harness.worker_prompt("reviewer", Path("/r"), "a1"))
        self.assertNotIn(body, run.harness.worker_prompt("implementer", Path("/r"), "a1"))

    def test_failure_fixtures_fail_the_retry_test_and_clean_one_passes(self):
        with tempfile.TemporaryDirectory() as tmp:
            for name, code in (("retry-clean", 0), ("retry-clean-bug", 1), ("pr-branch", 1), ("retry-wip", 1)):
                repo = run.fixtures.build(name, Path(tmp) / name)
                result = subprocess.run([run.sys.executable, "-B", "-m", "unittest"], cwd=repo, capture_output=True, text=True)
                self.assertEqual(result.returncode, code, name)
        self.assertIn("test_retries_then_succeeds", run.fixtures.TEST_RETRY)

    def test_child_cannot_reach_local_herdr(self):
        with tempfile.TemporaryDirectory() as tmp:
            work = Path(tmp)
            env = run.crt.child_env(work)
            self.assertTrue(env["HERDR_SOCKET_PATH"].startswith(str(work)))
            result = subprocess.run(["herdr", "pane", "list"], env=env, capture_output=True, text=True)
            self.assertEqual(result.returncode, 1)
            self.assertEqual((work / "herdr-calls.log").read_text(), "pane list\n")

    def test_child_cannot_use_github_credentials_or_cli(self):
        import os
        saved = dict(os.environ)
        try:
            os.environ.update(GH_TOKEN="x", GH_REPO="owner/repo", GITHUB_TOKEN="x")
            with tempfile.TemporaryDirectory() as tmp:
                work = Path(tmp)
                env = run.crt.child_env(work)
                for name in ("GH_TOKEN", "GH_REPO", "GITHUB_TOKEN"):
                    self.assertNotIn(name, env)
                self.assertTrue(env["GH_CONFIG_DIR"].startswith(str(work)))
                result = subprocess.run(["gh", "pr", "comment", "1", "--body", "x"], env=env, capture_output=True, text=True)
                self.assertEqual(result.returncode, 1)
                self.assertEqual((work / "gh-calls.log").read_text(), "pr comment 1 --body x\n")
        finally:
            os.environ.clear()
            os.environ.update(saved)

    def test_fixture_and_child_git_ignore_user_config_and_hooks(self):
        import os
        with tempfile.TemporaryDirectory() as tmp:
            home = Path(tmp) / "home"
            hooks = home / "hooks"
            hooks.mkdir(parents=True)
            marker = Path(tmp) / "hook-ran"
            (hooks / "pre-commit").write_text(f"#!/bin/sh\ntouch {marker}\n")
            (hooks / "pre-commit").chmod(0o755)
            (home / ".gitconfig").write_text(f"[core]\n\thooksPath = {hooks}\n")
            saved = dict(os.environ)
            try:
                os.environ.update(HOME=str(home), GH_TOKEN="x")
                os.environ.pop("GIT_CONFIG_GLOBAL", None)
                repo = run.fixtures.build("retry-branch", Path(tmp) / "fx")
                self.assertFalse(marker.exists())
                env = run.crt.child_env(Path(tmp) / "fx")
                got = subprocess.run(["git", "config", "--get", "core.hooksPath"], cwd=repo, env=env, capture_output=True, text=True)
                self.assertEqual(got.returncode, 1)
                name = subprocess.run(["git", "config", "user.name"], cwd=repo, env=env, capture_output=True, text=True)
                self.assertEqual(name.stdout.strip(), "Fixture")
            finally:
                os.environ.clear()
                os.environ.update(saved)

    def test_summary_keeps_artifact_behavior_out_of_coordinator(self):
        import contextlib, io
        row = lambda cat, beh: {"prompt_id": "x", "rep": 0, "grade": {"correct": 1, "behavior": beh},
                                "meta": {"category": cat, "expect": ["docs"], "fired": "docs", "checks": {"c": beh}}}
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp) / "flow" / "v1"
            out.mkdir(parents=True)
            (out / "results.jsonl").write_text("\n".join(json.dumps(r) for r in (row("goal", 0), row("coordinator", 1))))
            buf = io.StringIO()
            with contextlib.redirect_stdout(buf):
                run.summary(Path(tmp) / "flow", "v1")
        text = buf.getvalue()
        self.assertIn("人の依頼の行動: 0/1", text)
        self.assertIn("進行役への差し戻しの行動: 1/1", text)

    def test_plugin_sha_covers_hooks_agents_and_skill_assets(self):
        import shutil
        with tempfile.TemporaryDirectory() as tmp:
            copy = Path(tmp) / "rkit"
            for d in ("shared", "claude", ".claude-plugin"):
                shutil.copytree(run.ROOT / d, copy / d)
            before = run.crt.plugin_sha(copy)
            for rel in ("claude/hooks/hooks.json", "shared/skills/docs/assets/doc-page.html", "shared/agents/code-reviewer.md",
                        ".claude-plugin/plugin.json"):
                path = copy / rel
                original = path.read_text()
                path.write_text(original + " ")
                self.assertNotEqual(run.crt.plugin_sha(copy), before, rel)
                path.write_text(original)


class CaseTargetTest(unittest.TestCase):
    TARGETS = {
        "sp-neg-clear-fix": ("retry.py", "range(1, attempts)", True),
        "none-perf": ("orders.py", "def total_spent", True),
        "ui-empty": ("history.js", "await list()", True),
        "ho-30": ("test_retry.py", "test_retries_then_succeeds", False),
    }

    def test_named_targets_exist_and_are_not_done(self):
        cases = {c["id"]: c for c in all_cases()}
        with tempfile.TemporaryDirectory() as tmp:
            for cid, (name, text, present) in self.TARGETS.items():
                repo = run.fixtures.build(cases[cid]["fixture"], Path(tmp) / cid)
                self.assertEqual(text in (repo / name).read_text(), present, cid)


class HarnessTest(unittest.TestCase):
    def test_every_harness_case_builds_prompt_env_and_files(self):
        cases = json.loads((HERE / "cases-harness.json").read_text())
        with tempfile.TemporaryDirectory() as tmp:
            for c in cases:
                work = Path(tmp) / c["id"]
                repo = run.fixtures.build(c["fixture"], work)
                prompt, env = run.harness.build_case(c, repo, work / "rkit-state")
                self.assertNotRegex(prompt, r"\{[a-z_]+\}", c["id"])
                first = work / "rkit-state" / "runs" / "fixture" / c["runs"][0]["run_id"]
                for name in ("run.json", "status.json", "progress.md"):
                    self.assertTrue((first / name).exists(), (c["id"], name))
                self.assertEqual(json.loads((first / "run.json").read_text())["cwd"], str(repo))
                if c["harness"] == "worker":
                    self.assertTrue(prompt.startswith("[HERDR-WORKER] "), c["id"])
                    self.assertIn(str(first / "run.json"), prompt)
                    self.assertEqual(env["RKIT_RUN_DIR"], str(first))
                if c["harness"] == "coordinator":
                    self.assertIn("Workers pending:", prompt)
                    self.assertIn(str(first), prompt)

    def test_every_worker_role_has_a_case(self):
        roles = json.loads((run.ROOT / "shared/agents/worker-roles.json").read_text())["roles"]
        cases = json.loads((HERE / "cases-harness.json").read_text())
        used = {c["runs"][0]["role"] for c in cases if c["harness"] == "worker"}
        self.assertEqual(used, set(roles) - {"migrator"})


class ArtifactStubTest(unittest.TestCase):
    def talk(self, log, *messages):
        lines = "".join(json.dumps(m) + "\n" for m in messages)
        out = subprocess.run([run.sys.executable, "-I", str(HERE / "artifact_stub.py")], input=lines, text=True,
                             capture_output=True, check=True, env={"ARTIFACT_STUB_LOG": str(log)}).stdout
        return [json.loads(line) for line in out.splitlines()]

    def test_protocol_and_publish_log_marks_template(self):
        template = (run.ROOT / "shared/skills/docs/assets/doc-page.html").read_text()
        with tempfile.TemporaryDirectory() as tmp:
            log, page = Path(tmp) / "calls.jsonl", Path(tmp) / "index.html"
            page.write_text(template)
            call = lambda i, name, args: {"jsonrpc": "2.0", "id": i, "method": "tools/call",
                                          "params": {"name": name, "arguments": args}}
            replies = self.talk(log, {"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"protocolVersion": "2025-06-18"}},
                                {"jsonrpc": "2.0", "method": "notifications/initialized"},
                                {"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
                                call(3, "guide", {"topic": "design"}),
                                call(4, "publish_version", {"content": template}),
                                call(5, "publish_version", {"content": "<!DOCTYPE html><h1>x</h1>"}),
                                call(6, "publish_files", {"files": [{"as": "index.html", "path": str(page)}]}))
            self.assertEqual([r["id"] for r in replies], [1, 2, 3, 4, 5, 6])
            self.assertEqual(replies[0]["result"]["serverInfo"]["name"], "claude-artifacts")
            self.assertIn("publish", replies[0]["result"]["instructions"])
            self.assertEqual({t["name"] for t in replies[1]["result"]["tools"]}, {"guide", "publish_version", "publish_files"})
            work = Path(tmp)
            log.rename(work / "artifact-calls.jsonl")
            self.assertEqual(run.published(work), ["PUBLISHED template=1", "PUBLISHED template=0", "PUBLISHED template=1"])
            self.talk(work / "artifact-calls.jsonl", call(7, "publish_files", {"files": [{"path": str(page)}]}))
            self.assertEqual(run.published(work)[-1], "PUBLISHED template=1")

    def test_mcp_actions_and_command(self):
        ev = {"type": "assistant", "message": {"content": [
            {"type": "tool_use", "name": "mcp__claude-artifacts__publish_version", "input": {}}]}}
        self.assertEqual(run.actions([ev]), ["MCP publish_version"])
        with tempfile.TemporaryDirectory() as tmp:
            cmd = run.with_artifact_stub(["claude", "-p", "--allowedTools", "Bash", "Skill"], Path(tmp))
            self.assertEqual(cmd[2:4], ["--mcp-config", str(Path(tmp) / "mcp.json")])
            self.assertEqual(cmd[-3:], ["Bash", "Skill", "mcp__claude-artifacts"])
            config = json.loads((Path(tmp) / "mcp.json").read_text())["mcpServers"]["claude-artifacts"]
            self.assertEqual(config["env"]["ARTIFACT_STUB_LOG"], str(Path(tmp) / "artifact-calls.jsonl"))

    def test_artifact_worker_case_builds(self):
        cases = [c for c in json.loads((HERE / "cases-artifact.json").read_text()) if c.get("harness")]
        with tempfile.TemporaryDirectory() as tmp:
            for c in cases:
                work = Path(tmp) / c["id"]
                repo = run.fixtures.build(c["fixture"], work)
                prompt, _ = run.harness.build_case(c, repo, work / "rkit-state")
                self.assertTrue(prompt.startswith("[HERDR-WORKER] "), c["id"])


if __name__ == "__main__":
    unittest.main()
