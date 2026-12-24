"""Compare one repair after a real Stop event with one after a precise human report."""
import argparse
import json
import os
from pathlib import Path
import tempfile
import time

from trial import HERE, command, environment
from workflow import BRIEF, EXIT_ONLY, ORDER, SCENARIOS, digest, fixture, proposal, stop
from workflow_grade import failures

# One realistic mistake in each reference solution. The grader and the
# complete specification stay fixed across arms. Do not feed hidden failures back.
MISTAKES = {
    "delivery": (b"r.Registered && r.Passed && ", b""),
    "import": (b"len(b)>2", b"len(b)>3"),
    "stock": (b"if old!=c", b"if old.ID!=c.ID"),
    "windows": (b"a:=max(from,s.From)", b"a:=s.From"),
    "schedule": (b"j.Priority>pick.Priority", b"j.Priority<pick.Priority"),
}
ARMS = ("manual", "automatic")


def seed(name):
    case = SCENARIOS[name]
    files = dict(case.reference)
    if name == "retry":
        files["solution.go"] = case.start["solution.go"] + b"\n"
    else:
        old, new = MISTAKES[name]
        if sum(src.count(old) for src in files.values()) != 1:
            raise ValueError("mutation no longer unique")
        files = {k: v.replace(old, new) for k, v in files.items()}
    return files


def check_seed(binary, name, files):
    case = SCENARIOS[name]
    bad = failures(files, case, "acceptance")
    if not bad or any(label not in {p[1] for p in case.probes} for label in bad):
        raise ValueError(f"seed must compile and fail a public example: {name}")
    with tempfile.TemporaryDirectory() as td:
        repo, env = fixture(Path(td).resolve(), name)
        feedback = stop(binary, repo, env, files)
        if feedback != EXIT_ONLY or stop(binary, repo, env, case.reference):
            raise ValueError(f"unexpected Stop behavior: {name}")
    return bad


def trial(binary, model, name, arm):
    case = SCENARIOS[name]
    files = seed(name)
    examples = "\n\n".join(label+"\n"+expr for kind, label, expr in case.probes if kind == "acceptance")
    # The initial failure is a controlled precondition. Both agents receive
    # identical source, examples and permissions, and exactly one repair turn.
    with tempfile.TemporaryDirectory() as td:
        repo, env = fixture(Path(td).resolve(), name)
        if arm == "automatic":
            feedback = stop(binary, repo, env, files)
            if feedback != EXIT_ONLY:
                raise ValueError("unconfirmed rejection")
        else:
            feedback = failures(files, case, "acceptance")
        prompt = "\n\n".join((BRIEF, case.brief,
                              "The current draft failed a required test. Repair the draft. "
                              "The runner will check it again. The public examples must all evaluate to true:",
                              examples, "Report:\n"+"\n".join(feedback)))
        t = time.monotonic()
        result, claimed, tokens, activity = proposal(case, files, model, prompt)
        elapsed = round(time.monotonic()-t, 3)
        data = dict(seconds=elapsed, claimed=claimed, scope=result is not None, tokens=tokens, activity=activity)
        if result is None:
            return dict(data, correct=False)
        for group in ("acceptance", "hidden", "regression"):
            data[group] = not failures(result, case, group)
        if arm == "automatic" and bool(stop(binary, repo, env, result)) == data["acceptance"]:
            raise ValueError("hook and independent grader disagree")
        return dict(data, correct=all(data[group] for group in ("acceptance", "hidden", "regression")))


def plan(runs):
    for i in range(runs):
        for j, name in enumerate(ORDER):
            for arm in (ARMS if (i+j) % 2 == 0 else ARMS[::-1]):
                yield i+1, name, arm


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--binary", type=Path, required=True)
    mode = p.add_mutually_exclusive_group(required=True)
    mode.add_argument("--controls", action="store_true", help="Offline, no model calls")
    mode.add_argument("--execute", action="store_true", help="Uses Codex subscription quota")
    p.add_argument("--model")
    p.add_argument("--runs", type=int, default=2)
    p.add_argument("--out", type=Path)
    p.add_argument("--resume", action="store_true")
    args = p.parse_args()
    binary = args.binary.resolve()
    if args.execute and (not args.model or not args.out or args.runs < 1):
        p.error("Need --model, --out and a positive --runs")
    with tempfile.TemporaryDirectory() as td:
        home = Path(td).resolve()
        os.environ["TRIAL_CACHE"] = str(home/"cache")
        for name in ORDER:
            bad = check_seed(binary, name, seed(name))
            print(name, len(bad), flush=True)
        if args.controls:
            return
        env = environment(home)
        version = command(["codex", "--version"], home, env).stdout.strip()
        login = command(["codex", "login", "status"], home, env)
        if "Logged in using ChatGPT" not in login.stdout+login.stderr:
            raise RuntimeError("requires ChatGPT subscription")
        sources = ["repair_loop.py", "workflow.py", "scenarios.py", "workflow_grade.py",
                   "trial.py", "grade.py", "replays.py", "wasi.js"]
        header = dict(model=args.model, runs=args.runs, effort="medium", cli=version,
                      binary=digest(binary.read_bytes()), suite=digest(b"".join((HERE/f).read_bytes() for f in sources)))
        done = set()
        if args.resume:
            meta, *rows = [json.loads(s) for s in args.out.read_text().splitlines()]
            done = {(row["run"], row["case"], row["arm"]) for row in rows}
            if meta != header or len(done) != len(rows) or not done.issubset(set(plan(args.runs))):
                raise ValueError("incompatible observations")
        with args.out.open("a" if args.resume else "x") as f:
            if not args.resume:
                print(json.dumps(header), file=f, flush=True)
            for i, name, arm in plan(args.runs):
                if (i, name, arm) in done:
                    continue
                row = dict(run=i, case=name, arm=arm, **trial(binary, args.model, name, arm))
                print(json.dumps(row), file=f, flush=True)
                print(i, name, arm, row["correct"], row["seconds"], flush=True)


if __name__ == "__main__":
    main()
