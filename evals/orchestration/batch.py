"""Compare one and two Codex workers on frozen public sources. Explicit opt-in only."""
import argparse
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import time

BASE = "ba387479b7411877f6273d8d685a22f247a7b36b"
QUESTIONS = [
    ("Identify the file and function implementing the small diff limits. Give both numeric limits with units.", ["delivery.go", "smallDiff", "8", "200"]),
    ("Identify the function and file that parse the PR ship timeout, its default and maximum seconds.", ["ship.go", "ship", "600", "86400"]),
]
RENAMES = [
    ("internal/run", {"projectCommand": "projectCheck", "checkReport": "checkResults", "mergeGaps": "combineGaps"}),
    ("internal/review", {"smallDiff": "smallChange", "deliveryTeam": "shippingTeam", "reviewLimit": "roundLimit"}),
]


def execute(args, root, env):
    return subprocess.run(args, cwd=root, text=True, env=env, check=True,
                          stdout=subprocess.PIPE, timeout=500).stdout.strip()


def fixture(repo, root, env):
    paths = subprocess.check_output(["git", "ls-tree", "-r", "--name-only", BASE, "--",
                                     "internal/run", "internal/pr", "internal/review"], cwd=repo, text=True)
    source = {}
    for name in paths.splitlines():
        if not name.endswith(".go"):
            continue
        dest = root / name
        dest.parent.mkdir(exist_ok=True, parents=True)
        source[name] = subprocess.check_output(["git", "show", BASE + ":" + name], cwd=repo)
        dest.write_bytes(source[name])
    execute(["git", "init", "-qb", "main"], root, env)
    execute(["git", "add", "internal"], root, env)
    execute(["git", "-c", "user.name=Test", "-c", "user.email=test@example.org",
             "-c", "commit.gpgsign=false", "commit", "-qm", "fixture"], root, env)
    return source


def expected(source, indices):
    goal = source.copy()
    for i in indices:
        prefix, mapping = RENAMES[i]
        for name, original in source.items():
            if name.startswith(prefix + "/"):
                for old, new in mapping.items():
                    original = re.sub(rb"\b" + old.encode() + rb"\b", new.encode(), original)
                goal[name] = original
    return goal


def matches(tree, goal):
    if tree.is_symlink() or not tree.is_dir():
        return False
    found = set()
    for path in tree.rglob("*"):
        name = path.relative_to(tree).as_posix()
        if name.split("/")[0] == ".git":
            continue
        if path.is_symlink():
            return False
        if not path.is_dir():
            if name not in goal or not path.is_file() or path.stat().st_size != len(goal[name]):
                return False
            if path.read_bytes() != goal[name]:
                return False
            found.add(name)
    return found == set(goal)


def trial(binary, root, env, source, role, strategy):
    groups = [[0, 1]] if strategy == "combined" else [[0], [1]]
    dirs = []
    start = time.monotonic()
    for indices in groups:
        if role == "investigator":
            question = " ".join(QUESTIONS[i][0] for i in indices)
        else:
            question = ("In the listed directories, replace the following whole identifiers in every Go file "
                        "(including tests and comments), preserving all other bytes and files. This is a source "
                        "subset. Check with grep only. " + " ".join(
                            RENAMES[i][0] + ": " + str(RENAMES[i][1]) for i in indices))
        task = question + " No network, publication or delegation. Answer concisely."
        dirs.append(execute([binary, "session", "new", task], root, env))
    out = execute([binary, "worker", "exec", *dirs, "--role", role, "--kind", "codex",
                   "--parallel", "2" if strategy == "parallel" else "1", "--timeout", "210"], root, env)
    rows = json.loads(out)
    passed = len(rows) == len(groups)
    if not passed:
        raise ValueError("Unexpected worker count")
    tokens = []
    calls = []
    for row, indices, directory in zip(rows, groups, dirs):
        tree = Path(row["checkout"])
        if role == "investigator":
            text = Path(row["report"]).read_text().replace(",", "")
            answer_ok = all(re.search(r"(?<![a-zA-Z_0-9])" + re.escape(value) + r"(?![a-zA-Z_0-9])", text)
                          for i in indices for value in QUESTIONS[i][1])
            if not answer_ok:
                print("Some expected keywords missing", file=sys.stderr)
            passed &= answer_ok and matches(tree, source)
        else:
            passed &= matches(tree, expected(source, indices))
        metrics = json.loads(execute([binary, "session", "metrics", directory], root, env))
        tokens.append(metrics["native_tokens"])
        calls.append(metrics["native_calls"])
    return dict(role=role, strategy=strategy, passed=passed,
                assignments=len(groups), native_calls=sum(calls),
                wall_seconds=round(time.monotonic()-start, 2),
                tokens=sum(tokens) if None not in tokens else None)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--run", action="store_true", required=True,
                        help="up to 10 assignments and 15 Codex CLI launches including rkit retries")
    parser.add_argument("--binary", default="rkit")
    parser.add_argument("--repo", type=Path, default=Path.cwd())
    parser.add_argument("--role", choices=["investigator", "implementer"])
    parser.add_argument("--strategy", choices=["combined", "serial", "parallel"])
    args = parser.parse_args()
    binary = shutil.which(args.binary)
    if not binary:
        parser.error("rkit not found")
    binary = str(Path(binary).resolve())
    if any(os.getenv(key) for key in ("GIT_DIR","GIT_WORK_TREE","GIT_INDEX_FILE")):
        parser.error("Use the default Git environment")
    routes = {}
    for role in ("investigator","implementer"):
        route = json.loads(execute([binary, "worker", "resolve", "--kind", "codex", "--role", role],
                                   args.repo, os.environ))[0]
        routes[role] = {k: route.get(k) for k in ("model", "effort")}
    print(json.dumps({"base": BASE, "routes": routes}), flush=True)
    with tempfile.TemporaryDirectory() as tmp:
        env = dict(os.environ, RKIT_STATE_DIR=str(Path(tmp)/"state"),
                   GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1")
        root = Path(tmp) / "fixture"
        root.mkdir()
        source = fixture(args.repo, root, env)
        for role in ["investigator", "implementer"]:
            if args.role and args.role != role:
                continue
            variants = ["combined", "serial", "parallel"]
            if role == "implementer":
                variants.reverse()
            for variant in variants:
                if not args.strategy or args.strategy == variant:
                    print(json.dumps(trial(binary, root, env, source, role, variant)), flush=True)


if __name__ == "__main__":
    main()
