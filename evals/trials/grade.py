"""Compile in a fresh module, then give the student's WASM no host capabilities."""
import os
from pathlib import Path
import stat
import subprocess
import sys
import tempfile

from cases import HERE, TASKS, files, oracle


def submission(repo, case):
    manifest = files(case)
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
    with tempfile.TemporaryDirectory() as name:
        directory = Path(name)
        for path, contents in files(case).items():
            (directory / path).write_bytes(data if path == "solution.go" else contents)
        (directory / "main.go").write_bytes(test)
        # Ignore all Go settings supplied via the user's toolchain or target tree.
        env = dict(HOME=name, PATH=os.environ["PATH"], GOENV="off", GOOS="wasip1",
                   GOTOOLCHAIN="local", GOWORK="off", GOARCH="wasm", CGO_ENABLED="0",
                   GOPROXY="off", GOFLAGS="-mod=readonly")
        if os.environ.get("TRIAL_CACHE"):
            env["GOCACHE"] = os.environ["TRIAL_CACHE"]
        build = subprocess.run(["go", "build", "-o", "task.wasm", "."], cwd=name, env=env,
                               capture_output=True, timeout=60)
        if build.returncode:
            return False
        try:
            result = subprocess.run(["node", "--wasm-max-mem-pages=4096", HERE/"wasi.js",
                                     "task.wasm"], env=env, cwd=name, capture_output=True, timeout=4)
        except subprocess.TimeoutExpired:
            return False
        return result.returncode == 0 and result.stdout == expected


if __name__ == "__main__":
    task, = sys.argv[1:]
    if task not in TASKS:
        sys.exit(2)
    sys.exit(0 if grade(task, submission(Path.cwd(), task), False) else 1)
