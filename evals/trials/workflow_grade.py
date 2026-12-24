"""Score only the submitted Go source with the existing isolated Wasm grader."""
from pathlib import Path
import stat
import subprocess
import sys

from grade import GradingError, probe_result
from scenarios import SCENARIOS


def submission(repo, case):
    """Never use the model's repository as a build or hook directory."""
    manifest = case.start
    if {p.name for p in repo.iterdir()} - {".git"} != set(manifest):
        return None
    out = {}
    for name, original in manifest.items():
        p = repo/name
        info = p.lstat()
        if not stat.S_ISREG(info.st_mode) or info.st_nlink != 1 or info.st_size > 32768:
            return None
        data = p.read_bytes()
        if not name.endswith(".go") and data != original:
            return None
        out[name] = data
    return out


def probe(files, expressions, contract=""):
    program = 'package main\nimport "fmt"\n' + contract + '\nfunc main(){\n'
    program += "\n".join('fmt.Print((' + expr + '))' for expr in expressions) + "\n}\n"
    return probe_result(files, files["solution.go"], program.encode(), b"true"*len(expressions))


def failures(files, case, group):
    probes = [(label, expr) for kind, label, expr in case.probes if kind == group]
    if not probes:
        raise ValueError("empty test group")
    result = probe(files, [expr for _, expr in probes], case.contract)
    if result == "passed":
        return []
    if result == "compile":
        return ["Check Go syntax, types and required signatures."]
    if result == "runtime":
        return ["Execution failed. Check for panics or invalid operations."]
    return [label for label, expr in probes if probe(files, [expr]) != "passed"] or ["Inconsistent result"]


if __name__ == "__main__":
    case = SCENARIOS[sys.argv[1]]
    try:
        # The parent generates this worktree from the trusted manifest and
        # regular file contents only. No transcript or hidden case is exposed.
        contents = {name: Path(name).read_bytes() for name in case.start}
        bad = failures(contents, case, "acceptance")
    except (GradingError, OSError, subprocess.SubprocessError):
        print("Grading infrastructure unavailable", file=sys.stderr)
        sys.exit(2)
    for label in bad:
        print("Failed:", label)
    sys.exit(int(bool(bad)))
