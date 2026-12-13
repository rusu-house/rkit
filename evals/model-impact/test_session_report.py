import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

from session_report import report

PRICES = {"small": [1, 0.1, 2], "large": [10, 1, 20]}
SECRET = "private-do-not-copy"


def event(kind, **fields):
    return {"type": "event_msg", "payload": dict(type=kind, **fields)}


def start(i, model="small"):
    return [event("task_started", turn_id=str(i)),
            {"type": "turn_context", "payload": {"model": model}},
            event("user_message", message=SECRET)]


def tokens(n):
    return event("token_count", info={"total_token_usage": {
        "input_tokens": n * 100, "cached_input_tokens": n * 40, "output_tokens": n * 10,
    }})


class Sessions(unittest.TestCase):
    def setUp(self):
        root = tempfile.TemporaryDirectory()
        self.addCleanup(root.cleanup)
        self.root = Path(root.name)

    def write(self, rows, sid=SECRET, source="cli"):
        path = self.root / (sid + ".jsonl")
        meta = {"type": "session_meta", "payload": {"id": sid, "source": source}}
        path.write_text("".join(json.dumps(r) + "\n" for r in [meta, *rows]))
        return path

    def test_cumulative_snapshots_retries_child_and_model_change(self):
        ask = {"type": "response_item", "payload": {"type": "function_call",
               "name": "request_user_input", "arguments": SECRET}}
        parent = self.write([*start(1), ask, ask, tokens(1), tokens(1), event("turn_aborted"),
                             *start(2, "large"), event("user_message"), event("user_message"),
                             tokens(3), event("task_complete", last_agent_message=SECRET)])
        child = self.write([*start(3), tokens(1), event("task_complete")],
                           "child", {"subagent": {"thread_spawn": {}}})
        out = report([parent, child], PRICES)
        self.assertEqual(out["observed_tokens"], dict(fresh=240, cached=160, output=40))
        self.assertAlmostEqual(out["estimated_usd"], (84 + 1680 + 84) / 1e6)
        self.assertEqual(out["child_sessions"], 1)
        self.assertEqual(out["eligible_turns"], 2)
        self.assertEqual(out["question_turns"], 1)
        self.assertEqual(out["aborted"], 1)
        self.assertEqual(out["steered_turns"], 1)
        self.assertEqual(out["intervention_proxy"], 0.5)
        self.assertNotIn(SECRET, json.dumps(out))
        self.assertIsNone(out["estimated_usd_per_accepted"])
        priced = report([parent, child], PRICES, accepted=1)
        self.assertEqual(priced["estimated_usd_per_accepted"], out["estimated_usd"])
        self.assertIsNone(report([parent], PRICES, accepted=0)["estimated_usd_per_accepted"])

    def test_unknown_session_source_is_not_a_human_request(self):
        path = self.write([*start(1), tokens(1), event("task_complete")], source=None)
        out = report([path], PRICES)
        self.assertEqual(out["unknown_source_sessions"], 1)
        self.assertIsNone(out["intervention_proxy"])
        self.assertIsNotNone(out["estimated_usd"])

    def test_missing_data_stays_missing(self):
        path = self.write([*start(1), tokens(1), event("task_complete")])
        out = report([path], {})
        self.assertIsNone(out["estimated_usd"])
        self.assertEqual(out["unpriced_sessions"], 1)
        self.assertEqual(out["intervention_proxy"], 0)
        path = self.write([*start(1), tokens(1), event("task_complete"),
                           *start(2), tokens(1), event("turn_aborted")])
        out = report([path], PRICES)
        self.assertEqual(out["missing_usage_turns"], 1)
        self.assertIsNone(out["estimated_usd"])
        path = self.write([*start(1), tokens(1)])
        out = report([path], PRICES)
        self.assertIsNone(out["estimated_usd"])
        self.assertIsNone(out["intervention_proxy"])
        self.assertEqual(out["unfinished"], 1)

    def test_invalid_or_duplicate_inputs_cannot_lower_cost(self):
        path = self.write([*start(1), tokens(1), event("task_complete")])
        with self.assertRaises(ValueError):
            report([path, path], PRICES)
        for rate in [-1, True, float("nan")]:
            with self.assertRaises(ValueError):
                report([path], {"small": [1, rate, 2]})
        path = self.write([*start(1), tokens(2), tokens(1), event("task_complete")])
        with self.assertRaises(ValueError):
            report([path], PRICES)

    def test_cli_never_echoes_paths_messages_or_bad_rows(self):
        path = self.write([*start(1), tokens(1), event("task_complete")])
        for valid in (True, False):
            if not valid:
                with path.open("a") as f:
                    f.write(SECRET)
            before = path.read_bytes()
            cmd = [sys.executable, "-B", Path(__file__).with_name("session_report.py"), path]
            proc = subprocess.run(cmd, capture_output=True, text=True)
            self.assertEqual(proc.returncode, 0 if valid else 2)
            self.assertNotIn(SECRET, proc.stdout + proc.stderr)
            self.assertEqual(path.read_bytes(), before)
            if not valid:
                self.assertEqual(proc.stdout, "")
