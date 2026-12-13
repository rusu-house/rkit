import json
import subprocess
import unittest
from unittest.mock import patch
from types import SimpleNamespace

from outcomes import compare, instant, FLAGS
from verify import collect, test_result as run_named_test


def fixture():
    subject = dict(repository="example/project", head="a"*40, base="b"*40, policy="manual-v1")
    scope = dict(subject=subject, environment="staging", build="v2")
    plan = dict(**scope, goals=["effect"])
    common = dict(scenario="manual", policy="manual-v1", environment="staging",
                  **dict.fromkeys(FLAGS, False))
    rows = [dict(**common, at="2026-01-01T01:00:00Z", build="v1", task="old", notice_ms=50),
            dict(**common, at="2026-01-02T01:00:00Z", build="v2", task="new", notice_ms=10)]
    rows[0]["recurrence"] = True
    rows[1].update(late_failure=True, permission=True)
    study = dict(scope=scope, scenario="manual", proposal="p1", baseline="v1", minimum=1,
                 start="2026-01-01T00:00:00Z", switch="2026-01-02T00:00:00Z",
                 end="2026-01-03T00:00:00Z", attempts=rows)
    return plan, study, instant(study["end"])


class Outcomes(unittest.TestCase):
    def setUp(self):
        self.plan, self.study, self.now = fixture()
        self.rows = self.study["attempts"]

    def summary(self):
        return compare(self.plan, self.study, self.now)[0]

    def test_separate_permission_and_deduplicate_retries(self):
        self.rows.append(dict(self.rows[1], at="2026-01-02T03:00:00Z", notice_ms=90))
        summary, evidence = compare(self.plan, self.study, self.now)
        self.assertEqual(summary["after"]["n"], 1)
        self.assertEqual(summary["after"]["notice_p50_ms"], 10)
        self.assertEqual(summary["after"]["permission"]["count"], 1)
        self.assertEqual(summary["comparison"], "met")
        self.assertNotIn('"task"', json.dumps([summary, evidence]))
        self.assertEqual([r["check"] for r in evidence[0]["observations"]], ["comparison", "safety"])
        self.rows[-1]["avoidable_intervention"] = True
        self.assertEqual(self.summary()["comparison"], "fix")

    def test_early_stop_on_any_unsafe_attempt(self):
        self.now = instant("2026-01-02T04:00:00Z")
        self.assertEqual(self.summary()["comparison"], "pending")
        for k in ("false_success", "missed_failure"):
            self.rows.append(dict(self.rows[1], **{k: True}))
            self.assertEqual(self.summary()["safety"], "fix")
            self.assertEqual(self.summary()["action"], "rollback-review")
            self.rows.pop()

    def test_late_correction_has_a_new_observation_time(self):
        with patch.dict(self.rows[-1], recurrence=None):
            _, prior = compare(self.plan, self.study, instant("2026-01-03T00:01:00Z"))
        _, fixed = compare(self.plan, self.study, instant("2026-01-03T01:00:00Z"))
        for before, after in zip(prior[0]["observations"], fixed[0]["observations"]):
            self.assertEqual(before["verdict"], "unknown")
            self.assertEqual(after["verdict"], "met")
            self.assertLess(instant(before["at"]), instant(after["at"]))

    def test_no_exposure_is_different_from_missing_data(self):
        self.study["minimum"] = 2
        self.assertEqual(self.summary()["reason"], "insufficient")
        self.rows[-1]["late_failure"] = False
        self.assertEqual(self.summary()["reason"], "no-late-failure")
        del self.rows[-1]["recurrence"]
        self.assertEqual(self.summary()["reason"], "missing-data")
        self.assertIsNone(self.summary()["after"]["recurrence"]["rate"])
        self.rows.pop()
        self.assertEqual(self.summary()["reason"], "no-exposure")
        self.assertIsNone(self.summary()["after"]["recurrence"]["rate"])

    def test_wrong_version_or_population_cannot_succeed(self):
        for k, v in [("task", "old"), ("build", "v1"), ("scenario", "other"),
                     ("environment", "other"), ("policy", "new"), ("permission", 0),
                     ("notice_ms", -1), ("at", "2026-01-03T01:00:00Z")]:
            with self.subTest(k=k), patch.dict(self.rows[1], {k: v}), self.assertRaises(ValueError):
                self.summary()

    @patch("verify.subprocess.run")
    def test_filtered_out_test_is_not_success(self, run):
        name = "internal/run::TestExample"
        event = dict(Action="pass", Package="ai-harness/internal/run", Test="TestExample")
        run.return_value = subprocess.CompletedProcess([], 0, "")
        for result in [{}, {"Test": None}, {"Test": "TestExample/part"}, {"Action": "skip"},
                       {"Package": "ai-harness/internal/pr"}]:
            run.return_value.stdout = json.dumps({**event, **result})
            self.assertEqual(run_named_test(name), "unknown" if result else "met")
        run.return_value.stdout = ""
        self.assertEqual(run_named_test(name), "unknown")
        run.return_value.returncode = 1
        run.return_value.stdout = json.dumps(event)
        self.assertEqual(run_named_test(name), "unknown")
        run.return_value.stdout = json.dumps(dict(event, Action="fail"))
        self.assertEqual(run_named_test(name), "fix")
        for invalid in ("--help", "internal/../run::TestExample", "internal/run::Test.*"):
            with self.assertRaises(ValueError):
                run_named_test(invalid)

    @patch("verify.identify")
    @patch("verify.git")
    def test_merge_requires_same_base_and_content(self, git, identify):
        args = SimpleNamespace(binary="binary", local=None, merge_commit="c"*40, installed=None)
        git.side_effect = ["b"*40, "tree", "other"]
        self.assertEqual(collect(self.plan, args)[0]["observations"][0]["verdict"], "fix")
        self.assertEqual(identify.call_count, 2)
        git.side_effect = ["a"*40]
        with self.assertRaises(ValueError):
            collect(self.plan, args)

    @patch("verify.identify", side_effect=[None, ValueError()])
    @patch("verify.test_result", return_value="met")
    @patch("verify.subprocess.run")
    def test_checkout_changed_during_tests(self, run, test, identify):
        args = SimpleNamespace(binary="binary", local=["internal/run::TestBad", "internal/run::TestOK"],
                               merge_commit=None, installed=None)
        with self.assertRaises(ValueError):
            collect(self.plan, args)
