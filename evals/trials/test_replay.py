import os
import tempfile
from unittest import TestCase
from unittest.mock import patch

from replay import branch, experiment, failures, Snapshot, LIMIT
from replays import START, FIXED


class Replay(TestCase):
    def test_behavior(self):
        with tempfile.TemporaryDirectory() as d, patch.dict(os.environ, TRIAL_CACHE=d):
            for case in START:
                for group in ("acceptance", "hidden", "regression"):
                    with self.subTest(case=case, group=group):
                        self.assertEqual(bool(failures(case, START[case], group)), group != "regression")
                        self.assertEqual(failures(case, FIXED[case], group), [])

    @patch("replay.failures", return_value=["failed again"])
    @patch("replay.call", return_value=(b"bad", "DONE", 10))
    def test_bound(self, call, check):
        for arm in ("control", "feedback"):
            call.reset_mock()
            check.reset_mock()
            got = branch("retry", Snapshot(b"start", ("first failure",)), arm, "m", "a")
            self.assertEqual((got.calls, got.tokens, check.call_count), (LIMIT, 10*LIMIT, LIMIT))
            self.assertEqual(call.call_args_list[1].args[1], b"bad")
            for i, label in enumerate(["first failure", "failed again"]):
                self.assertEqual(label in call.call_args_list[i].args[3], arm == "feedback")

    def test_isolated_branches(self):
        edits = []
        grades = []

        def invoke(case, data, model, detail, read_only=False):
            self.assertFalse(grades)
            edits.append((data, model, detail, read_only))
            return (data, "finding-"+model, 3) if read_only else (b"revision", "DONE", 4)

        def check(case, data, group):
            if group != "acceptance":
                grades.append(group)
            return ["failed test"] if data == START[case] else []

        with patch("replay.call", invoke), patch("replay.failures", check):
            rows = experiment("retry", "m", "a")
        self.assertEqual(len(edits), 7)
        self.assertEqual([r["calls"] for r in rows], [0, 1, 1, 2, 3, 3])
        self.assertEqual([r["tokens"] for r in rows], [0, 4, 4, 8, 11, 11])
        self.assertEqual([e[1] for e in edits if e[3]], ["m", "a"])
        self.assertIn("finding-m", edits[4][2])
        self.assertIn("finding-a", edits[6][2])
        self.assertTrue(all(e[0] == b"revision" for e in edits[2:]))
        self.assertEqual(len(grades), 12)
