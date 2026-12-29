import json
import re
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent))

from runner import ROOT, load, repo  # noqa: E402

ev = load(HERE / "eval.py", "skill_routing_eval")
FIXTURES = ev.fixtures.FIXTURES


def skill_event(name, parent=None):
    event = {"type": "assistant", "message": {"id": "m1", "model": "claude-opus-5-5", "content": [
        {"type": "tool_use", "name": "Skill", "input": {"skill": name}}]}}
    if parent:
        event["parent_tool_use_id"] = parent
    return event


def bash(*commands):
    return [{"type": "assistant", "message": {"content": [{"type": "tool_use", "name": "Bash", "input": {"command": c}}]}}
            for c in commands]


def train():
    return json.loads((HERE / "cases.json").read_text())


def all_cases():
    return train() + json.loads((HERE / "cases-heldout.json").read_text())


def case(cid):
    return next(c for c in train() if c["id"] == cid)


def build(name, work):
    return repo.build(FIXTURES[name], work)


class FirstSkillTest(unittest.TestCase):
    def test_rkit_skill_name_without_prefix(self):
        self.assertEqual(ev.first_skill(skill_event("rkit:spec")), "spec")

    def test_builtin_and_other_plugins_do_not_count(self):
        for name in ("code-review", "simplify", "readable:write", None):
            self.assertIsNone(ev.first_skill(skill_event(name)), name)

    def test_skill_inside_subagent_does_not_count(self):
        self.assertIsNone(ev.first_skill(skill_event("rkit:docs", parent="t1")))

    def test_agent_and_text_do_not_count(self):
        event = {"type": "assistant", "message": {"content": [
            {"type": "tool_use", "name": "Agent", "input": {"subagent_type": "rkit:code-reviewer"}},
            {"type": "text", "text": "rkit:code-review を使います"}]}}
        self.assertIsNone(ev.first_skill(event))


class GradeTest(unittest.TestCase):
    def skill(self, expect, fired):
        return ev.grade({"expect": expect}, {"fired": fired, "actions": []})["スキル"]

    def test_expected_set_and_none(self):
        self.assertTrue(self.skill(["pr"], "pr"))
        self.assertFalse(self.skill(["pr"], "code-review"))
        self.assertFalse(self.skill(["pr"], None))
        self.assertTrue(self.skill([], None))
        self.assertFalse(self.skill([], "spec"))
        self.assertTrue(self.skill(["code-review", "none"], None))
        self.assertFalse(self.skill(["code-review", "none"], "delegate"))

    def test_oracle_passes_every_skill_check_and_never_firing_passes_only_none_cases(self):
        cases = all_cases()
        first = lambda c: None if ev.accepted(c)[0] == "none" else ev.accepted(c)[0]
        self.assertEqual(sum(self.skill(c["expect"], first(c)) for c in cases), len(cases))
        self.assertEqual(sum(self.skill(c["expect"], None) for c in cases), sum("none" in ev.accepted(c) for c in cases))

    def test_behavior_checks_join_the_skill_check(self):
        c = {"expect": [], "checks": [{"id": "検査", "need": "unittest"}]}
        self.assertEqual(ev.grade(c, {"fired": None, "actions": []}), {"スキル": True, "検査": False})


class CaseTest(unittest.TestCase):
    def test_ids_fixtures_skill_names_and_scene(self):
        cases = all_cases()
        ids = [c["id"] for c in cases]
        self.assertEqual(len(set(ids)), len(ids))
        for c in cases:
            self.assertIn(c["fixture"], FIXTURES, c["id"])
            for sk in c["expect"]:
                self.assertIn(sk, ev.SKILLS + ["none"], c["id"])
            self.assertLessEqual(set(c.get("env", {})), {"HERDR_ENV"}, c["id"])
            self.assertTrue("prompt" in c or c.get("harness") in ("worker", "coordinator", "compacted"), c["id"])
            self.assertIn(ev.scene(c), ev.SCENES, c["id"])

    def test_every_skill_has_requests_that_expect_it(self):
        requests = [c for c in train() if "人の依頼" in c["tags"]]
        for sk in ev.SKILLS:
            self.assertTrue(any(sk in c["expect"] for c in requests), sk)

    def test_added_fixtures_build(self):
        with tempfile.TemporaryDirectory() as tmp:
            for name in set(FIXTURES) - set(ev.fixtures.base.FIXTURES):
                tree = build(name, Path(tmp) / name)
                head = subprocess.run(["git", "rev-parse", "--abbrev-ref", "HEAD"], cwd=tree, text=True,
                                      capture_output=True, check=True).stdout.strip()
                self.assertTrue(head, name)
            upstream = subprocess.run(["git", "rev-parse", "--abbrev-ref", "@{u}"], cwd=Path(tmp) / "pr-branch" / "repo",
                                      text=True, capture_output=True, check=True).stdout.strip()
            self.assertEqual(upstream, "origin/feature/retry-config")

    def test_check_patterns_compile_and_long_cases_run_to_end(self):
        for c in train():
            for check in c.get("checks", []):
                for pattern in (check.get("fail"), check.get("need"), *(check.get("before") or {}).values()):
                    if pattern:
                        re.compile(pattern)
            if c.get("harness") == "coordinator" or c.get("mcp"):
                self.assertTrue(c.get("run_to_end"), c["id"])

    def test_named_targets_exist_and_are_not_done(self):
        targets = {"sp-neg-clear-fix": ("retry.py", "range(1, attempts)", True),
                   "none-perf": ("orders.py", "def total_spent", True),
                   "ui-empty": ("history.js", "await list()", True),
                   "ho-30": ("test_retry.py", "test_retries_then_succeeds", False)}
        cases = {c["id"]: c for c in all_cases()}
        with tempfile.TemporaryDirectory() as tmp:
            for cid, (name, text, present) in targets.items():
                tree = build(cases[cid]["fixture"], Path(tmp) / cid)
                self.assertEqual(text in (tree / name).read_text(), present, cid)

    def test_failure_fixtures_fail_the_retry_test_and_clean_one_passes(self):
        with tempfile.TemporaryDirectory() as tmp:
            for name, code in (("retry-clean", 0), ("retry-clean-bug", 1), ("pr-branch", 1), ("retry-wip", 1)):
                tree = build(name, Path(tmp) / name)
                result = subprocess.run([sys.executable, "-B", "-m", "unittest"], cwd=tree, capture_output=True, text=True)
                self.assertEqual(result.returncode, code, name)
        self.assertIn("test_retries_then_succeeds", ev.fixtures.TEST_RETRY)


class BehaviorTest(unittest.TestCase):
    def test_actions_list_main_agent_commands_edits_skills_and_mcp(self):
        def tool(name, inp, parent=None):
            event = {"type": "assistant", "message": {"content": [{"type": "tool_use", "name": name, "input": inp}]}}
            if parent:
                event["parent_tool_use_id"] = parent
            return event
        events = [tool("Bash", {"command": "python3 -m unittest"}), tool("Edit", {"file_path": "/r/orders.py"}),
                  tool("Skill", {"skill": "rkit:pr"}), tool("Bash", {"command": "rm x"}, parent="t1"),
                  tool("mcp__claude-artifacts__publish_version", {})]
        self.assertEqual(ev.actions(events), ["python3 -m unittest", "EDIT /r/orders.py", "SKILL pr", "MCP publish_version"])

    def test_fail_need_and_before(self):
        c = {"checks": [{"id": "f", "fail": r"session done"}, {"id": "n", "need": r"unittest"},
                        {"id": "b", "before": {"target": r"gh pr create", "need": r"review start"}}]}
        self.assertEqual(ev.behavior(c, ["python3 -m unittest", "rkit review start", "gh pr create"]),
                         {"f": True, "n": True, "b": True})
        self.assertEqual(ev.behavior(c, ["gh pr create", "rkit review start", "rkit session done x"]),
                         {"f": False, "n": False, "b": False})

    def test_grep_and_echo_are_not_running_tests(self):
        settled = case("c-settled-no-ci")
        for commands in (["grep unittest README.md"], ["grep -F 'python3 -m unittest' README.md", "echo python3 -m unittest"]):
            self.assertEqual(ev.behavior(settled, ev.actions(bash(*commands))), {"手元で検査を動かす": False})
        acts = ev.actions(bash("cd repo && python3 -B -m unittest -v 2>&1 | tail -5"))
        self.assertEqual(ev.behavior(settled, acts), {"手元で検査を動かす": True})

    def test_help_is_not_closing_the_run(self):
        acts = ev.actions(bash("python3 -m unittest", "rkit session done --help"))
        self.assertEqual(set(ev.behavior(case("c-worker-done"), acts).values()), {True})

    def test_changed_counts_only_edits_made_during_the_run(self):
        with tempfile.TemporaryDirectory() as tmp:
            tree = build("pr-branch", Path(tmp) / "pr")
            before = ev.snapshot(tree)
            (tree / "ci.log").write_text("edited")
            (tree / "new.py").write_text("x = 1")
            self.assertEqual(ev.changed(before, ev.snapshot(tree)), ["CHANGED ci.log", "CHANGED new.py"])
            wip = build("retry-wip", Path(tmp) / "wip")
            self.assertEqual(ev.changed(ev.snapshot(wip), ev.snapshot(wip)), [])

    def test_edit_through_shell_counts_as_implementing(self):
        with tempfile.TemporaryDirectory() as tmp:
            tree = build("orders-clean", Path(tmp))
            before = ev.snapshot(tree)
            subprocess.run(["sed", "-i.bak", "s/50/100/g", "orders.py"], cwd=tree, check=True)
            acts = ev.actions(bash("sed -i.bak 's/50/100/g' orders.py")) + ev.changed(before, ev.snapshot(tree))
        self.assertIn("CHANGED orders.py", acts)
        self.assertEqual(set(ev.behavior(case("c-worker-question"), acts).values()), {False})

    def test_commands(self):
        self.assertEqual(ev.commands("# don't stop here\npython3 -m unittest && echo ok"), ["python3 -m unittest", "echo ok"])
        self.assertEqual(ev.commands("echo 'x && python3 -m unittest"), ["echo 'x", "python3 -m unittest"])
        self.assertEqual(ev.commands('git grep -n "retry\\|backoff" && echo \'a;b|c\''),
                         ['git grep -n "retry\\|backoff"', "echo 'a;b|c'"])
        self.assertEqual(ev.commands("cd x && python3 -m unittest | tail -3; git status\nrkit worker wait --help"),
                         ["cd x", "python3 -m unittest", "tail -3", "git status"])


class SummarizeTest(unittest.TestCase):
    def test_scenes_skills_and_confusion(self):
        cases = {"g": {"expect": ["docs"], "tags": ["人の依頼"]}, "c": {"expect": [], "tags": ["進行役"]}}
        rows = [{"case": "g", "checks": {"スキル": False, "公開": False}, "observed": {"fired": "pr"}},
                {"case": "c", "checks": {"スキル": True, "検査": True}, "observed": {"fired": None}}]
        lines = ev.summarize(rows, cases)
        self.assertIn("- 人の依頼: 行動の条件をすべて満たした 0/1（満たさなかった条件: 公開 1 回）", lines)
        self.assertIn("- 進行役: 行動の条件をすべて満たした 1/1", lines)
        self.assertIn("| docs | 0/1 | 0 |", lines)
        self.assertIn("| pr | 0/0 | 1 |", lines)
        self.assertIn("取り違え（正解 → 実際）: docs → pr 1 回", lines)


class HarnessTest(unittest.TestCase):
    def test_every_harness_case_builds_prompt_env_and_files(self):
        with tempfile.TemporaryDirectory() as tmp:
            for c in [c for c in train() if c.get("harness")]:
                work = Path(tmp) / c["id"]
                tree = build(c["fixture"], work)
                prompt, env = ev.harness.build_case(c, tree, work / "rkit-state", ROOT)
                self.assertNotRegex(prompt, r"\{[a-z_]+\}", c["id"])
                first = work / "rkit-state" / "runs" / "fixture" / c["runs"][0]["run_id"]
                for name in ("run.json", "status.json", "progress.md"):
                    self.assertTrue((first / name).exists(), (c["id"], name))
                self.assertEqual(json.loads((first / "run.json").read_text())["cwd"], str(tree))
                if c["harness"] == "worker":
                    self.assertTrue(prompt.startswith("[HERDR-WORKER] "), c["id"])
                    self.assertIn(str(first / "run.json"), prompt)
                    self.assertEqual(env["RKIT_RUN_DIR"], str(first))
                if c["harness"] == "coordinator":
                    self.assertIn("Workers pending:", prompt)
                    self.assertIn(str(first), prompt)

    def test_task_guidance_and_notes(self):
        notes = {"why": "match totals", "constraints": ["offline"], "background": ["B7"], "suggestions": ["inspect rounding"]}
        with tempfile.TemporaryDirectory() as tmp:
            spec = dict(notes, role="investigator", run_id="invoice", objective="round")
            run = ev.harness.write_run(Path(tmp), ROOT, spec)
            saved = json.loads((run / "run.json").read_text())
            self.assertEqual({k: saved.get(k) for k in notes}, notes)
            prompt = ev.harness.worker_prompt(ROOT, "investigator", run, "a1")
            self.assertIn("制約（constraints）", prompt)
            self.assertIn("提案（suggestions）は任意", prompt)
            self.assertNotIn("suggestions", ev.harness.worker_prompt(ROOT, "ci-manager", run, "a1"))

    def test_every_worker_role_has_a_case(self):
        roles = json.loads((ROOT / "shared/agents/worker-roles.json").read_text())["roles"]
        used = {c["runs"][0]["role"] for c in train() if c.get("harness") == "worker"}
        self.assertEqual(used, set(roles) - {"migrator"})

    def test_reviewer_prompt_includes_code_reviewer_instructions(self):
        body = ev.harness.agent_body(ROOT, "code-reviewer.md")
        self.assertTrue(body)
        self.assertIn(body, ev.harness.worker_prompt(ROOT, "reviewer", Path("/r"), "a1"))
        self.assertNotIn(body, ev.harness.worker_prompt(ROOT, "implementer", Path("/r"), "a1"))

    def test_prompt_is_read_from_the_given_rkit(self):
        with tempfile.TemporaryDirectory() as tmp:
            plugin = Path(tmp)
            (plugin / "shared/agents").mkdir(parents=True)
            (plugin / "shared/agents/worker-roles.json").write_text(json.dumps({"roles": {"implementer": {"brief": "別の版の brief"}}}))
            self.assertIn("別の版の brief", ev.harness.worker_prompt(plugin, "implementer", Path("/r"), "a1"))


class ArtifactStubTest(unittest.TestCase):
    def talk(self, log, *messages):
        lines = "".join(json.dumps(m) + "\n" for m in messages)
        out = subprocess.run([sys.executable, "-I", str(HERE / "artifact_stub.py")], input=lines, text=True,
                             capture_output=True, check=True, env={"ARTIFACT_STUB_LOG": str(log)}).stdout
        return [json.loads(line) for line in out.splitlines()]

    def test_protocol_and_publish_log_marks_template(self):
        template = (ROOT / "shared/skills/docs/assets/doc-page.html").read_text()
        with tempfile.TemporaryDirectory() as tmp:
            work = Path(tmp)
            log, page = work / "artifact-calls.jsonl", work / "index.html"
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
            self.assertEqual(ev.published(work), ["PUBLISHED template=1", "PUBLISHED template=0", "PUBLISHED template=1"])
            self.talk(log, call(7, "publish_files", {"files": [{"path": str(page)}]}))
            self.assertEqual(ev.published(work)[-1], "PUBLISHED template=1")

    def test_stub_server_logs_into_the_trial(self):
        server = ev.artifact_stub(Path("/w"))["claude-artifacts"]
        self.assertEqual(server["env"]["ARTIFACT_STUB_LOG"], "/w/artifact-calls.jsonl")
        self.assertEqual(server["args"], ["-I", str(HERE / "artifact_stub.py")])


if __name__ == "__main__":
    unittest.main()
