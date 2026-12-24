"""Offline comparisons check denominators, pairing, costs and data errors."""
from copy import deepcopy
from unittest import TestCase

import comparison
from repair_loop import plan as repair_plan
from transfer import CASES, plan as field_plan


def result():
    return dict(seconds=2, tokens=17, claimed=True, scope=True, correct=True,
                activity=dict(commands=2, nonzero=1))


class Comparison(TestCase):
    def setUp(self):
        self.meta = dict(runs=1, model="fixture", cli="test", effort="medium", binary="a"*64, suite="b"*64)
        self.repairs = [dict(run=i, case=c, arm=a, attempts=[
                            dict(blocked=False, acceptance=True, regression=True, hidden=True, **result())])
                        for i, c, a in repair_plan(1)]
        self.field = []
        for i, name, arm in field_plan(1):
            step = dict(blocked=False, public=True, **result())
            if CASES[name].public:
                step.update(hidden=True, regression=True)
            self.field.append(dict(run=i, case=name, arm=arm, attempts=[step]))

    def test_repair_counts_and_pairs(self):
        rows = self.repairs
        rows[0]["attempts"][0].update(seconds=4, hidden=False, correct=False)
        rows[2]["attempts"][0].update(seconds=3, tokens=None, regression=False, correct=False)
        out = comparison.report("repair", self.meta, rows[::-1])["all"]
        diff = out["automatic_vs_manual"]
        self.assertEqual((diff["gained"], diff["lost"], diff["unchanged"]), (1, 1, 4))
        self.assertEqual(out[rows[2]["arm"]]["regressions"], 1)
        self.assertIsNone(out[rows[2]["arm"]]["tokens"])
        self.assertEqual(out["manual"]["commands"], 12)
        self.assertEqual(out["automatic"]["false_done"], 1)
        self.assertEqual(out, comparison.report("repair", self.meta, rows)["all"])

    def test_rejected_done_is_not_delivered(self):
        rows = self.repairs
        item = next(r["attempts"][0] for r in rows if r["arm"] == "automatic")
        item.update(acceptance=False, correct=False, blocked=True)
        group = comparison.report("repair", self.meta, rows)["all"]["automatic"]
        self.assertEqual((group["stopped"], group["claimed"], group["false_done"]), (1, 5, 0))
        item["blocked"] = False
        with self.assertRaises(ValueError):
            comparison.report("repair", self.meta, rows)

    def test_archived_repair_and_incomplete_new_record(self):
        old = deepcopy(self.repairs)
        for row in old:
            row.update(row.pop("attempts")[0])
            del row["blocked"]
        for row in old[:2]:
            row.update(acceptance=False, correct=False)
        totals = comparison.report("repair", self.meta, old)["all"]
        self.assertEqual(totals["automatic"]["stopped"], 1)
        self.assertEqual(totals["automatic"]["false_done"], 0)
        self.assertEqual(totals["manual"]["false_done"], 1)
        with self.assertRaises(ValueError):
            comparison.index("repair", dict(self.meta, journal=1), old)
        for kind in ("automatic", "manual"):
            row = next(r for r in old if r["arm"] == kind)
            row.update(scope=False)
            for key in ("acceptance", "regression", "hidden"):
                del row[key]
        totals = comparison.report("repair", self.meta, old)["all"]
        self.assertEqual(totals["automatic"]["outside"], 1)
        self.assertEqual(totals["automatic"]["stopped"], 0)

    def test_document_and_sql_retry(self):
        meta = dict(self.meta, instructions=dict.fromkeys(CASES, "c"*64))
        rows = deepcopy(self.field)
        def checked(name):
            return next(r["attempts"] for r in rows if r["case"] == name and r["arm"] == "checked")
        note = checked("links")
        note.insert(0, dict(note[0], blocked=True, correct=False, public=False))
        sql = checked("streak")
        sql[0].update(hidden=False, correct=False, sql_issues=["rows"])
        out = comparison.report("field", meta, rows)
        group = out["all"]["checked"]
        self.assertEqual((group["first"], group["final"], group["recovered"]), (10, 11, 1))
        self.assertEqual((group["commands"], group["tokens"], group["seconds"]), (26, 221, 26))
        self.assertEqual((group["initial_false_done"], group["false_done"]), (2, 1))
        self.assertEqual(group["sql_issues"], {"rows": 1})
        self.assertEqual(out["level"]["hard"]["checked"]["n"], 4)
        self.assertEqual(out["case"]["links"]["checked"]["tokens"], 34)
        for key in ("seconds", "public", "tokens", "activity"):
            broken = deepcopy(rows)
            del broken[0]["attempts"][0][key]
            with self.assertRaises((ValueError, KeyError)):
                comparison.index("field", meta, broken)
        for bad in ({"sql_issues": ["rows"]}, {"acceptance": True}):
            broken = deepcopy(rows)
            broken[0]["attempts"][0].update(bad)
            with self.assertRaises(ValueError):
                comparison.index("field", meta, broken)

    def test_incomplete_and_wrong(self):
        for edited in (self.repairs[:-1], self.repairs[:-1]+self.repairs[:1]):
            with self.assertRaises(ValueError):
                comparison.index("repair", self.meta, edited)
        with self.assertRaises(ValueError):
            comparison.index("repair", self.meta, [dict(self.repairs[0], run=True)]+self.repairs[1:])
        for bad in (dict(correct=False), dict(tokens=-1),
                    dict(activity={"nonzero": 7, "commands": 1}), dict(claimed=1)):
            changed = deepcopy(self.repairs)
            changed[0]["attempts"][0].update(bad)
            with self.assertRaises(ValueError):
                comparison.index("repair", self.meta, changed)
