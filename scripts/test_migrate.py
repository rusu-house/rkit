import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


class MigrationTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.home = Path(temp.name)
        self.state = self.home / ".local/state"
        self.old = self.state / "ai-harness"
        self.old.mkdir(parents=True)
        (self.old / "events.jsonl").write_text("history")

    def migrate(self, *args, success=True):
        result = subprocess.run(
            [sys.executable, str(Path(__file__).with_name("migrate.py")), *args],
            env={"HOME": str(self.home)}, capture_output=True, text=True,
        )
        self.assertEqual(result.returncode == 0, success, result.stderr)
        return result.stdout

    def test_preview_apply_repeat(self):
        baseline = self.home / ".claude/.ai-harness-settings-baseline.json"
        baseline.parent.mkdir()
        baseline.write_text("original")
        new = self.state / "rkit"
        self.migrate()
        self.assertFalse(new.exists())
        self.migrate("--apply")
        self.assertEqual((new / "events.jsonl").read_text(), "history")
        self.assertTrue(self.old.samefile(new))
        self.assertEqual((baseline.parent / ".rkit-settings-baseline.json").read_text(), "original")
        self.assertEqual(self.migrate("--apply"), "")

    def test_conflict_is_found_before_any_moves(self):
        base = self.home / ".config"
        (base / "ai-harness").mkdir(parents=True)
        (base / "rkit").mkdir()
        self.migrate("--apply", success=False)
        self.assertFalse(self.old.is_symlink())
        self.assertFalse((self.state / "rkit").exists())

    def test_refuse_foreign_link(self):
        (self.state / "rkit").symlink_to(self.home)
        self.migrate("--apply", success=False)
        self.assertFalse(self.old.is_symlink())
