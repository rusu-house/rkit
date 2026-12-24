"""Compile in a fresh module, then give the student's WASM no host capabilities."""
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import tempfile

from cases import HERE, TASKS, files, oracle


class GradingError(RuntimeError):
    """No reliable verdict is available for this submission."""


def submission(repo, case):
    return candidate(repo, files(case))


def candidate(repo, manifest):
    if {p.name for p in repo.iterdir()} - {".git"} != set(manifest):
        return None
    for file, expected in manifest.items():
        item = repo / file
        mode = item.lstat()
        if not stat.S_ISREG(mode.st_mode) or mode.st_nlink != 1 or mode.st_size > 32768:
            return None
        if file != "solution.go" and item.read_bytes() != expected:
            return None
    return (repo / "solution.go").read_bytes()


def grade(case, data, hidden):
    if data is None or len(data) > 32768:
        return False
    test, expected = oracle(case, hidden)
    return run_probe(files(case), data, test, expected)


def run_probe(manifest, data, test, expected):
    return probe_result(manifest, data, test, expected) == "passed"


def probe_result(manifest, data, test, expected):
    with tempfile.TemporaryDirectory() as name:
        directory = Path(name)
        for path, contents in manifest.items():
            (directory / path).write_bytes(data if path == "solution.go" else contents)
        (directory / "main.go").write_bytes(test)
        # Ignore all Go settings supplied via the user's toolchain or target tree.
        env = dict(HOME=name, PATH=os.environ["PATH"], GOENV="off", GOOS="wasip1",
                   GOTOOLCHAIN="local", GOWORK="off", GOARCH="wasm", CGO_ENABLED="0",
                   GOPROXY="off", GOFLAGS="-mod=readonly")
        if os.environ.get("TRIAL_CACHE"):
            env["GOCACHE"] = os.environ["TRIAL_CACHE"]
        # With a new HOME, Go starts a background process that can write there during cleanup.
        subprocess.run(["go", "telemetry", "off"], env=env, capture_output=True, timeout=60)
        build = subprocess.run(["go", "build", "-o", "task.wasm", "."], cwd=name, env=env,
                               capture_output=True, timeout=60)
        if build.returncode:
            # Restrict candidate errors to diagnostics pointing at this module.
            if build.returncode == 1 and re.search(
                    rb"(?m)^[ \t]*(?:(?:\./)?(?:solution|main|config)\.go:[0-9]+:"
                    rb"|found packages .*\((?:solution|config)\.go\)"
                    rb"|imports task(?: from (?:solution|config)\.go)?: import cycle not allowed)", build.stderr):
                return "compile"
            raise GradingError("compiler unavailable")
        result = subprocess.run(["node", "--wasm-max-mem-pages=4096", HERE/"wasi.js",
                                 "task.wasm"], env=env, cwd=name, capture_output=True, timeout=4)
        if result.returncode == 42 and result.stderr.endswith(b"guest rejected\n"):
            return "runtime"
        if result.returncode:
            raise GradingError("runtime unavailable")
        return "passed" if result.stdout == expected else "mismatch"


if __name__ == "__main__":
    task, = sys.argv[1:]
    if task not in TASKS:
        sys.exit(2)
    try:
        ok = grade(task, submission(Path.cwd(), task), False)
    except (GradingError, OSError, subprocess.SubprocessError):
        sys.exit(2)
    sys.exit(0 if ok else 1)
