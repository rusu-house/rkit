"""Exercise failure and restart boundaries without credentials or a model."""
import json
from pathlib import Path
from types import SimpleNamespace
import subprocess
import tempfile
import traceback
from unittest import TestCase
from unittest.mock import patch

import journal
import trial


class Records(TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.home = Path(temp.name).resolve()
        self.args = SimpleNamespace(out=self.home/"runs.jsonl", resume=False)
        self.keys = [(1, "a", "bare"), (1, "b", "checked")]

    def test_resume_at_a_completed_trial_boundary(self):
        runs = []

        def measure(name, arm, record):
            runs.append((name, arm))
            record({"tokens": 10})

        journal.execute(self.args, {}, self.keys[:1], measure)
        self.args.resume = True
        for header, keys in [({"model": "other"}, self.keys), ({}, self.keys[::-1])]:
            with self.assertRaises(ValueError):
                journal.execute(self.args, header, keys, measure)
        journal.execute(self.args, {}, self.keys, measure)
        self.assertEqual(runs, [("a", "bare"), ("b", "checked")])
        self.assertEqual([r["attempts"] for r in journal.read(self.args.out)[1]], [[{"tokens": 10}]]*2)

    def test_timeout_keeps_the_first_attempt_and_cannot_be_silently_retried(self):
        def measure(name, arm, record):
            record(dict(blocked=True, tokens=37))
            raise subprocess.TimeoutExpired(["private argument"], 5, output="private reply")

        with self.assertRaises(journal.Incomplete) as error:
            journal.execute(self.args, {}, self.keys[1:], measure)
        content = self.args.out.read_text()
        self.assertNotIn("private", content+str(error.exception))
        events = [json.loads(line) for line in content.splitlines()]
        self.assertEqual(events[-2]["data"], {"blocked": True, "tokens": 37})
        self.assertEqual(events[-1]["reason"], "TimeoutExpired")
        self.args.resume = True
        for lines in (events, events[:-1], events[:-2]):
            self.args.out.write_text("".join(json.dumps(e)+"\n" for e in lines))
            with self.assertRaises(journal.Incomplete):
                journal.read(self.args.out)
            with self.assertRaises(journal.Incomplete):
                journal.execute(self.args, {}, self.keys[1:], lambda *_: self.fail("unexpected retry"))

    def test_model_command_failure_contains_no_arguments_or_outputs(self):
        for failure in (subprocess.TimeoutExpired, subprocess.CalledProcessError):
            def fail(args, *unused, **kwargs):
                if failure is subprocess.TimeoutExpired:
                    raise failure(args, 1, stderr="private reply")
                raise failure(1, args, stderr="private reply")
            with patch("trial.command", fail):
                try:
                    trial.message(self.home, trial.environment(self.home), "private task", "private model", "bare")
                except trial.ModelFailure as ex:
                    self.assertIsNone(ex.__context__)
                    text = traceback.format_exc()
                    self.assertIn(failure.__name__, str(ex))
                    for secret in ("private reply", "private model", str(self.home), "filesystem="):
                        self.assertNotIn(secret, text.split("ModelFailure:")[-1])
                else:
                    self.fail("expected the CLI error to stop the measurement")
