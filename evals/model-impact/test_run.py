"""モデルを起動せず、両 CLI の結果と課題の合否を確かめる。"""
import json
from pathlib import Path
import subprocess
import unittest
from unittest.mock import patch

from run import HERE, run_case


class RunnerTest(unittest.TestCase):
    def setUp(self):
        self.case = json.loads((HERE / "cases.json").read_text())[0]

    def test_cli_results_and_external_grade(self):
        claude = {"subtype": "success", "usage": {"input_tokens": 20}, "total_cost_usd": 0.01}
        codex = {"type": "turn.completed", "usage": {"input_tokens": 20}}
        for agent, event in (("claude", claude), ("codex", codex)):
            with self.subTest(agent=agent):
                def finish(cmd, *, cwd, **kwargs):
                    path = Path(cwd, "settings.json")
                    self.assertEqual(json.loads(path.read_text()), self.case["initial"])
                    path.write_text(json.dumps(self.case["expected"]))
                    self.assertEqual(cmd[0], agent)
                    return subprocess.CompletedProcess(cmd, 0, json.dumps(event), "")
                with patch("run.subprocess.run", side_effect=finish):
                    result = run_case(agent, "test", self.case["request"], self.case)
                self.assertEqual(result["status"], "pass")
                self.assertEqual(result["usage"], event["usage"])

    def test_no_edit_and_no_completion(self):
        for stdout, expected in [('{"type":"turn.completed","usage":{}}', "fail"), ("", "error")]:
            with patch("run.subprocess.run", return_value=subprocess.CompletedProcess([], 0, stdout, "")):
                self.assertEqual(run_case("codex", "test", "", self.case)["status"], expected)


if __name__ == "__main__":
    unittest.main()
