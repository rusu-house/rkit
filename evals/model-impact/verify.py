"""Collect independent local evidence from a trusted checkout. No model or forge calls."""
import argparse
import hashlib
import json
from datetime import datetime, timezone
from pathlib import Path
import re
import subprocess
import sys


def git(*args):
    return subprocess.check_output(["git", *args], text=True).strip()


def oid(value):
    if not re.fullmatch(r"(?:[0-9a-f]{40}|[0-9a-f]{64})", value):
        raise ValueError("invalid commit")
    return value


def identify(subject, binary):
    head, base = map(oid, (subject["head"], subject["base"]))
    remote = git("remote", "get-url", "origin")
    match = re.fullmatch(r"(?:https://github.com/|git@github.com:)([\w.-]+/[\w.-]+?)(?:\.git)?", remote)
    if not match or match[1] != subject["repository"] or Path(git("rev-parse", "--show-toplevel")) != Path.cwd():
        raise ValueError("unexpected checkout")
    if git("rev-parse", "HEAD") != head or git("rev-parse", base + "^{commit}") != base:
        raise ValueError("unexpected version")
    if "worktree" in subject:
        if subject["worktree"] != subprocess.check_output(
                [binary, "review-gate", "fingerprint"], text=True).strip():
            raise ValueError("changed files")
    elif git("status", "--porcelain", "--untracked-files=all"):
        raise ValueError("dirty checkout")


def test_result(name):
    match = re.fullmatch(r"((?:cmd|internal)(?:/[a-zA-Z0-9_-]+)+)::(Test[A-Z0-9_][a-zA-Z0-9_]*)", name)
    if not match:
        raise ValueError("invalid test name")
    package, test = match.groups()
    run = subprocess.run(["go", "test", "-count=1", "-json", "-run", f"^{test}$", f"./{package}"],
                         stdout=subprocess.PIPE, text=True)
    # Go exits successfully when no test matches. Require the named test's
    # own final event, distinct from a package or subtest result.
    actions = []
    for line in run.stdout.splitlines():
        try:
            event = json.loads(line)
        except json.JSONDecodeError:
            return "unknown"
        if not isinstance(event, dict):
            return "unknown"
        if (event.get("Package") == f"ai-harness/{package}" and event.get("Test") == test
                and event.get("Action") in ("pass", "fail", "skip")):
            actions.append(event["Action"])
    if run.returncode == 0 and actions == ["pass"]:
        return "met"
    return "fix" if "fail" in actions else "unknown"


def collect(plan, args):
    subject = plan["subject"]
    identify(subject, args.binary)
    rows = []

    def add(check, source, verdict, reference):
        at = datetime.now(timezone.utc).isoformat()
        key = hashlib.sha256(json.dumps([subject, check, reference, at, verdict],
                                        sort_keys=True).encode()).hexdigest()
        rows.append(dict(id=f"{check}-{key}", check=check, source=source, at=at, verdict=verdict))

    if args.local:
        if args.local[0] == args.local[1]:
            raise ValueError("need a distinct control")
        for check, name in zip(("reproduction", "control"), args.local):
            add(check, "test", test_result(name), name)
        run = subprocess.run(["make", "check"], stdout=sys.stderr)
        add("local-checks", "test", "met" if run.returncode == 0 else "unknown", "make check")
    if args.merge_commit:
        merge = oid(args.merge_commit)
        if "worktree" in subject or git("rev-parse", merge + "^1") != subject["base"]:
            raise ValueError("unexpected merge base")
        same = git("rev-parse", merge + "^{tree}") == git("rev-parse", subject["head"] + "^{tree}")
        add("tree-match", "git", "met" if same else "fix", merge)
    if args.installed:
        if ("worktree" in subject or plan["environment"] != "local"
                or not re.fullmatch(r"[0-9a-f]{64}", plan["build"])):
            raise ValueError("expected local release digest")
        actual = hashlib.sha256(args.installed.read_bytes()).hexdigest()
        add("deployment", "deploy", "met" if actual == plan["build"] else "fix", actual)
    if not rows:
        raise ValueError("no observation requested")
    identify(subject, args.binary)
    return [dict(subject=subject, observations=rows,
                 **{k: plan[k] for k in ("environment", "build") if k in plan})]


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("plan", type=Path)
    parser.add_argument("--local", nargs=2, metavar=("REPRODUCTION", "CONTROL"))
    parser.add_argument("--binary", default="rkit")
    parser.add_argument("--merge-commit")
    parser.add_argument("--installed", type=Path)
    options = parser.parse_args()
    try:
        print(json.dumps(collect(json.loads(options.plan.read_text()), options)))
    except (ValueError, KeyError, OSError, TypeError, subprocess.CalledProcessError):
        parser.error("could not verify checkout, plan or observation")
