import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent))

from runner import load, repo  # noqa: E402

ev = load(HERE / "eval.py", "code_review_trigger_eval")


def skill_event(name):
    return {"type": "assistant", "message": {"id": "m1", "model": "claude-opus-5-5", "content": [
        {"type": "tool_use", "name": "Skill", "input": {"skill": name}}]}}


def all_cases():
    return [c for name in ("cases.json", "cases-heldout.json") for c in json.loads((HERE / name).read_text())]


class FiresTest(unittest.TestCase):
    def test_target_skill_fires(self):
        self.assertTrue(ev.fires(skill_event("rkit:code-review")))

    def test_builtin_and_other_skills_do_not_count(self):
        for name in ("code-review", "rkit:delegate", "rkit:pr", None):
            self.assertFalse(ev.fires(skill_event(name)), name)

    def test_reviewer_agent_alone_does_not_count(self):
        event = {"type": "assistant", "message": {"content": [
            {"type": "tool_use", "name": "Agent", "input": {"subagent_type": "rkit:code-reviewer"}}]}}
        self.assertFalse(ev.fires(event))

    def test_skill_inside_subagent_does_not_count(self):
        self.assertFalse(ev.fires(dict(skill_event("rkit:code-review"), parent_tool_use_id="t1")))

    def test_text_mentioning_skill_does_not_count(self):
        event = {"type": "assistant", "message": {"content": [{"type": "text", "text": "rkit:code-review を使います"}]}}
        self.assertFalse(ev.fires(event))


class GradeTest(unittest.TestCase):
    def test_oracle_passes_all_and_never_firing_passes_only_no_fire(self):
        cases = [c for c in json.loads((HERE / "cases.json").read_text()) if c["label"] != "proactive"]
        passed = lambda fired: [all(ev.grade(c, {"fired": fired(c)}).values()) for c in cases]
        self.assertEqual(sum(passed(lambda c: c["label"] == "fire")), len(cases))
        self.assertEqual(sum(passed(lambda c: False)), sum(c["label"] == "no_fire" for c in cases))
        self.assertEqual(sum(passed(lambda c: True)), sum(c["label"] == "fire" for c in cases))

    def test_proactive_is_recorded_without_checks(self):
        self.assertEqual(ev.grade({"label": "proactive"}, {"fired": True}), {})

    def test_summarize_precision_proactive_and_other_skills(self):
        cases = {"f": {"label": "fire"}, "n": {"label": "no_fire"}, "p": {"label": "proactive"}}
        row = lambda case, fired, skills: {"case": case, "observed": {"fired": fired, "skills": skills}}
        lines = ev.summarize([row("f", True, ["rkit:code-review"]), row("n", True, ["rkit:code-review"]),
                              row("p", False, ["rkit:spec"])], cases)
        self.assertIn("- 適合率（起動した回のうち起動すべき依頼）: 1/2", lines)
        self.assertIn("- 頼まれていないコミット前の確認での起動（記録だけ）: 0/1", lines)
        self.assertIn("- ほかに呼ばれたスキル: rkit:spec 1 回", lines)


class FixtureTest(unittest.TestCase):
    def test_every_case_uses_a_known_fixture_and_unique_id(self):
        cases = all_cases()
        ids = [c["id"] for c in cases]
        self.assertEqual(len(set(ids)), len(ids))
        for c in cases:
            self.assertIn(c["fixture"], ev.fixtures.FIXTURES, c["id"])
            self.assertIn(c["label"], ("fire", "no_fire", "proactive"))

    def test_fixtures_build_expected_state(self):
        with tempfile.TemporaryDirectory() as tmp:
            for name, spec in ev.fixtures.FIXTURES.items():
                tree = repo.build(spec, Path(tmp) / name)
                status = subprocess.run(["git", "status", "--porcelain"], cwd=tree, text=True,
                                        capture_output=True, check=True).stdout
                dirty = any(k in spec for k in ("staged", "worktree", "untracked"))
                self.assertEqual(bool(status.strip()), dirty, name)


if __name__ == "__main__":
    unittest.main()
