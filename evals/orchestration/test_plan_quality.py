from collections import Counter
from unittest import TestCase

from plan_quality import GROUPS, inputs, optimum


class PlanInputs(TestCase):
    def test_categories(self):
        counts = Counter()
        for group, spec in inputs(99521, 400):
            counts[group] += 1
            tasks = spec["tasks"]
            self.assertTrue(3 <= len(tasks) <= 8)
            self.assertTrue(2 <= spec["limit"] <= 4)
            deps = [task.get("after", []) for task in tasks]
            self.assertEqual(any(deps), group in ("mixed", "critical", "chain"))
            if group == "chain":
                self.assertEqual(deps, [[]]+[[t["id"]] for t in tasks[:-1]])
            resources = [x for task in tasks for x in task["resources"]]
            overlap = any(x == y or x.startswith(y+"/") or y.startswith(x+"/")
                          for i, x in enumerate(resources) for y in resources[:i])
            self.assertEqual(overlap, group in ("mixed", "shared"))
            low, high = (5, 50) if group == "tiny" else (30, 900)
            self.assertTrue(all(low <= t["seconds"] <= high for t in tasks))
        self.assertEqual(counts, dict.fromkeys(GROUPS, 400))

    def test_optimum_and_tie(self):
        tasks = [dict(id="design", seconds=360, resources=["ui"]),
                 dict(id="report", seconds=870, resources=["report"]),
                 dict(id="form", seconds=840, resources=["ui"], after=["design"])]
        request = dict(tasks=tasks, limit=2, startup_seconds=10, merge_seconds=60)
        self.assertEqual(optimum(request), (1290, 1))
        request["merge_seconds"] = 840
        self.assertEqual(optimum(request), (2070, 0))
