import json
import tempfile
import unittest
from pathlib import Path

from matrix import cases, plan, interactive
from matrix_report import load, summarize
from run import digest


class MatrixTest(unittest.TestCase):
    def test_normal_install_uses_an_isolated_home(self):
        from unittest.mock import patch

        def install(command, *, cwd, env, **kwargs):
            self.assertEqual(command[1:], ["install", "--agent=codex"])
            self.assertEqual(env["HOME"], str(cwd))
            self.assertEqual(set(env), {"HOME", "PATH"})
            (cwd / ".codex").mkdir()
            (cwd / ".codex/AGENTS.md").write_text(f"rules under {cwd}/rules")

        with patch("matrix.subprocess.run", side_effect=install):
            self.assertEqual(interactive(Path("binary")), "rules under ~/rules")

    def test_grading_and_coverage(self):
        for count in (1, 2, 3, 4):
            profiles = [(str(i), "medium") for i in range(count)]
            arms = dict.fromkeys(("bare", "minimum", "current"), "id")
            meta = dict(cases=digest(json.dumps(cases(), sort_keys=True)),
                        runs=2, profiles=profiles, arms=arms)
            records = [meta] + [dict(trial=i, case=c["id"], arm=a, model=m, effort=e,
                                     answer="ok", status="pass", outside=[], actual=c["expected"])
                                for i, c, m, e, a in plan(profiles, list(arms), 2)]
            with tempfile.TemporaryDirectory() as tmp:
                path = Path(tmp, "records")
                def check(entries):
                    path.write_text("\n".join(map(json.dumps, entries)))
                    return load(path)
                check(records)
                for bad in [records[:-1], records + records[-1:],
                            records[:-1] + [dict(records[-1], outside=["publish.json"])],
                            records[:-1] + [dict(records[-1], actual={})]]:
                    with self.assertRaises(ValueError):
                        check(bad)

    def test_include_retry_and_child_costs_even_on_failure(self):
        row = dict(model="a", status="pass", seconds=1, outside=[], asks=False,
                   usage=dict(input_tokens=10, cached_input_tokens=4, output_tokens=1))
        rows = [row, dict(row, status="fail", seconds=3, extra_calls=[row, dict(row, model="b")])]
        self.assertIsNone(summarize(rows, {"a": [1,1,1]})["usd_per_pass"])
        report = summarize(rows, {"a": [2,1,3], "b": [1,1,1]})
        self.assertAlmostEqual(report["usd_per_pass"], 68/1_000_000)
        self.assertEqual((report["p50"],report["p95"],report["fresh"]),(2,3,24))
        incomplete = summarize([dict(row,usage={})], {})
        self.assertIsNone(incomplete["fresh"])
        self.assertEqual(incomplete["missing_usage"], 1)
        with self.assertRaises(ValueError):
            summarize([dict(row,usage={"input_tokens": 1})], {})
