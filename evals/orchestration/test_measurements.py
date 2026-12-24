"""Exercise matched observations and reject selection or inconsistent grading."""
from copy import deepcopy
import json
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest import TestCase
from unittest.mock import patch

from compare_results import read, report
import continuity
import evidence
import experiment
import resume_code
import routes

HEADER = dict(runs=1, model="test", cli="fake", effort="medium")
COST = dict(seconds=1, tokens=10)


class Measurements(TestCase):
    def test_no_duplicate_keys_in_observations(self):
        with TemporaryDirectory() as temp:
            path = Path(temp)/"events.jsonl"
            for raw in ('{}\n{"arms":{"after":false,"after":true}}',
                        '{"journal":1}\n{"event":"start","case":"quota","run":1,"arm":"note"}\n'
                        '{"event":"attempt","data":{"role":"writer","role":"note"}}\n{"event":"finish"}'):
                path.write_text(raw)
                with self.assertRaisesRegex(ValueError, "duplicate field"):
                    read("code", path)

    def test_distinct_checks(self):
        checks = [c for example in resume_code.CASES.values() for c in example.checks]
        self.assertEqual(len(checks), 85)
        self.assertEqual(len(set(checks)), len(checks))

    def test_duplicate_and_nonfinite_response_fields(self):
        self.assertEqual(experiment.response('{"x": {"n": 1}}'), {"x": {"n": 1}})
        for value in ('{"x": {"n": 0, "n": 1}}', '{"n": NaN}', '{"n": Infinity}'):
            self.assertIsNone(experiment.response(value))

    def test_writer_and_all_arms_must_be_present(self):
        step = dict(COST, correct=True, asked=False, claimed=True, edited=True, scope=True)
        rows = [dict(case=name, run=1, writer=COST, arms={a: step.copy() for a in resume_code.ARMS})
                for name in resume_code.CASES]
        rows[0]["arms"]["after"]["correct"] = False
        rows[1]["arms"]["before"]["tokens"] = None
        out = report("code", HEADER, rows)
        self.assertEqual(out["writer"]["n"], 4)
        self.assertEqual(out["all"]["after"]["false_done"], 1)
        self.assertIsNone(out["all"]["before"]["tokens"])
        for invalid in (rows[:-1], rows+rows[:1], rows[1:]+rows[1:2]):
            with self.assertRaises(ValueError):
                report("code", HEADER, invalid)
        for invalid in (dict(seconds=float("nan")), dict(tokens=-2), dict(asked=True), dict(scope=False)):
            changed = deepcopy(rows)
            changed[0]["arms"]["before"].update(invalid)
            with self.assertRaises(ValueError):
                report("code", HEADER, changed)
        del rows[0]["arms"]["before"]
        with self.assertRaises(ValueError):
            report("code", HEADER, rows)

    def test_order_and_unfinished_journal(self):
        with TemporaryDirectory() as temp:
            path = Path(temp)/"results.jsonl"
            events = [dict(HEADER, journal=1), dict(event="start", case="quota", run=1, arm="note")]
            roles = ["writer", *resume_code.order(1, 1)]
            events += [dict(event="attempt", data=dict(COST, role=name)) for name in roles]
            events.append(dict(event="finish"))
            def load(items):
                path.write_text("".join(json.dumps(it)+"\n" for it in items))
                return read("code", path)[1]
            rows = load(events)
            self.assertEqual(rows[0]["writer"]["role"], "writer")
            self.assertEqual(set(rows[0]["arms"]), set(resume_code.ARMS))
            for bad in (events[:-1], events[:2]+events[3:], events[:3]+events[4:5]+events[3:]):
                with self.assertRaises(ValueError):
                    load(bad)

    def test_same_tasks_in_each_batch(self):
        rows = []
        for i in range(2):
            names = list(routes.ALLOWED)[i::2]
            for arm in ("bare", "before", "after"):
                plans = [dict(case=k, match=True, method=min(routes.ALLOWED[k])) for k in names]
                rows.append(dict(COST, run=1, arm=arm, batch=i, plans=plans))
        out = report("routes", HEADER, rows)
        self.assertEqual(out["all"]["after"]["match"], 12)
        self.assertEqual(out["requests"]["after"]["tokens"], 20)
        for row in rows:
            for plan in row["plans"]:
                plan["complete"] = True
        rows[0]["plans"][0]["complete"] = False
        counted = report("routes", dict(HEADER, method_only=True), rows)
        self.assertEqual(counted["all"]["bare"]["match"], 12)
        self.assertEqual(counted["all"]["bare"]["complete"], 11)
        rows[1]["plans"][0].update(method=None, match=False)
        counted = report("routes", dict(HEADER, method_only=True), rows)
        self.assertEqual(counted["all"]["before"]["match"], 11)
        self.assertEqual(counted["all"]["before"]["complete"], 12)
        for invalid in (1, 0, "false", None):
            with self.assertRaises(ValueError):
                report("routes", dict(HEADER, method_only=invalid), rows)
        rows[1]["plans"][0]["complete"] = 10
        with self.assertRaises(ValueError):
            report("routes", dict(HEADER, method_only=True), rows)
        rows[1]["plans"][0]["complete"] = True
        rows[0]["plans"].reverse()
        with self.assertRaises(ValueError):
            report("routes", HEADER, rows)
        rows[0]["plans"].reverse()
        rows[0]["plans"][0]["match"] = False
        with self.assertRaises(ValueError):
            report("routes", HEADER, rows)

    def test_handoff_missing_facts_and_wrong_format(self):
        rows = [dict(COST, **continuity.grade(name, "{}"), case=name, run=1, arm=arm)
                for name in continuity.TASKS for arm in continuity.ARMS]
        self.assertEqual(report("continuity", HEADER, rows)["all"]["before"]["correct"], 0)
        for invalid in (dict(unknown=True), dict(evidence=True, evidence_in_list=True, structured=True),
                        dict(next_step=True)):
            with self.assertRaises(ValueError):
                report("continuity", HEADER, [dict(rows[0], **invalid)]+rows[1:])
        rows[0]["correct"] = True
        with self.assertRaises(ValueError):
            report("continuity", HEADER, rows)

    def test_all_evidence_keys_are_required(self):
        rows = []
        for arm in ("bare", "rkit"):
            for name, facts in evidence.EXPECTED.items():
                keys = evidence.TRACE if name == "multi-file" else ["verbatim", "override", "rejection", "attempts"]
                rows.append(dict(COST, case=name, arm=arm, seed=7501, correct=True, structured=True,
                                 facts=dict.fromkeys(facts, True), evidence=dict.fromkeys(keys, True)))
        self.assertEqual(report("evidence", HEADER, rows)["all"]["rkit"]["correct"], 2)
        with self.assertRaises(ValueError):
            report("evidence", dict(HEADER, locations=True), rows)
        with self.assertRaises(ValueError):
            report("evidence", HEADER, [dict(rows[0], structured=False)]+rows[1:])
        rows[0]["facts"].popitem()
        with self.assertRaises(ValueError):
            report("evidence", HEADER, rows)

    @patch("experiment.command")
    def test_reject_metered_account(self, execute):
        execute.return_value.stdout = "Logged in with API key"
        execute.return_value.stderr = ""
        with self.assertRaises(RuntimeError):
            experiment.version_info(Path("."))
        self.assertEqual(execute.call_count, 1)
