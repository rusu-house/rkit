"""Verify what a failed Make target actually re-runs. No network or model calls."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

MAKE = """.PHONY: check unit integration
check: unit integration
unit integration:
	@"$(PYTHON)" -B checks.py $@
"""
CHECKS = """import sqlite3
import sys
from pathlib import Path
from prices import total

kind = sys.argv[1]
with Path("../log").open("a") as calls:
    print(kind, file=calls)
if kind == "unit":
    assert total([100, 90]) == 190 and total([]) == 0
elif kind == "integration":
    with sqlite3.connect("file:../prices.db?mode=ro", uri=True) as db:
        assert total([row[0] for row in db.execute("select price from orders")]) == 300
else:
    raise ValueError(kind)
"""


def measure(binary, split):
    import sqlite3
    with tempfile.TemporaryDirectory() as directory:
        home = Path(directory).resolve()
        repo = home/"cart"
        repo.mkdir()
        env = dict(HOME=str(home), PYTHON=sys.executable, PATH=os.environ["PATH"],
                   RKIT_STATE_DIR=str(home/"state"), GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1")

        def run(*args, code=0, reason=None):
            p = subprocess.run(args, cwd=repo, text=True, env=env, timeout=30, capture_output=True)
            if p.returncode != code or (reason and reason not in p.stderr):
                raise RuntimeError(f"unexpected result from {args[:2]}: {p.returncode}, {p.stderr}")
            return p.stdout.strip()

        (repo/"Makefile").write_text(MAKE)
        (repo/"checks.py").write_text(CHECKS)
        readme = repo/"README.md"
        readme.write_text("# Cart\n")
        source = repo/"prices.py"
        source.write_text("def total(prices): return sum(prices)\n")
        run("git", "init", "-q", "--template=", "-b", "main")
        run("git", "add", ".")
        run("git", "-c", "user.name=Trial", "-c", "user.email=trial@example.org", "commit", "-qm", "fixture")
        both = ["unit", "integration"]
        flags = [x for name in (both if split else ["check"]) for x in ("--check", "make "+name)]
        job = run(binary, "session", "new", "Check order total", *flags)
        log = home/"log"

        def attempt(expected, code=0):
            log.write_text("")
            run(binary, "session", "continue", job, *flags, code=code)
            calls = log.read_text().splitlines()
            if calls != expected:
                raise ValueError(f"expected {expected}, ran {calls}")
            return calls

        missing = "Required checks not passed on this worktree"
        records = {"missing_db": attempt(both, code=2)}
        run(binary, "session", "done", job, "too early", code=1, reason=missing)
        # Restore a dependency of only the failing target, without editing the checkout.
        db = sqlite3.connect(home/"prices.db")
        try:
            db.executescript("create table orders(price); insert into orders values(100),(200);")
        finally:
            db.close()
        records["resumed"] = attempt(["integration"] if split else both)
        records["unchanged"] = attempt([])
        readme.write_text("# Shopping cart\n")
        records["docs_only"] = attempt(both)
        source.write_text("def total(prices): return sum(prices) + 1\n")
        run(binary, "session", "done", job, "stale", code=1, reason=missing)
        records["broken"] = attempt(["unit"], code=2)
        source.write_text("def total(prices):\n    return sum(prices)\n")
        records["fixed"] = attempt(both)
        run(binary, "session", "done", job, "verified")
        return records


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    binary = parser.parse_args().binary.resolve()
    print(json.dumps({label: measure(binary, split) for label, split in (("single", False), ("split", True))}))
