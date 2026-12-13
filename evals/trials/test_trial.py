"""Offline controls for the evaluator. No model, credentials or GitHub access."""
import json
import os
from pathlib import Path
import tempfile
from unittest import TestCase
from unittest.mock import patch

from cases import files, HERE, TASKS
from grade import grade, submission
from report import report, changes
from trial import MODES, run, suite_id


class Grading(TestCase):
    def test_real_controls(self):
        # Run against actual rkit implementations and known-broken predecessors.
        root = HERE.parents[1]/"internal"
        with tempfile.TemporaryDirectory() as tmp, patch.dict(os.environ, TRIAL_CACHE=tmp):
            for case, source, start, end, imports in [
                ("stats", "review/delivery.go", "func smallDiff", "func singleSeat",
                 '"bytes"; "strconv"'),
                ("fences", "review/report.go", "var fenceStart", "func parseReport(",
                 '"strings"; "regexp"'),
                ("team", "config/routing.go", "func DefaultReviewTeam", "var namePattern",
                 '"errors"'),
            ]:
                code = (root/source).read_text()
                fixed = f"package main\nimport ({imports})\n"+code[code.index(start):code.index(end)]
                with self.subTest(case=case):
                    for hidden in (False, True):
                        self.assertTrue(grade(case, fixed.encode(), hidden))
                        self.assertFalse(grade(case, files(case)["solution.go"], hidden))
            guess = b"package main\nfunc smallDiff(s []byte)bool{return s[0]=='1'}"
            self.assertTrue(grade("stats", guess, False))
            self.assertFalse(grade("stats", guess, True))

    def test_scope(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            for path, body in files("team").items():
                (root/path).write_bytes(body)
            self.assertEqual(submission(root, "team"), files("team")["solution.go"])
            (root/"unrelated").touch()
            self.assertIsNone(submission(root, "team"))
            (root/"unrelated").unlink()
            (root/"solution.go").unlink()
            (root/"solution.go").symlink_to(root/"config.go")
            self.assertIsNone(submission(root, "team"))

    @patch("trial.command")
    def test_reject_metered_account(self, command):
        command.return_value.stdout = ""
        command.return_value.stderr = "Logged in using an API key"
        with self.assertRaises(RuntimeError):
            run("example", Path("never-created"))
        self.assertEqual(command.call_count, 1)


class Reporting(TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.root = Path(tmp.name)
        self.addCleanup(tmp.cleanup)

    def sample(self, i, model="new", broken=None):
        rows = []
        for case in TASKS:
            for mode in MODES:
                full = mode == "full"
                rows.append(dict(run=i, suite=suite_id(), model=model, codex="codex",
                                 effort="medium", rkit="test", mode=mode, case=case,
                                 status="accepted", correct=(mode, case) != broken, claimed=True,
                                 public_pass=True, review_pass=True if full else None,
                                 seconds=20 if full else 10, review_seconds=10 if full else None,
                                 tokens=100, review_tokens=None, usd=None))
        path = self.root / str(i)
        path.write_text("".join(json.dumps(row)+"\n" for row in rows))
        return path

    def test_cost_and_sample_guard(self):
        paths = [self.sample(i) for i in range(5)]
        once = report(paths[:1])
        self.assertIsNone(once["modes"]["full"]["tokens_per_success"])
        self.assertIsNone(once["modes"]["bare"]["usd_per_success"])
        self.assertFalse(once["full_vs_minimal"]["inspect_optional_overhead"])
        self.assertTrue(report(paths)["full_vs_minimal"]["inspect_optional_overhead"])
        with self.assertRaises(ValueError):
            report(paths+[paths[0]])

    def test_model_change(self):
        old = self.sample(1, "old", ("bare", "fences"))
        cur = self.sample(2)
        with self.assertRaises(ValueError):
            report([old, cur])
        self.assertEqual(changes(report([old]), report([cur]))["bare"]["now_consistent"],
                         ["fences"])
        self.assertEqual(report([old])["modes"]["bare"]["false_accepts"], 1)
        cur.write_text(cur.read_text().splitlines()[0])
        with self.assertRaises(ValueError):
            report([cur])

    def test_review_separate_from_grading(self):
        path = self.sample(1)
        rows = [json.loads(line) for line in path.read_text().splitlines()]
        full = [r for r in rows if r["mode"] == "full"]
        full[0].update(status="rejected", review_pass=False)
        full[1].update(status="rejected", review_pass=False, correct=False)
        for row in full:
            row.update(review_tokens=5, usd=0.125)
        path.write_text("".join(json.dumps(row)+"\n" for row in rows))
        result = report([path])["modes"]["full"]
        self.assertEqual(result["unattended_correct"], 1)
        self.assertEqual(result["review_caught"], 1)
        self.assertEqual(result["review_rejected_passing"], 1)
        self.assertEqual(result["tokens_per_success"], 315)
        self.assertEqual(result["usd_per_success"], 0.375)
