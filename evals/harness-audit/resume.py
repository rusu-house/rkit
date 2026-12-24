"""Measure resuming eight independent checks. No agents, network or user config."""
import argparse
import json
import os
from pathlib import Path
import shlex
import statistics
import subprocess
import sys
import tempfile
import time


CHECK = """import sys
from solution import total
cases = [([1],1), ([2,3],5), ([-1,1],0), ([0],0), ([-3],-3),
         ([7,7],14), ([1,2,3],6), ([],0)]
i = int(sys.argv[1])
with open('../calls', 'a') as log:
    print(i, file=log)
values, expected = cases[i]
raise SystemExit(int(total(values) != expected))
"""
GOOD = "def total(values): return sum(values)\n"
BAD = "def total(values): return sum(values) if values else None\n"


def trial(binary):
    with tempfile.TemporaryDirectory() as tmp:
        home = Path(tmp).resolve()
        repo = home / "repo"
        repo.mkdir()
        env = dict(HOME=str(home), PATH=os.environ["PATH"], RKIT_STATE_DIR=str(home / "state"),
                   GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL=os.devnull)
        calls = home / "calls"
        commands = [[sys.executable, "-B", "check.py", str(i)] for i in range(8)]
        checks = [shlex.join(c) for c in commands]

        def run(*argv, code=0):
            r = subprocess.run(argv, cwd=repo, env=env, capture_output=True, text=True, timeout=60)
            if r.returncode != code:
                raise RuntimeError(f"expected exit {code}, got {r.returncode}: {r.stderr}")
            return r.stdout.strip()

        (repo / ".rkit").mkdir()
        (repo / ".rkit/verification.json").write_text(json.dumps(
            dict(mode="enforce", checks=checks, inputs=["check.py"])))
        source = repo / "solution.py"
        source.write_text(GOOD)
        (repo / "check.py").write_text(CHECK)
        run("git", "init", "-q", "--template=", "-b", "main")
        run("git", "add", ".")
        run("git", "-c", "user.name=Trial", "-c", "user.email=trial@example.org",
            "commit", "-qm", "fixture")
        run("git", "update-ref", "refs/remotes/origin/main", "HEAD")
        if binary:
            session = run(binary, "session", "new", "Check totals")

        def step(n, expected, failed=False):
            calls.write_text("")
            start = time.perf_counter()
            if binary:
                flags = [v for check in checks[:n] for v in ("--check", check)]
                run(binary, "session", "continue", session, *flags,
                    code=1 if failed else 10 if n < len(checks) else 0)
            else:
                for i in range(n):
                    run(*commands[i], code=int(failed and i == 7))
            ms = 1000 * (time.perf_counter() - start)
            actual = [int(i) for i in calls.read_text().splitlines()]
            if actual != list(expected):
                raise RuntimeError(f"unexpected check sequence: {actual}")
            return ms

        # Interrupt after seven checks, then submit the entire list again.
        step(7, range(7))
        resumed = step(8, [7] if binary else range(8))
        repeated = step(8, [] if binary else range(8))
        source.write_text(BAD)
        if binary:
            run(binary, "session", "done", session, "stale", code=1)
        changed = step(8, range(8), failed=True)
        if binary:
            run(binary, "session", "done", session, "failed", code=1)
        source.write_text(GOOD + "# fixed\n")
        step(8, range(8))
        if binary:
            run(binary, "session", "done", session, "verified")
        return dict(resume=resumed, repeat=repeated, regression=changed)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("before", "after"):
        parser.add_argument("--" + name, type=Path, required=True)
    parser.add_argument("--repeat", type=int, default=5)
    args = parser.parse_args()
    if args.repeat < 1:
        parser.error("repeat must be positive")
    modes = [("bare", None), ("before", args.before.resolve()), ("after", args.after.resolve())]
    results = {name: [] for name, _ in modes}
    for i in range(args.repeat):
        k = i % len(modes)
        for name, binary in modes[k:] + modes[:k]:
            results[name].append(trial(binary))
    for name, rows in results.items():
        medians = {key: round(statistics.median(row[key] for row in rows), 1) for key in rows[0]}
        print(json.dumps(dict(mode=name, trials=len(rows), median_ms=medians)))


if __name__ == "__main__":
    main()
