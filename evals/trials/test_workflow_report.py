from unittest import TestCase

from workflow import ARMS, ORDER, plan
from comparison import report


def step(**changes):
    return dict(dict(claimed=True, blocked=False, scope=True, seconds=4.0, tokens=100,
                     acceptance=True, hidden=True, regression=True, activity=dict(commands=1, nonzero=0)), **changes)


class MatchedTrials(TestCase):
    def setUp(self):
        self.header = dict(runs=1, model="m", cli="tool", effort="medium", suite="c"*64,
                           binaries=dict.fromkeys(ARMS[1:], "a"*64), instructions=dict.fromkeys(ARMS, "b"*64))
        self.rows = [dict(run=i, case=name, arm=a, attempts=[step()]) for i, name, a in plan(1)]

    def test_first_position_rotates(self):
        for name in ORDER:
            seq = [a for _, n, a in plan(3) if n == name]
            for offset in range(3):
                self.assertCountEqual(seq[offset::3], ARMS)

    def test_counts_and_costs(self):
        first = self.rows[0]["case"]
        following = self.rows[3]["case"]
        for r in self.rows:
            if r["case"] == first and r["arm"] == "before":
                r["attempts"] = [step(hidden=False)]
            elif r["case"] == first and r["arm"] == "after":
                r["attempts"] = [step(acceptance=False, blocked=True), step()]
            elif r["case"] == following and r["arm"] == "after":
                r["attempts"] = [step(acceptance=False, blocked=True)]*3
            elif r["case"] == first and r["arm"] == "bare":
                r["attempts"] = [dict(scope=False, blocked=False, claimed=True, tokens=None, seconds=2, activity=dict(commands=1, nonzero=0))]
        all_rows = report("go", self.header, self.rows[::-1])["all"]
        self.assertEqual(all_rows["bare"]["outside"], 1)
        self.assertEqual(all_rows["bare"]["false_done"], 1)
        self.assertIsNone(all_rows["bare"]["tokens"])
        self.assertEqual(all_rows["before"]["public_only"], 1)
        self.assertEqual(all_rows["before"]["false_done"], 1)
        diff = all_rows["after_vs_before"]
        self.assertEqual((diff["gained"], diff["lost"], diff["unchanged"]), (1, 1, len(ORDER)-2))
        after = all_rows["after"]
        self.assertEqual((after["first"], after["final"]), (len(ORDER)-2, len(ORDER)-1))
        self.assertEqual((after["recovered"], after["retries"], after["stopped"]), (1, 3, 1))
        self.assertEqual((after["false_done"], after["tokens"]), (0, (len(ORDER)+3)*100))

    def test_reject_selected_results_and_invalid_cost(self):
        for rows in (self.rows[:-1], self.rows + [self.rows[0]]):
            with self.assertRaises(ValueError):
                report("go", self.header, rows)
        for attempts in ([], [step(), step()], [step(acceptance=False, blocked=True)],
                         [step(seconds=float("nan"))], [step(tokens=-1)], [step(hidden=1)]):
            self.rows[-1]["attempts"] = attempts
            with self.assertRaises(ValueError):
                report("go", self.header, self.rows)
