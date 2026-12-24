"""Measure resuming real Go tests from an immutable public fixture, not 'make check'."""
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

REVISION = "1364188e0e98566e60a7bf57280cc1d8dcf773b3"
PACKAGES = ("agent", "shell", "core", "config", "install", "origin", "hooks", "memory")
RUNNER = """from pathlib import Path
import subprocess,sys
with Path('../calls').open('a') as f:
    print(sys.argv[1], file=f)
sys.exit(subprocess.run(['go','test','-count=1','./internal/'+sys.argv[1]]).returncode)
"""


def measure(source, before, after, repeats):
    with tempfile.TemporaryDirectory() as tmp:
        home = Path(tmp).resolve()
        repo, log = home/"task", home/"calls"
        env = dict(HOME=str(home), PATH=os.environ["PATH"], RKIT_STATE_DIR=str(home/"state"),
                   GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1",
                   GOCACHE=str(home/"cache"), GOENV="off", GOTOOLCHAIN="local", GOPROXY="off", GOWORK="off")

        def run(*cmd, expected=0, cwd=repo):
            proc = subprocess.run(cmd, text=True, capture_output=True, cwd=cwd, env=env, timeout=300)
            if proc.returncode != expected:
                raise RuntimeError(f"{cmd[0]} {cmd[1]}: expected {expected}, got {proc.returncode}")
            return proc.stdout.strip()

        run("git", "clone", "--quiet", "--no-checkout", "--no-hardlinks", "--template=", "--",
            str(source), repo, cwd=home)
        run("git", "checkout", "--detach", "--quiet", REVISION)
        run("go", "telemetry", "off")
        commands = [[sys.executable, "-B", "measure.py", p] for p in PACKAGES]
        checks = [shlex.join(c) for c in commands]
        flags = [v for check in checks for v in ("--check", check)]
        (repo/"measure.py").write_text(RUNNER)
        (repo/".rkit").mkdir(exist_ok=True)
        (repo/".rkit/verification.json").write_text(json.dumps(dict(
            mode="enforce", inputs=["measure.py"], checks=checks)))
        run("git", "add", "-f", "measure.py", ".rkit/verification.json")
        run("git", "-c", "user.email=trial@example.org", "-c", "user.name=Trial", "commit", "-qm", "trial")
        run("git", "update-ref", "refs/remotes/origin/main", "HEAD")
        run("git", "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
        for cmd in commands:  # warm build cache, never cache test results
            run(*cmd)
        if run("git", "status", "--porcelain"):
            raise ValueError("the fixture was modified")
        arms = [("all", None), ("manual", None), ("before", before), ("after", after)]
        samples = {arm: [] for arm, _ in arms}
        for r in range(repeats):
            i = r % len(arms)
            for arm, binary in arms[i:]+arms[:i]:
                log.write_text("")
                if binary:
                    job = run(binary, "session", "new", "Run package tests")
                    run(binary, "session", "continue", job, *flags[:-2], expected=10)
                else:
                    for cmd in commands[:-1]:
                        run(*cmd)
                if log.read_text().splitlines() != list(PACKAGES[:-1]):
                    raise ValueError("wrong preparation")
                log.write_text("")
                start = time.perf_counter()
                if binary:
                    run(binary, "session", "continue", job, *flags)
                else:
                    for cmd in (commands if arm == "all" else commands[-1:]):
                        run(*cmd)
                elapsed = round(time.perf_counter()-start, 3)
                if log.read_text().splitlines() != list(PACKAGES if arm == "all" else PACKAGES[-1:]):
                    raise ValueError("wrong checks were run")
                if binary:
                    run(binary, "session", "done", job, "verified")
                samples[arm].append(elapsed)
                print(r+1, arm, elapsed, file=sys.stderr, flush=True)
        return dict(revision=REVISION, packages=PACKAGES, go=run("go", "version"),
                    seconds=samples, median={k: round(statistics.median(v), 3) for k, v in samples.items()})


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for key in ("repo", "before", "after"):
        parser.add_argument("--"+key, required=True, type=lambda x: Path(x).resolve())
    parser.add_argument("--execute", action="store_true", help="Run the fixture's Go tests in a temporary clone")
    parser.add_argument("--repeat", type=int, default=4)
    a = parser.parse_args()
    if not a.execute or a.repeat < 1:
        parser.error("--execute and positive --repeat required")
    print(json.dumps(measure(a.repo, a.before, a.after, a.repeat)))
