import json
from pathlib import Path
import tempfile
from unittest import TestCase

from effect_report import report


def trial(arm, **values):
    row = dict(run="a", case="one", suite="s", provider="codex", model="m", advisor="other-advisor", arm=arm,
               claimed=True, accepted=True, hidden=True, regression=True,
               seconds=10, tokens=80, calls=1, usd=None)
    row.update(values)
    return row


def results(*rows):
    with tempfile.TemporaryDirectory() as d:
        path = Path(d)/"trials.jsonl"
        path.write_text("".join(json.dumps(row)+"\n" for row in rows))
        return report([path])["providers"]


class Effects(TestCase):
    def test_claims_costs_and_missing_conditions(self):
        data = results(trial("feedback", hidden=False, usd=3),
                       trial("feedback", run="b", claimed=False, regression=False, tokens=None),
                       trial("feedback", run="c", seconds=22))
        self.assertIsNone(data["claude"])
        arms = data["codex"]["m"]["arms"]
        self.assertIsNone(arms["consult"])
        stats = arms["feedback"]
        self.assertEqual(stats["rate"], 1/3)
        self.assertEqual(stats["bad_claim_rate"], 0.5)
        self.assertEqual(stats["false_accepts"], 2)
        self.assertEqual(stats["regressions"], 1)
        self.assertIsNone(stats["usd_per_success"])
        self.assertIsNone(stats["tokens"])
        self.assertEqual(stats["median_seconds"], 10)

    def test_matched_gains_and_losses(self):
        data = results(trial("feedback", hidden=False), trial("review", calls=3),
                       trial("feedback", case="two"),
                       trial("review", case="two", accepted=False, calls=2),
                       trial("retry", hidden=False, calls=2),
                       trial("retry", run="b"), trial("consult", case="two"),
                       trial("control", model="other"), trial("control", provider="claude"))
        pairs = data["codex"]["m"]["comparisons"]
        self.assertIsNone(pairs["feedback_vs_control"])
        self.assertIsNone(pairs["consult_vs_retry"])
        pair = pairs["review_vs_feedback"]
        self.assertEqual((pair["pair_count"], pair["gained"], pair["lost"]), (2, 1, 1))
        self.assertEqual(pair["mean_cost_delta"]["calls"], 1.5)
        self.assertIsNone(pair["mean_cost_delta"]["usd"])
        self.assertEqual(pairs["review_vs_retry"]["rate_delta"], 1)

    def test_consult_requires_distinct_consistent_advisor(self):
        missing = trial("consult")
        del missing["advisor"]
        with self.assertRaises(ValueError):
            results(missing)
        for advisor in (None, "", "m", "another"):
            with self.subTest(advisor=advisor), self.assertRaises(ValueError):
                results(trial("consult"), trial("consult", run="b", advisor=advisor))
        result = results(trial("review", hidden=False), trial("consult"))
        self.assertEqual(result["codex"]["m"]["comparisons"]["consult_vs_review"]["gained"], 1)

    def test_invalid_or_duplicate(self):
        for changes in ({"arm": "review"}, {"suite": "other"}, {"hidden": None}, {"calls": False},
                        {"tokens": -1}, {"seconds": float("nan")}, {"arm": "unknown"}):
            with self.subTest(changes=changes), self.assertRaises(ValueError):
                results(trial("review"), dict(trial("control"), **changes))
