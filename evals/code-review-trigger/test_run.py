import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import run  # noqa: E402
from fixtures import FIXTURES, build  # noqa: E402


def skill_event(name):
    return {"type": "assistant", "message": {"id": "m1", "model": "claude-opus-5-5", "content": [
        {"type": "tool_use", "name": "Skill", "input": {"skill": name}}]}}


class FiresTest(unittest.TestCase):
    def test_target_skill_fires(self):
        self.assertTrue(run.fires(skill_event("rkit:code-review")))

    def test_builtin_and_other_skills_do_not_count(self):
        for name in ("code-review", "rkit:delegate", "rkit:pr", None):
            self.assertFalse(run.fires(skill_event(name)), name)

    def test_reviewer_agent_alone_does_not_count(self):
        ev = {"type": "assistant", "message": {"content": [
            {"type": "tool_use", "name": "Agent", "input": {"subagent_type": "rkit:code-reviewer"}}]}}
        self.assertFalse(run.fires(ev))

    def test_skill_inside_subagent_does_not_count(self):
        ev = dict(skill_event("rkit:code-review"), parent_tool_use_id="t1")
        self.assertFalse(run.fires(ev))

    def test_text_mentioning_skill_does_not_count(self):
        ev = {"type": "assistant", "message": {"content": [{"type": "text", "text": "rkit:code-review を使います"}]}}
        self.assertFalse(run.fires(ev))


class GradeTest(unittest.TestCase):
    def test_oracle_scores_all_correct_and_null_scores_half_by_label(self):
        cases = json.loads((run.HERE / "cases.json").read_text())
        scored = [c for c in cases if c["label"] != "proactive"]
        oracle = [run.grade(c, c["label"] == "fire")["correct"] for c in scored]
        never = [run.grade(c, False)["correct"] for c in scored]
        always = [run.grade(c, True)["correct"] for c in scored]
        self.assertEqual(sum(oracle), len(scored))
        self.assertEqual(sum(never), sum(c["label"] == "no_fire" for c in scored))
        self.assertEqual(sum(always), sum(c["label"] == "fire" for c in scored))

    def test_proactive_has_no_headline_metric(self):
        self.assertEqual(run.grade({"label": "proactive"}, True), {"proactive": 1})


class SummarizeTest(unittest.TestCase):
    def test_usage_counted_once_per_message(self):
        usage = {"input_tokens": 10, "output_tokens": 5}
        ev = lambda block: {"type": "assistant", "message": {"id": "m1", "model": "claude-opus-5-5",
                                                              "usage": usage, "content": [block]}}
        s = run.summarize_events([ev({"type": "text", "text": "a"}),
                                  ev({"type": "tool_use", "name": "Skill", "input": {"skill": "rkit:pr"}})])
        self.assertEqual(s["usage"]["input_tokens"], 10)
        self.assertTrue(s["usage_partial"])
        self.assertEqual(s["skills"], ["rkit:pr"])
        self.assertEqual(s["tool_calls"], 1)

    def test_subagent_models_and_skills_are_kept_apart(self):
        main = skill_event("rkit:code-review")
        sub = {"type": "assistant", "parent_tool_use_id": "t1", "message": {"id": "m2", "model": "claude-haiku-5-5",
               "content": [{"type": "tool_use", "name": "Skill", "input": {"skill": "rkit:pr"}}]}}
        s = run.summarize_events([sub, main])
        self.assertEqual(s["models"], ["claude-opus-5-5"])
        self.assertEqual(s["sub_models"], ["claude-haiku-5-5"])
        self.assertEqual(s["skills"], ["rkit:code-review"])

    def test_result_usage_wins_over_stream_snapshots(self):
        events = [{"type": "assistant", "message": {"id": "m1", "usage": {"output_tokens": 6}, "content": []}},
                  {"type": "result", "usage": {"input_tokens": 4, "output_tokens": 1021}}]
        s = run.summarize_events(events)
        self.assertEqual(s["usage"]["output_tokens"], 1021)
        self.assertFalse(s["usage_partial"])


class EnvTest(unittest.TestCase):
    def test_child_env_keeps_auth_and_drops_nesting_and_git_vars(self):
        keep = {"CLAUDE_CODE_OAUTH_TOKEN": "x", "CLAUDE_CODE_USE_BEDROCK": "1", "ANTHROPIC_API_KEY": "x"}
        drop = {"CLAUDE_CODE_ENTRYPOINT": "cli", "CLAUDECODE": "1", "HERDR_ENV": "1", "GIT_DIR": "/elsewhere"}
        saved = dict(os.environ)
        try:
            os.environ.update(keep, **drop)
            with tempfile.TemporaryDirectory() as tmp:
                env = run.child_env(Path(tmp))
        finally:
            os.environ.clear()
            os.environ.update(saved)
        for k in keep:
            self.assertIn(k, env)
        for k in drop:
            self.assertNotIn(k, env)

    def test_conditions_mismatch_refuses_resume(self):
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp)
            run.check_conditions(out, {"harness": "a"})
            run.check_conditions(out, {"harness": "a"})
            with self.assertRaises(SystemExit):
                run.check_conditions(out, {"harness": "b"})


class FixtureTest(unittest.TestCase):
    def test_every_case_uses_a_known_fixture_and_unique_id(self):
        cases = json.loads((run.HERE / "cases.json").read_text())
        heldout = json.loads((run.HERE / "cases-heldout.json").read_text())
        ids = [c["id"] for c in cases + heldout]
        self.assertEqual(len(set(ids)), len(ids))
        for c in cases + heldout:
            self.assertIn(c["fixture"], FIXTURES, c["id"])
            self.assertIn(c["label"], ("fire", "no_fire", "proactive"))

    def test_outer_git_dir_is_not_touched(self):
        with tempfile.TemporaryDirectory() as tmp:
            outer = Path(tmp) / "outer"
            outer.mkdir()
            subprocess.run(["git", "init", "-q"], cwd=outer, check=True)
            (outer / "keep.txt").write_text("x")
            saved = dict(os.environ)
            try:
                os.environ.update(GIT_DIR=str(outer / ".git"), GIT_WORK_TREE=str(outer))
                build("orders-wip", Path(tmp) / "run")
            finally:
                os.environ.clear()
                os.environ.update(saved)
            log = subprocess.run(["git", "log", "--oneline"], cwd=outer, capture_output=True, text=True)
            self.assertNotEqual(log.returncode, 0, log.stdout)

    def test_fixtures_build_expected_state(self):
        with tempfile.TemporaryDirectory() as tmp:
            for name in FIXTURES:
                repo = build(name, Path(tmp) / name)
                status = subprocess.run(["git", "status", "--porcelain"], cwd=repo, text=True,
                                        capture_output=True, check=True).stdout
                spec = FIXTURES[name]
                dirty = any(k in spec for k in ("staged", "worktree", "untracked"))
                self.assertEqual(bool(status.strip()), dirty, name)


if __name__ == "__main__":
    unittest.main()
