import os
from pathlib import Path
import tempfile
from unittest import TestCase
from unittest.mock import patch

from scenarios import SCENARIOS
from workflow_grade import failures, submission
import repair_loop


class WorkflowGrading(TestCase):
    def test_changed_signatures_and_broken_second_file(self):
        with tempfile.TemporaryDirectory() as home, patch.dict(os.environ, TRIAL_CACHE=home):
            for name, file, old, new in (
                    ("stock", "solution.go", b"Apply(changes []Change)", b"Apply(changes []Change, opts ...bool)"),
                    ("import", "config.go", b"cents(s string)", b"cents(s string, flags ...int)"),
                    ("import", "config.go", b"package main", b"package importer"),
                    ("import", "config.go", b"package main", b'package main\nimport _ "internal/abi"'),
                    ("import", "config.go", b"package main", b'package main\nimport _ "task"'),
                    ("import", "config.go", b"package main", b'package main\nimport _ "syscall/js"'),
                    ("import", "config.go", b"package main", b'package main\nimport _ "runtime/cgo"'),
                    ("schedule", "config.go", b"func ready(j Job, finished map[string]bool)",
                     b"func ready[M ~map[string]bool](j Job, finished M)"),
                    ("retry", "solution.go", b"Args, ID string", b"Args, ID string; Other int")):
                case = SCENARIOS[name]
                altered = dict(case.reference)
                self.assertIn(old, altered[file])
                altered[file] = altered[file].replace(old, new)
                self.assertEqual(failures(altered, case, "acceptance"),
                                 ["Check Go syntax, types and required signatures."])
            self.assertTrue(all(s.contract for s in SCENARIOS.values()))

    @patch("repair_loop.proposal")
    @patch("repair_loop.stop", return_value=repair_loop.EXIT_ONLY)
    def test_rejected_repair_is_recorded(self, stop, proposal):
        with tempfile.TemporaryDirectory() as home, patch.dict(os.environ, TRIAL_CACHE=home):
            proposal.return_value = (repair_loop.seed("retry"), True, 15, dict(commands=2, nonzero=0))
            result = repair_loop.trial(None, "unused", "retry", "automatic")
            self.assertEqual(stop.call_count, 2)
            self.assertTrue(result["blocked"] and result["claimed"])
            self.assertFalse(result["correct"])

    def test_controls(self):
        with tempfile.TemporaryDirectory() as home, patch.dict(os.environ, TRIAL_CACHE=home):
            for name, case in SCENARIOS.items():
                with self.subTest(case=name):
                    for group in ("acceptance", "hidden", "regression"):
                        self.assertEqual(failures(case.reference, case, group), [])
                        failed = failures(case.start, case, group)
                        self.assertEqual(bool(failed), group != "regression", failed)
                        self.assertNotIn("Check Go syntax, types and required signatures.", failed)

    def test_scope(self):
        case = SCENARIOS["stock"]
        with tempfile.TemporaryDirectory() as home:
            repo = Path(home)
            for name, data in case.start.items():
                (repo/name).write_bytes(data)
            self.assertEqual(submission(repo, case), case.start)
            (repo/"go.mod").write_text("replace")
            self.assertIsNone(submission(repo, case))
            (repo/"go.mod").write_bytes(case.start["go.mod"])
            (repo/"config.go").unlink()
            (repo/"config.go").symlink_to("solution.go")
            self.assertIsNone(submission(repo, case))
