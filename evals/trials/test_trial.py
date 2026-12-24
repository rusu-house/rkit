"""Offline controls for the evaluator. No model, credentials or GitHub access."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
from subprocess import CompletedProcess
from unittest import TestCase
from unittest.mock import patch

from cases import files, HERE, TASKS
from grade import GradingError, grade, submission
from report import report, changes
from trial import MODES, run, suite_id, trial, independent_review

CONTROLS = "a5712e7280e42c62a29befae5a41f973dcec9d5c"


class Grading(TestCase):
    def test_real_controls(self):
        # Run against past rkit implementations and known-broken predecessors.
        with tempfile.TemporaryDirectory() as tmp, patch.dict(os.environ, TRIAL_CACHE=tmp):
            for case, source, start, end, imports in [
                ("stats", "internal/review/team.go", "func smallDiff", "func singleSeat",
                 '"bytes"; "strconv"'),
                ("fences", "internal/review/report.go", "var fenceStart", "func parseReport(",
                 '"strings"; "regexp"'),
                ("team", "internal/config/routing.go", "func DefaultReviewTeam", "var namePattern",
                 '"errors"'),
            ]:
                code = subprocess.run(["git", "show", f"{CONTROLS}:{source}"], cwd=HERE, check=True,
                                      capture_output=True, text=True).stdout
                fixed = f"package main\nimport ({imports})\n"+code[code.index(start):code.index(end)]
                with self.subTest(case=case):
                    for hidden in (False, True):
                        self.assertTrue(grade(case, fixed.encode(), hidden))
                        self.assertFalse(grade(case, files(case)["solution.go"], hidden))
            for invalid in (b"package stats\n", b'package main\nimport _ "task"\n'):
                self.assertFalse(grade("stats", invalid, False))
            guess = b"package main\nfunc smallDiff(s []byte)bool{return s[0]=='1'}"
            self.assertTrue(grade("stats", guess, False))
            self.assertFalse(grade("stats", guess, True))

    @patch("grade.subprocess.run")
    def test_grader_failure(self, process):
        ok = CompletedProcess([], 0)
        failure = CompletedProcess([], 1, stderr=b"node: OpenSSL configuration error")
        for results in ([ok, failure], [ok, ok, failure]):
            process.side_effect = results
            with self.assertRaises(GradingError):
                grade("stats", b"", False)
        process.side_effect = [ok, CompletedProcess([], 1, stderr=b"./solution.go:2: syntax error")]
        self.assertFalse(grade("stats", b"", False))

    @patch("grade.subprocess.run")
    def test_target_errors_require_matching_module_evidence(self, process):
        ok = CompletedProcess([], 0)
        cgo = b"# task\ncrosscall2: adddynsym: unsupported binary format"
        constraint = "build constraints exclude all Go files in src/syscall/js"
        build = ("package task\n\timports syscall/js: "+constraint).encode()
        dep = dict(ImportStack=["task", "syscall/js"], Err=constraint)
        pkg = dict(ImportPath="task", Imports=["syscall/js"], DepsErrors=[dep])
        for stderr, listing in [
                (cgo, pkg),
                (build, dict(pkg, ImportPath="elsewhere")),
                (build, dict(pkg, Imports=["other"])),
                (build, dict(pkg, Imports=None)),
                (build, dict(pkg, Imports=["syscall/js", 42])),
                (cgo, dict(pkg, Imports="other/runtime/cgo")),
                (build, dict(pkg, DepsErrors=None)),
                (build, dict(pkg, DepsErrors=[dep, None])),
                (build, dict(pkg, DepsErrors=[dict(ImportStack=dep["ImportStack"])])),
                (build, dict(pkg, DepsErrors=[dict(dep, ImportStack=None)])),
                (build, dict(pkg, DepsErrors=[dict(dep, ImportStack=["task", []])])),
                (build, dict(pkg, DepsErrors=[dict(dep, Err=42)])),
                (build, dict(pkg, DepsErrors=[dict(dep, Err="other")])),
                (b"# task\nlink: out of memory", dict(pkg, Imports=["runtime/cgo"]))]:
            process.side_effect = [ok, CompletedProcess([], 1, stderr=stderr),
                                   CompletedProcess([], 0, stdout=json.dumps(listing).encode())]
            with self.assertRaises(GradingError):
                grade("stats", b"", False)
        for broken in [CompletedProcess([], 1), CompletedProcess([], 0, stdout=b"incomplete")]:
            process.side_effect = [ok, CompletedProcess([], 1, stderr=build), broken]
            with self.assertRaises(GradingError):
                grade("stats", b"", False)

    @patch("trial.command")
    @patch("trial.invoke", return_value=(True, 30))
    @patch("trial.grade")
    def test_failures_outside_score(self, grader, invoke, command):
        for phase, effects in (("check", [GradingError()]), ("hidden", [True, GradingError()])):
            with tempfile.TemporaryDirectory() as tmp:
                grader.side_effect = effects
                row = trial(Path(tmp), "stats", "bare", "fake")
                self.assertEqual(row["status"], "error")
                self.assertEqual(row["error"], phase+".GradingError")
                self.assertIsNone(row["correct"])
                path = Path(tmp)/"partial.jsonl"
                path.write_text(json.dumps(row))
                with self.assertRaisesRegex(ValueError, "incomplete trial"):
                    report([path])

    @patch("trial.command")
    def test_review_metrics(self, command):
        for tokens in (None, 12):
            command.side_effect = [CompletedProcess([], 0, stdout=json.dumps(data)) for data in (
                {"review_run": "/tmp/parent"},
                {"reviewers": [{"run_id": "child", "rounds": [{"verdict": "合格"}]}]},
                {}, {"native_tokens": tokens})]
            with tempfile.TemporaryDirectory() as tmp:
                self.assertEqual(independent_review(Path(tmp)/"repo", {}, ""), (True, tokens))
                self.assertEqual(command.call_args.args[0][1:3], ["session", "metrics"])

    def test_scope(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            for path, body in files("team").items():
                (root/path).write_bytes(body)
            self.assertEqual(submission(root, "team"), files("team")["solution.go"])
            (root/"unrelated").touch()
            self.assertIsNone(submission(root, "team"))
            (root/"unrelated").unlink()
            (root/"solution.go").unlink()
            (root/"solution.go").symlink_to(root/"config.go")
            self.assertIsNone(submission(root, "team"))

    @patch("trial.command")
    def test_reject_metered_account(self, command):
        command.return_value.stdout = ""
        command.return_value.stderr = "Logged in using an API key"
        with self.assertRaises(RuntimeError):
            run("example", Path("never-created"))
        self.assertEqual(command.call_count, 1)


class Reporting(TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.root = Path(tmp.name)
        self.addCleanup(tmp.cleanup)

    def sample(self, i, model="new", broken=None):
        rows = []
        for case in TASKS:
            for mode in MODES:
                full = mode == "full"
                rows.append(dict(run=i, suite=suite_id(), model=model, codex="codex",
                                 effort="medium", rkit="test", mode=mode, case=case,
                                 status="accepted", correct=(mode, case) != broken, claimed=True,
                                 public_pass=True, review_pass=True if full else None,
                                 seconds=20 if full else 10, review_seconds=10 if full else None,
                                 tokens=100, review_tokens=None, usd=None))
        path = self.root / str(i)
        path.write_text("".join(json.dumps(row)+"\n" for row in rows))
        return path

    def test_cost_and_sample_guard(self):
        paths = [self.sample(i) for i in range(5)]
        once = report(paths[:1])
        self.assertIsNone(once["modes"]["full"]["tokens_per_success"])
        self.assertIsNone(once["modes"]["bare"]["usd_per_success"])
        self.assertFalse(once["full_vs_minimal"]["inspect_optional_overhead"])
        self.assertTrue(report(paths)["full_vs_minimal"]["inspect_optional_overhead"])
        with self.assertRaises(ValueError):
            report(paths+[paths[0]])

    def test_model_change(self):
        old = self.sample(1, "old", ("bare", "fences"))
        cur = self.sample(2)
        with self.assertRaises(ValueError):
            report([old, cur])
        self.assertEqual(changes(report([old]), report([cur]))["bare"]["now_consistent"],
                         ["fences"])
        self.assertEqual(report([old])["modes"]["bare"]["false_accepts"], 1)
        cur.write_text(cur.read_text().splitlines()[0])
        with self.assertRaises(ValueError):
            report([cur])

    def test_review_separate_from_grading(self):
        path = self.sample(1)
        rows = [json.loads(line) for line in path.read_text().splitlines()]
        full = [r for r in rows if r["mode"] == "full"]
        full[0].update(status="rejected", review_pass=False)
        full[1].update(status="rejected", review_pass=False, correct=False)
        for row in full:
            row.update(review_tokens=5, usd=0.125)
        path.write_text("".join(json.dumps(row)+"\n" for row in rows))
        result = report([path])["modes"]["full"]
        self.assertEqual(result["unattended_correct"], 1)
        self.assertEqual(result["review_caught"], 1)
        self.assertEqual(result["review_rejected_passing"], 1)
        self.assertEqual(result["tokens_per_success"], 315)
        self.assertEqual(result["usd_per_success"], 0.375)
