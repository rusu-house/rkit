"""Measure installed Codex hook overhead without invoking a model or live workers."""
import argparse
import json
import math
import os
from pathlib import Path
import statistics
import subprocess
import tempfile
import time


def percentiles(values):
    return {"p50": round(statistics.median(values), 3),
            "p95": round(sorted(values)[math.ceil(len(values)*.95)-1], 3)}


def bench(binaries, runs, foreign):
    with tempfile.TemporaryDirectory() as root:
        work = Path(root)
        env = {"HOME": root, "PATH": os.defpath, "RKIT_STATE_DIR": root}
        for i in range(foreign):
            folder = work / "runs" / str(i) / "job"
            folder.mkdir(parents=True)
            (folder / "run.json").write_text(json.dumps({"kind": "research", "cwd": "/elsewhere"}))
            (folder / "status.json").write_text('{"state":"blocked"}')
        for name, fields in [
            ("SessionStart", {"source": "startup"}),
            ("PreToolUse", {"tool_name": "exec_command", "tool_input": {"cmd": "git status"}}),
            ("PostToolUse", {"tool_name": "update_plan"}),
            ("Stop", {"session_id": "idle"}),
        ]:
            event = json.dumps(dict(hook_event_name=name, cwd=root, **fields))
            timings = {b: [] for b in binaries}
            for i in range(runs + 1):
                for binary in binaries[::1 if i % 2 else -1]:
                    start = time.monotonic_ns()
                    proc = subprocess.run([binary.resolve(), "codex-hook"], cwd=root, env=env,
                                          input=event, capture_output=True, text=True, timeout=15, check=True)
                    elapsed = (time.monotonic_ns()-start)/1e6
                    if proc.stderr.strip() or proc.stdout.strip() not in ("", "{}"):
                        raise ValueError(f"{name} unexpected hook output: {proc.stdout[:100]} {proc.stderr[:100]}")
                    if i:
                        timings[binary].append(elapsed)
            for binary, values in timings.items():
                print(name, binary, "ms", percentiles(values))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", nargs="+", type=Path)
    parser.add_argument("--runs", type=int, default=20)
    parser.add_argument("--foreign", type=int, default=100)
    args = parser.parse_args()
    if args.runs < 1 or args.foreign < 0:
        parser.error("Use a positive trial count and a nonnegative ledger count")
    bench(args.binary, args.runs, args.foreign)
