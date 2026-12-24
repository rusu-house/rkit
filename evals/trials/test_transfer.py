"""Offline grading controls. These tests make no network or model calls."""
import tempfile
from pathlib import Path
from unittest import TestCase

import transfer
from transfer_cases import CASES
from transfer_grade import grade, query, submitted
from repair_loop import ORDER, plan, seed
from scenarios import SCENARIOS


class TestTransfer(TestCase):
    def test_fixtures(self):
        self.assertCountEqual(transfer.ORDER, CASES)
        for name, case in CASES.items():
            with self.subTest(name=name):
                self.assertFalse(grade(case, case.files)["public"])
                self.assertTrue(all(grade(case, case.expected).values()))
                if case.public:
                    self.assertTrue(grade(case, case.files)["regression"])

    def test_scope_and_format(self):
        case = CASES["locale"]
        with tempfile.TemporaryDirectory() as td:
            repo = Path(td)
            for key, value in (case.files | case.expected).items():
                (repo/key).write_text(value)
            self.assertEqual(submitted(repo, case), case.expected)
            (repo/"COPY.md").write_text("changed")
            self.assertIsNone(submitted(repo, case))
            (repo/"COPY.md").write_text(case.files["COPY.md"])
            (repo/"extra.txt").write_text("")
            self.assertIsNone(submitted(repo, case))
        bad = case.expected.copy()
        bad["ja.json"] = '{"saved":"x",'+bad["ja.json"][1:]
        self.assertFalse(grade(case, bad)["public"])

    def test_sql_is_read_only_and_compares_all_rows(self):
        schema = "CREATE TABLE x(i INTEGER);"
        for text in ["select i from x limit 1", "select i from x order by i desc",
                     "with a as (select * from x) delete from x returning i",
                     "select i from x;delete from x", "select name from sqlite_master"]:
            self.assertFalse(query(schema, text, ("INSERT INTO x VALUES (1),(2);", [(1,), (2,)])))
        self.assertTrue(query(schema, "select i from x order by i", ("insert into x values(1),(2);", [(1,), (2,)])))

    def test_paired_runs_and_controls(self):
        for requests, cases, arms in ((transfer.plan, CASES, transfer.ARMS), (plan, ORDER, ("manual", "automatic"))):
            self.assertEqual(set(requests(3)), {(n, case, arm) for n in range(1, 4) for case in cases for arm in arms})
            self.assertEqual(len(list(requests(3))), len(cases)*len(arms)*3)
        for name in ORDER:
            self.assertNotEqual(seed(name), SCENARIOS[name].reference)

    def test_diagnose_grader_refusals_separately_from_wrong_rows(self):
        for query_text, reason in (("select 7", "rows"), ("select unknown", "sql-error"),
                                   ("select random()", "function"), ("select name from sqlite_master", "authorizer"),
                                   ("update t set a=2", "statement-kind")):
            issues = set()
            self.assertFalse(query("create table t(a);", query_text, ("", [(1,)]), issues))
            self.assertEqual(issues, {reason})
