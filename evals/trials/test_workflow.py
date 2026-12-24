import os
from pathlib import Path
import tempfile
from unittest import TestCase
from unittest.mock import patch

from scenarios import SCENARIOS
from workflow_grade import failures, submission


class WorkflowGrading(TestCase):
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
