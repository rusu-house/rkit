#!/usr/bin/env python3
"""Review past changes with one rkit binary and compare the must-fix findings."""
import argparse
import concurrent.futures
import json
import os
import pathlib
import subprocess
import sys

HERE = pathlib.Path(__file__).resolve().parent
REPO = HERE.parents[1]
MUST = "必ず直す"


def git(*args, cwd):
    subprocess.run(["git", *args], cwd=cwd, check=True, capture_output=True)


def prepare(case, root):
    """Fetch only the reviewed commit so that later fixes stay out of reach."""
    root.mkdir(parents=True)
    git("init", "-q", "--template=", "-b", "change", cwd=root)
    git("fetch", "-q", str(REPO), case["head"], cwd=root)
    git("reset", "-q", "--hard", case["head"], cwd=root)
    git("remote", "add", "origin", "https://github.com/example/project.git", cwd=root)
    git("update-ref", "refs/remotes/origin/main", case["base"], cwd=root)
    git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main", cwd=root)


def review(case, args):
    home = args.out / args.variant / case["id"]
    result = home / "result.json"
    if result.exists():
        return json.loads(result.read_text())
    prepare(case, home / "repo")
    env = {k: v for k, v in os.environ.items() if not k.startswith(("RKIT_", "HERDR_", "GIT_"))}
    env.update(RKIT_STATE_DIR=str(home / "state"), RKIT_CONFIG=str(args.config.resolve()))
    done = subprocess.run([str(args.rkit.resolve()), "review", "start", "--full", "--base", "origin/main"],
                          cwd=home / "repo", env=env, capture_output=True, text=True)
    if done.returncode:
        return {"id": case["id"], "kind": case["kind"], "error": done.stderr[-500:]}
    parent = json.loads(done.stdout)["review_run"]
    out = subprocess.run([str(args.rkit.resolve()), "review", "findings", parent],
                         cwd=home / "repo", env=env, capture_output=True, text=True, check=True)
    found = [f for f in json.loads(out.stdout)["findings"] if f["severity"] == MUST]
    files = {f["location"].split(":")[0] for f in found}
    row = {"id": case["id"], "kind": case["kind"], "must": len(found), "review": parent,
           "hit": bool(files & set(case["files"])) if case["files"] else None,
           "findings": [f'{f["condition"]} {f["location"]} {f["summary"]}' for f in found]}
    result.write_text(json.dumps(row, ensure_ascii=False, indent=2))
    return row


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--rkit", type=pathlib.Path, required=True, help="binary with the playbook to measure")
    p.add_argument("--variant", required=True, help="name for this playbook")
    p.add_argument("--config", type=pathlib.Path, required=True, help="rkit config that lists the reviewers")
    p.add_argument("--out", type=pathlib.Path, required=True, help="directory outside the repository")
    p.add_argument("--case", action="append", help="run only this case (repeatable)")
    p.add_argument("--jobs", type=int, default=3)
    args = p.parse_args()
    args.out = args.out.resolve()
    cases = [c for c in json.loads((HERE / "cases.json").read_text()) if not args.case or c["id"] in args.case]
    failed = False
    with concurrent.futures.ThreadPoolExecutor(args.jobs) as pool:
        for row in pool.map(lambda c: review(c, args), cases):
            failed |= "error" in row
            print(json.dumps(row, ensure_ascii=False), flush=True)
    return int(failed)


if __name__ == "__main__":
    sys.exit(main())
