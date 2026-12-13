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

    def test_missing_intervention_is_not_a_failure(self):
        with patch("replay.call", return_value=(None, "DONE", 15)), \
                patch("replay.failures", return_value=["invalid"]):
            rows = experiment("retry", "m", "a")
        self.assertEqual([r["arm"] for r in rows], ["initial", "control", "feedback"])
        self.assertEqual(rows[-1]["tokens"], 15)
        self.assertTrue(rows[-1]["claimed"])
        self.assertFalse(rows[-1]["accepted"])

    def test_compilation_feedback_and_runtime(self):
        good = FIXED["retry"]
        broken = good + b"\nfunc broken("
        panic = good.replace(b"return true", b'panic("oops")').replace(
            b"return false", b'panic("oops")')
        with tempfile.TemporaryDirectory() as d, patch.dict(os.environ, TRIAL_CACHE=d):
            with patch("replay.call", side_effect=[(broken, "DONE", 1), (good, "DONE", 1)]) as call:
                state = branch("retry", Snapshot(good, ()), "feedback", "m", "a")
                self.assertEqual(state.bad, ())
                detail = call.call_args.args[3]
                self.assertIn("compilation failed", detail)
                self.assertNotIn("failed retry erased", detail)
            self.assertIn("execution failed", failures("retry", panic, "acceptance")[0])

    def test_rejected_mutants(self):
        first = START["retry"].replace(b"i := len(history)-1; i >= 0; i--",
                                        b"i := 0; i < len(history); i++")
        ignored = FIXED["delivery"].replace(b' && r.Summary == "Delivery checks passed for "+head', b'')
        with tempfile.TemporaryDirectory() as d, patch.dict(os.environ, TRIAL_CACHE=d):
            self.assertIn("Most recent match", failures("retry", first, "regression"))
            self.assertIn("Different summary head", failures("delivery", ignored, "regression"))

    def test_sibling_stops_before_next_call(self):
        from threading import Event
        stop = Event()

        def read(*args, **kwargs):
            stop.set()
            return b"data", "suggestion", 1

        with patch("replay.call", side_effect=read) as call:
            with self.assertRaises(RuntimeError):
                branch("retry", Snapshot(b"data", ()), "review", "m", "a", stop)
            self.assertEqual(call.call_count, 1)

    def test_stop_during_init(self):
        from threading import Event
        from replay import call, Cancelled
        stop = Event()
        with patch("replay.command", side_effect=lambda *a: stop.set()), patch("replay.message") as model:
            with self.assertRaises(Cancelled):
                call("retry", START["retry"], "m", "", stop=stop)
            model.assert_not_called()

    def test_multiple_diagnostics(self):
        with patch("replay.probe_result", side_effect=["mismatch", "runtime"]):
            bad = failures("delivery", START["delivery"], "acceptance")
            self.assertEqual(len(bad), 2)
            self.assertIn("execution failed", bad[1])

    def test_root_cause_survives_cancellation(self):
        from replay import paired_cases, Cancelled
        from grade import GradingError

        def worker(case, model, advisor, stop):
            if case == "retry":
                raise GradingError("runtime unavailable")
            stop.wait(2)
            raise Cancelled()

        with patch("replay.experiment", worker):
            with self.assertRaisesRegex(RuntimeError, "retry") as error:
                paired_cases("m", "a")
            self.assertIsInstance(error.exception.__cause__, GradingError)
