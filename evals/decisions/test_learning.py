import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

import learning


WINDOW = ("2026-01-01T00:00:00Z", "2026-02-01T00:00:00Z", "2026-03-01T00:00:00Z")
ISSUE = "private-mitigation"
BEFORE = dict(issue=ISSUE, task_id="before-task", ts=WINDOW[0], assessed=True, cost_usd=1)
AFTER = dict(issue=ISSUE, task_id="after-task", ts="2026-02-01T09:00:00+09:00",
             assessed=True, cost_usd=1.5)


class LearningTest(unittest.TestCase):
    def test_anonymous_and_read_only(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            files = {
                "ledger-archive": dict(BEFORE, category="testing", addressed=True),
                "ledger": dict(task_id=AFTER["task_id"], ts=WINDOW[2], category="private", recurrence_of=ISSUE),
                "signals": dict(category="wrong-target", excerpt="SECRET", session="private"),
                "signals-archive": dict(category="SECRET"),
            }
            for name, record in files.items():
                (root / (name + ".jsonl")).write_text(json.dumps(record))
            path = root / "tasks"
            path.write_text("\n".join(map(json.dumps, (BEFORE, AFTER))))
            initial = {f: f.read_bytes() for f in root.iterdir()}
            summary = learning.summarize(root, path, ISSUE, WINDOW, 1)
            self.assertEqual(summary["signals"], {"wrong-target": 1, "other": 1})
            self.assertEqual(summary["confirmed_entries"], {"testing": 1, "other": 1})
            self.assertEqual(summary["comparison"]["result"], "review_removal")
            for word in ("private", "SECRET", "before-task", "after-task"):
                self.assertNotIn(word, json.dumps(summary))
            self.assertEqual(initial, {f: f.read_bytes() for f in root.iterdir()})
            self.assertIsNone(learning.summarize(root)["comparison"])
            path.write_text('{"SECRET":')
            proc = subprocess.run([sys.executable, "-B", learning.__file__, d, "--issue", ISSUE,
                                   "--exposures", str(path), "--window", *WINDOW],
                                  capture_output=True, text=True)
            self.assertNotEqual(proc.returncode, 0)
            self.assertNotIn("SECRET", proc.stderr)

    def test_rates_and_costs(self):
        rows = [BEFORE, AFTER, dict(AFTER, task_id="excluded", ts=WINDOW[2])]
        result = learning.compare([BEFORE, BEFORE], rows, ISSUE, WINDOW, 1)
        self.assertEqual(result["before"]["recurrences"], 1)
        self.assertEqual(result["after"]["exposed"], 1)
        self.assertEqual(result["rate_delta"], -1)
        self.assertEqual(result["usd_delta_per_exposure"], 0.5)
        self.assertEqual(result["result"], "review_added_cost")
        rows[1] = dict(AFTER, cost_usd=None)
        result = learning.compare([BEFORE], rows, ISSUE, WINDOW, 1)
        self.assertIsNone(result["usd_delta_per_exposure"])
        self.assertEqual(result["result"], "lower_rate_cost_unknown")
        rows[1] = dict(AFTER, cost_usd=0)
        self.assertEqual(learning.compare([BEFORE], rows, ISSUE, WINDOW, 1)["result"], "lower_rate")

    def test_retrospective_for_earlier_exposure(self):
        prior = dict(BEFORE, task_id="older", ts="2025-12-31T23:59:00Z")
        late = dict(prior, ts="2026-01-01T01:00:00Z")
        rows = [BEFORE, AFTER, prior]
        result = learning.compare([BEFORE, late], rows, ISSUE, WINDOW, 1)
        self.assertEqual(result, learning.compare([BEFORE], rows, ISSUE, WINDOW, 1))
        self.assertEqual(result["unmatched"], 0)
        self.assertEqual(result["rate_delta"], -1)
        with self.assertRaises(ValueError):
            learning.compare([], rows + [late], ISSUE, WINDOW, 1)

    def test_export_isolated_and_successes_included(self):
        records = dict(
            exposures=[dict(BEFORE, elapsed_seconds=24),
                       dict(BEFORE, task_id="before-ok", elapsed_seconds=6),
                       dict(BEFORE, task_id="before-ok-2", elapsed_seconds=0),
                       dict(AFTER, elapsed_seconds=3),
                       dict(AFTER, issue="other", elapsed_seconds=90)],
            ledger=[BEFORE, BEFORE, dict(AFTER, issue="other")],
            signals=[dict(AFTER, excerpt="SECRET")],
        )
        args = [sys.executable, "-B", learning.__file__, "-", "--issue", ISSUE,
                "--window", *WINDOW, "--minimum", "1"]
        with tempfile.TemporaryDirectory() as d:
            (Path(d) / "ledger.jsonl").write_text(json.dumps(AFTER))
            proc = subprocess.run(args, input=json.dumps(records), text=True,
                                  capture_output=True, cwd=d, check=True)
        for marker in ("private", "SECRET", "before-task", "after-task"):
            self.assertNotIn(marker, proc.stdout + proc.stderr)
        data = json.loads(proc.stdout)["comparison"]
        self.assertEqual(data["before"]["timed"], 3)
        self.assertEqual(data["before"]["mean_elapsed_seconds"], 10)
        self.assertEqual(data["before"]["median_elapsed_seconds"], 6)
        self.assertEqual(data["before"]["rate"], 1/3)
        self.assertEqual(data["after"]["rate"], 0)
        self.assertEqual(data["mean_elapsed_seconds_delta"], -7)
        self.assertEqual(data["median_elapsed_seconds_delta"], -3)
        self.assertEqual(data["rate_delta"], -1/3)

    def test_elapsed_incomplete(self):
        for omitted in (BEFORE, dict(BEFORE, elapsed_seconds=None)):
            tasks = [omitted, dict(BEFORE, task_id="ok", elapsed_seconds=0),
                     dict(AFTER, elapsed_seconds=2.5)]
            data = learning.compare([], tasks, ISSUE, WINDOW, 1)
            self.assertEqual(data["before"]["timed"], 1)
            self.assertEqual(data["after"]["mean_elapsed_seconds"], 2.5)
            self.assertEqual(data["rate_delta"], 0)
            for field in ("mean_elapsed_seconds", "median_elapsed_seconds"):
                self.assertIsNone(data["before"][field])
                self.assertIsNone(data[field + "_delta"])
        for duration in (True, -1, "1", float("nan"), float("inf")):
            with self.assertRaises(ValueError):
                learning.compare([], [dict(BEFORE, elapsed_seconds=duration)], ISSUE, WINDOW, 1)

    def test_export_invalid(self):
        args = [sys.executable, "-B", learning.__file__, "-", "--issue", ISSUE,
                "--window", *WINDOW]
        for payload, extra in [('{"SECRET":', []), ('{"exposures":[]}', []),
                               ('{"exposures":[],"ledger":[{}]}', []),
                               ('{"exposures":[],"ledger":[]}', ["--exposures", "SECRET"])]:
            proc = subprocess.run(args + extra, input=payload, text=True, capture_output=True)
            self.assertNotEqual(proc.returncode, 0)
            self.assertNotIn("SECRET", proc.stderr)
            self.assertEqual(proc.stdout, "")

    def test_incomplete_samples(self):
        self.assertEqual(learning.compare([], [], ISSUE, WINDOW, 1)["result"], "no_exposure")
        for failures, tasks, minimum in [
            ([], [BEFORE, AFTER], 2),
            ([dict(BEFORE, task_id="unmatched")], [BEFORE, AFTER], 1),
            ([], [BEFORE, dict(AFTER, assessed=False)], 1),
            ([], [BEFORE], 1),
        ]:
            table = learning.compare(failures, tasks, ISSUE, WINDOW, minimum)
            self.assertEqual(table["result"], "insufficient_evidence")
        self.assertIsNone(table["after"]["rate"])

    def test_rfc3339_nano(self):
        for width in range(1, 10):
            digits = "123456789"[:width]
            with self.subTest(width=width):
                stamp = learning.instant(f"2026-02-01T09:00:00.{digits}+09:00")
                self.assertEqual(stamp, learning.instant(f"2026-02-01T00:00:00.{digits}Z"))
                self.assertEqual(stamp.microsecond, int(digits[:6].ljust(6, "0")))
        tasks = [dict(BEFORE, ts="2026-01-31T23:59:59.999999999Z"),
                 dict(AFTER, ts="2026-02-01T00:00:00.000000001Z")]
        data = learning.compare([BEFORE], tasks, ISSUE, WINDOW, 1)
        self.assertEqual(data["rate_delta"], -1)

    def test_invalid_timestamp(self):
        for suffix in (".Z", ".0", ".12xZ", ".1234567890Z", "Zx", ".123+24:00", ".4-01:60"):
            with self.subTest(suffix=suffix), self.assertRaises(ValueError):
                learning.instant("2026-02-01T00:00:00" + suffix)
        with self.assertRaises(ValueError):
            learning.instant("2026-02-30T00:00:00.123456789Z")

    def test_bad_inputs(self):
        for row in (BEFORE, dict(AFTER, cost_usd=-1), dict(AFTER, cost_usd=float("nan")),
                    dict(AFTER, assessed=0), dict(AFTER, ts="2026-01-01"), dict(AFTER, task_id="")):
            with self.assertRaises(ValueError):
                learning.compare([], [BEFORE, row], ISSUE, WINDOW, 1)


class MinuteWindows(unittest.TestCase):
    def test_minute_precision(self):
        expected = learning.instant("2026-01-01T00:00:00Z")
        for ts in ("2026-01-01T00:00Z", "2026-01-01T09:00+09:00"):
            self.assertEqual(learning.instant(ts), expected)
        with self.assertRaises(ValueError):
            learning.instant("2026-01-01T00:60Z")
