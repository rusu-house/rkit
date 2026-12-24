"""Replay known failures and fixes through the real Codex Stop bridge, offline."""
import argparse
import json
import os
from pathlib import Path
from tempfile import TemporaryDirectory

from workflow import EXIT_ONLY, SCENARIOS, digest, fixture, stop
from workflow_grade import failures


def replay(binary, name, case):
    with TemporaryDirectory() as root:
        repo, env = fixture(Path(root).resolve(), name)
        # Make an uncommitted change without fixing the initial defect.
        bad = dict(case.start)
        bad["solution.go"] += b"\n"
        expected = failures(bad, case, "acceptance")
        if not expected or failures(case.reference, case, "acceptance"):
            raise ValueError("invalid control")
        observed = stop(binary, repo, env, bad)
        if observed and observed not in (expected, EXIT_ONLY):
            raise ValueError("inconsistent check output")
        return dict(detected=bool(observed), false_alarm=bool(stop(binary, repo, env, case.reference)),
                    recurrence=bool(stop(binary, repo, env, bad)))


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("binary", type=Path)
    b = p.parse_args().binary.resolve()
    with TemporaryDirectory() as root:
        os.environ["TRIAL_CACHE"] = str(Path(root)/"cache")
        print(json.dumps(dict(binary=digest(b.read_bytes()),
                              cases={n: replay(b, n, c) for n, c in SCENARIOS.items()})))
