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
    return [c for name in ("cases.json", "cases-heldout.json", "cases-harness.json")
            for c in json.loads((HERE / name).read_text())]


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
        for c in json.loads((HERE / "cases-harness.json").read_text()):
            for check in c.get("checks", []):
                for pattern in (check.get("fail"), check.get("need"), *(check.get("before") or {}).values()):
                    if pattern:
                        re.compile(pattern)
            if c["harness"] == "coordinator":
                self.assertTrue(c.get("run_to_end"), c["id"])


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


if __name__ == "__main__":
    unittest.main()
