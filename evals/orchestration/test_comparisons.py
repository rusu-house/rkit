"""Offline controls for the comparisons. Do not invoke a model or edit a checkout."""
import json
from pathlib import Path
import random
import tempfile
from unittest import TestCase

import continuity
import evidence
import routes


class TestComparisons(TestCase):
    def test_case_coverage_and_equivalent_choices(self):
        self.assertEqual(set(routes.REQUESTS), set(routes.ALLOWED))
        ids = {"1": "independent-runners", "2": "no-delegation"}
        item = {"method": "split", "brief": "独立に調査", "check": "結合テスト"}
        rows = list(routes.grade(json.dumps(dict.fromkeys(ids, item)), ids))
        self.assertEqual([x["match"] for x in rows], [True, False])
        item["method"] = "tools"
        self.assertTrue(all(x["match"] for x in routes.grade(json.dumps(dict.fromkeys(ids, item)), ids)))
        for invalid in ["[]", "invalid", '{"1": {}, "2": {"method": []}}']:
            self.assertFalse(any(x["match"] for x in routes.grade(invalid, ids)))
        for raw in ({"1": item}, {"1": item, "2": {}}, {"1": item, "3": item}):
            answers = list(routes.grade(json.dumps(raw), ids))
            self.assertEqual([x["match"] for x in answers], [True, False])
        for partial in ({"method": "tools"}, dict(item, brief=""), dict(item, check=None)):
            answers = list(routes.grade(json.dumps({"1": item, "2": partial}), ids))
            self.assertEqual([x["match"] for x in answers], [True, True])
            self.assertEqual([x["complete"] for x in answers], [True, False])
        invalid_method = dict(item, method="solo")
        answers = list(routes.grade(json.dumps({"1": invalid_method, "2": item}), ids))
        self.assertEqual([x["match"] for x in answers], [False, True])
        self.assertEqual([x["complete"] for x in answers], [True, True])

    def test_checkpoint_schema_and_facts(self):
        key = "limit"
        _, _, _, file, _, action, _, result = continuity.TASKS[key]
        def grade(values, source):
            return continuity.grade(key, json.dumps(dict(result=values, evidence=source, next=action)))
        self.assertTrue(grade(result, file)["correct"])
        self.assertFalse(grade([1, 0, 1], file)["equivalent"])
        self.assertFalse(grade(result, [file])["correct"])
        self.assertTrue(grade(result, [file])["equivalent"])
        self.assertFalse(grade(result, [file, "other"])["equivalent"])
        self.assertTrue(grade(None, None)["unknown"])
        self.assertFalse(continuity.grade(key, "bad")["unknown"])

    def test_log_citations_are_verbatim(self):
        name = "long-log"
        with tempfile.TemporaryDirectory() as tmp:
            repo = Path(tmp)
            quotes = ["12:34 " + q for q in evidence.CASES[name][1]]
            (repo/"service.log").write_text("\n".join(quotes))
            answer = dict(evidence.EXPECTED[name], quotes=quotes)
            self.assertTrue(evidence.grade(name, json.dumps(answer), repo)["correct"])
            quotes[0] += " edited"
            self.assertFalse(evidence.grade(name, json.dumps(answer), repo)["correct"])
            self.assertFalse(evidence.grade(name, "{}", repo)["correct"])

    def test_later_correction_requires_new_source_and_value(self):
        self.assertEqual(set(continuity.TASKS), set(continuity.REVISIONS))
        for name, (latest, source, answer) in continuity.REVISIONS.items():
            previous = continuity.TASKS[name]
            note = continuity.brief(name, None, revised=True)
            self.assertEqual(note["evidence"], previous[3])
            self.assertEqual(note["summary"], latest)
            self.assertIn(source, latest)
            for result in (answer, previous[-1]):
                for filename in (source, previous[3]):
                    raw = json.dumps(dict(result=result, evidence=filename, next=previous[5]))
                    self.assertEqual(continuity.grade(name, raw, True)["correct"],
                                     result == answer and filename == source)
                    self.assertEqual(continuity.grade(name, raw)["correct"],
                                     result == previous[-1] and filename == previous[3])

    def test_each_required_source_needs_an_anchor(self):
        name = "multi-file"
        citations = {"jobrunner/"+key: [min(rows)] for key, rows in evidence.TRACE.items()}
        obj = dict(evidence.EXPECTED[name], evidence=citations)
        with tempfile.TemporaryDirectory() as tmp:
            repo = Path(tmp)
            evidence.multi_file(repo, random.Random(7501))
            self.assertTrue(evidence.grade(name, json.dumps(obj), repo)["correct"])
            citations.update({"settings.toml": [2], "tenants/t-001.json": [1]})
            self.assertTrue(evidence.grade(name, json.dumps(obj), repo)["correct"])
            (repo/".git").mkdir()
            (repo/".git/config").write_text("private")
            citations[".git/config"] = [1]
            self.assertFalse(evidence.grade(name, json.dumps(obj), repo)["correct"])
            del citations[".git/config"]
            for value in ([True], [1, 9999], [1, False], [1, 0], [1, "2"], []):
                citations["jobrunner/scheduler/limits.py"] = value
                self.assertFalse(evidence.grade(name, json.dumps(obj), repo)["correct"])
            citations["jobrunner/scheduler/limits.py"] = [1]
            citations["../elsewhere"] = [1]
            self.assertFalse(evidence.grade(name, json.dumps(obj), repo)["correct"])
            del citations["../elsewhere"], citations["jobrunner/scheduler/limits.py"]
            self.assertFalse(evidence.grade(name, json.dumps(obj), repo)["correct"])
