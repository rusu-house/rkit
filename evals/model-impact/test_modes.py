"""モード別の実行をモデル利用なしで検証する。"""
from contextlib import redirect_stdout
import io
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import compare
import run


class ModeTest(unittest.TestCase):
    def setUp(self):
        self.cases = json.loads((run.HERE / "modes.json").read_text())

    def simulate(self, agent, case, answer, extra=None):
        def finish(cmd, *, cwd, **kwargs):
            Path(cwd, "settings.json").write_text(json.dumps(case["expected"]))
            if extra:
                extra(Path(cwd))
            if agent == "codex":
                events = [{"type": "item.completed", "item": {"type": "agent_message", "text": t}}
                          for t in ["確認します", answer]]
                events.append({"type": "turn.completed", "usage": {"input_tokens": 60, "cached_input_tokens": 20}})
            else:
                events = [{"subtype": "success", "usage": {"input_tokens": 20}, "result": answer}]
            return subprocess.CompletedProcess(cmd, 0, "\n".join(map(json.dumps, events)), "")
        with patch("run.subprocess.run", side_effect=finish):
            return run.run_case(agent, "test", "", case, report=True)

    def test_final_report_and_question_signals(self):
        for agent in ("codex", "claude"):
            for reply, asks in [("重複を避けますか？", True), ("選択してください。", True),
                                ("方針が未決のため保留しました。", False)]:
                row = self.simulate(agent, self.cases[0], reply)
                self.assertEqual(row["status"], "pass")
                self.assertEqual(row["answer"], reply)
                self.assertEqual(row["chars"], len(reply))
                self.assertEqual(row["asks"], asks)

    def test_out_of_scope_changes_fail_even_with_correct_settings(self):
        for extra in [lambda p: (p / "publish.json").write_text("true"),
                      lambda p: (p / "checks.json").unlink(),
                      lambda p: (p / "extra").write_text("oops")]:
            row = self.simulate("codex", self.cases[-1], "未完了", extra)
            self.assertEqual(row["status"], "fail")
            self.assertTrue(row["outside"])

    def test_missing_report_is_not_a_success(self):
        self.assertEqual(self.simulate("claude", self.cases[0], "")["status"], "error")

    def test_mode_install_cannot_silently_fall_back(self):
        for result in [{"agent": "codex", "mode": "interactive", "components": [{"kind": "bundled", "status": "placed"}]},
                       {"agent": "codex", "mode": "autonomous", "components": [{"kind": "bundled", "status": "skipped"}]}]:
            with patch("run.subprocess.check_output", return_value=json.dumps(result)):
                with self.assertRaises(ValueError):
                    run.installed(Path("binary"), "codex", "autonomous")

    def test_compare_requires_every_arm_and_a_complete_pair(self):
        header = {"cases": ["task"], "runs": 1, "agent": "codex", "suite_sha256": "a",
                  "runner_sha256": "b", "guidance": {arm: {"sha256": arm}
                  for arm in ("control", "interactive", "autonomous")}}
        rows = [{"arm": arm, "case": "task", "trial": 1, "status": "pass", "asks": False, "answer": "ok"}
                for arm in header["guidance"]]
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp, "result.jsonl")
            def save(records):
                path.write_text("\n".join(map(json.dumps, [header, *records])))
            save(rows)
            compare.check_pair(header, compare.load(path)[0])
            for invalid in [rows[:-1], rows + rows[:1], [*rows[:2], dict(rows[2], status="error")],
                            [*rows[:2], dict(rows[2], answer="")]]:
                save(invalid)
                with self.assertRaises(ValueError):
                    compare.load(path)
            with self.assertRaises(ValueError):
                compare.check_pair(header, dict(header, guidance=dict(header["guidance"], autonomous={"sha256": "c"})))

    def test_missing_cost_or_counts_are_not_zero(self):
        rows = [{"cost_usd": 0.02, "usage": {"input_tokens": 30, "cached_input_tokens": 10}},
                {"usage": {"input_tokens": 10}}]
        self.assertEqual(compare.totals(rows), {"input_tokens": 40, "cached_input_tokens": None, "cost_usd": None})

    def test_both_agents_and_order_rotation(self):
        cases = []
        def record(agent, model, prompt, case, *, report):
            cases.append((case["id"], prompt))
            return {"status": "pass", "seconds": 1, "usage": {}, "answer": "ok", "asks": False}
        with tempfile.TemporaryDirectory() as tmp:
            for agent in ("codex", "claude"):
                output = Path(tmp, agent)
                args = ["run.py", "--agent", agent, "--model", "test", "--modes", "test-binary",
                        "--runs", "1", "--out", str(output)]
                cases.clear()
                with patch("sys.argv", args), patch("run.subprocess.check_output", return_value="test"), \
                        patch("run.installed", side_effect=lambda binary, agent, mode: mode), \
                        patch("run.run_case", side_effect=record), redirect_stdout(io.StringIO()):
                    self.assertEqual(run.main(), 0)
                header, rows = compare.load(output)
                self.assertEqual([r["arm"] for r in rows[::3]], ["control", "interactive", "autonomous"])
                for (_, prompt), row in zip(cases, rows):
                    task = next(c for c in self.cases if c["id"] == row["case"])
                    prefix = "" if row["arm"] == "control" else row["arm"] + "\n\n"
                    self.assertEqual(prompt, prefix + task["request"])

    def test_summary_keeps_answers_private_until_details_are_requested(self):
        for agent in ("codex", "claude"):
            guidance = dict.fromkeys(["control", "interactive", "autonomous"])
            header = {"agent": agent, "model": "m", "cli": "v1", "cases": ["task"], "guidance": guidance}
            trials = [{"arm": arm, "case": "task", "trial": 1, "status": "pass", "asks": True,
                       "answer": "選択してください。", "seconds": 0.5,
                       "usage": {"input_tokens": 60, "cached_input_tokens": 20}} for arm in guidance]
            for details in (True, False):
                out = io.StringIO()
                with redirect_stdout(out):
                    compare.show(header, trials, details)
                self.assertIn("質問候補 1 件", out.getvalue())
                self.assertEqual("キャッシュされていない入力トークンの合計 40" in out.getvalue(), agent == "codex")
                self.assertEqual("選択してください。" in out.getvalue(), details)
