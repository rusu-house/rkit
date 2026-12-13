"""判断の採点と無効な試行の除外を、モデルに接続せずに確認する。"""
import json
import subprocess
import unittest
from unittest.mock import patch

import run


class DecisionsTest(unittest.TestCase):
    def test_comparison_reads_policy_before_the_move_to_shared(self):
        paths = ["claude/AGENTS.md", "claude/modes/interactive.md", "claude/skills/spec/SKILL.md"]
        with patch("run.subprocess.check_output", side_effect=["\n".join(paths), "a", "b", "c"]) as git:
            run.previous_policy("abc", ["shared/AGENTS.md", run.MODE, "shared/skills/spec/SKILL.md"])
            self.assertEqual([call.args[0][-1] for call in git.call_args_list[1:]],
                             ["abc:" + path for path in paths])

    def test_only_the_mode_file_is_optional_on_older_revisions(self):
        with patch("run.subprocess.check_output", side_effect=["", "shared", "review"]):
            self.assertEqual(run.previous_policy("abc", ["shared", run.MODE, "review"]), "shared\nreview")
        with patch("run.subprocess.check_output", side_effect=[run.MODE, "shared", "interactive"]):
            self.assertEqual(run.previous_policy("abc", ["shared", run.MODE]), "shared\ninteractive")
        with patch("run.subprocess.check_output", side_effect=["", subprocess.CalledProcessError(1, "git")]):
            with self.assertRaises(subprocess.CalledProcessError):
                run.previous_policy("abc", ["missing", run.MODE])

    def test_comparison_resolves_each_skill_at_the_revision_being_measured(self):
        spec = "shared/skills/spec/SKILL.md"
        review = "shared/skills/code-review/SKILL.md"
        with patch("run.subprocess.check_output", side_effect=[spec, "plan", "review"]) as git:
            self.assertEqual(run.previous_policy("abc", [spec, review]), "plan\nreview")
            self.assertEqual(git.call_args_list[1].args[0][-1], f"abc:{spec}")
            self.assertEqual(git.call_args_list[2].args[0][-1], "abc:claude/skills/review-diff/SKILL.md")

    def test_answers_are_not_in_the_batch(self):
        for suite, options in [("route", run.ROUTE), ("review", run.REVIEW)]:
            cases = json.loads((run.HERE / "cases.json").read_text())[suite]
            data = json.loads(run.prompt(suite, cases, "", options).splitlines()[-1])
            self.assertEqual(data, [case[:-1] for case in cases])
            correct = {c[0]: [c[-1], "根拠"] for c in cases}
            self.assertEqual(run.grade(cases, correct, options), [])
            with self.assertRaises(ValueError):
                run.grade(cases, {}, options)
            with self.assertRaises(ValueError):
                run.grade(cases, dict(correct, **{cases[0][0]: ["?", ""]}), options)

    def test_marginal_counts_only_new_findings(self):
        cases = [["a", "bug"], ["b", "bug"], ["c", "ok"], ["d", "bug"]]
        first = {i: ["bug" if i == "a" else "ok", "理由"] for i, _ in cases}
        second = {i: ["bug" if i != "d" else "ok", "理由"] for i, _ in cases}
        self.assertEqual(run.marginal(cases, first, second),
                         {"追加検出": ["b"], "追加誤報": ["c"], "両者の見逃し": ["d"]})

    def test_completed_turn_and_no_tools_required(self):
        answer = {"type": "item.completed", "item": {"type": "agent_message", "text": "{}"}}
        end = {"type": "turn.completed", "usage": {}}
        def call(items):
            result = subprocess.CompletedProcess([], 0, "\n".join(map(json.dumps, items)))
            with patch("run.subprocess.run", return_value=result):
                return run.trial("test", "test")
        with self.assertRaises(ValueError):
            call([answer])
        with self.assertRaises(ValueError):
            call([{"type": "item.completed", "item": {"type": "command_execution"}}, answer, end])
        self.assertEqual(call([{"type": "item.completed", "item": {"type": "error"}}, answer, end])[-1], 1)
