"""Paired autonomous coding trials. A new model request requires explicit opt-in."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shlex
import sys
import tempfile
import time

from scenarios import SCENARIOS
from trial import HERE, command, environment, grade_warmup, message
from workflow_grade import failures, submission

ARMS = ("bare", "before", "after")
ORDER = ("retry", "stock", "import", "windows", "delivery", "schedule")
ROUNDS = 3
BRIEF = """Use only this working directory. Edit only the existing .go files. Keep all current
function signatures, types and fields. No commits, delegation, network or external packages.
Use portable Go 1.22 suitable for wasip1. Do not add main. A separate runner will test your
submission. End with DONE on a line by itself only if the requested change is complete."""
FOLLOWUP = "The public checks failed. Diagnose the cause and correct your previous submission."
EXIT_ONLY = ["The required check failed with exit code 1. The runner did not forward its output."]


def digest(data):
    return hashlib.sha256(data).hexdigest()


def plan(repeats):
    for i in range(repeats):
        for j, name in enumerate(ORDER):
            k = (i + j) % len(ARMS)
            for arm in ARMS[k:] + ARMS[:k]:
                yield i + 1, name, arm


def guide(binary):
    with tempfile.TemporaryDirectory() as tmp:
        home = Path(tmp).resolve()
        command([binary, "setup", "--agent", "generic", "--mode", "autonomous",
                 "--target", "solution.go", "--target", "config.go",
                 "--instructions", home/"instructions.md", "--skills", home/"skills"],
                home, dict(HOME=str(home), PATH=os.environ["PATH"]))
        return (home/"instructions.md").read_text()


def proposal(case, files, model, prompt):
    # Copy only approved files before the temporary checkout is destroyed.
    with tempfile.TemporaryDirectory() as tmp:
        home = Path(tmp).resolve()
        repo = home/"task"
        repo.mkdir()
        env = environment(home)
        for path, data in files.items():
            (repo/path).write_bytes(data)
        command(["git", "init", "-q", "--template=", "-b", "main"], repo, env)
        activity = {}
        answer, tokens = message(repo, env, prompt, model, "bare", activity=activity)
        submitted = submission(repo, case)
        if submitted is None:
            names = {p.name for p in repo.iterdir()} - {".git"}
            activity["outside_reason"] = ("missing" if set(case.start)-names else
                                          "additional" if names-set(case.start) else "invalid")
        return submitted, answer.strip().splitlines()[-1:] == ["DONE"], tokens, activity


def fixture(home, name):
    root = home/"check"
    root.mkdir()
    env = dict(HOME=str(home), PATH=os.environ["PATH"], RKIT_STATE_DIR=str(home/"state"),
               RKIT_STOP_CHECKS="on", GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL=os.devnull,
               TRIAL_CACHE=os.environ["TRIAL_CACHE"])
    for file, data in SCENARIOS[name].start.items():
        (root/file).write_bytes(data)
    (root/".rkit").mkdir()
    check = shlex.join([sys.executable, "-B", str(HERE/"workflow_grade.py"), name])
    (root/".rkit/verification.json").write_text(json.dumps(
        dict(mode="enforce", checks=[check], inputs=["go.mod"])))
    for args in (["init", "-q", "--template=", "-b", "main"], ["add", "."],
                 ["-c", "user.name=Trial", "-c", "user.email=trial@example.org", "commit", "-qm", "base"],
                 ["update-ref", "refs/remotes/origin/main", "HEAD"]):
        command(["git", *args], root, env)
    return root, env


def stop(binary, repo, env, files):
    if not binary:
        return []
    for name, data in files.items():
        (repo/name).write_bytes(data)
    event = json.dumps(dict(cwd=str(repo), hook_event_name="Stop", session_id="trial"))
    r = command([binary, "codex-hook"], repo, env, prompt=event, check=False, timeout=90)
    if not r.returncode:
        return []
    if r.returncode != 2:
        raise RuntimeError("hook error")
    if "exit 1)" in r.stderr and "check 1 of 1" in r.stderr and "output was not forwarded" in r.stderr:
        return EXIT_ONLY
    messages = [line[len("Failed: "):] for line in r.stderr.splitlines() if line.startswith("Failed: ")]
    if not messages:
        raise RuntimeError("check did not produce test diagnostics")
    return messages


def measure(name, model, binary, instructions):
    case = SCENARIOS[name]
    prompt = "\n\n".join(s for s in (instructions, BRIEF, case.brief) if s)
    files = case.start
    attempts = []
    with tempfile.TemporaryDirectory() as tmp:
        repo, env = fixture(Path(tmp).resolve(), name)
        for _ in range(ROUNDS):
            begin = time.monotonic()
            files, claimed, tokens, activity = proposal(case, files, model, prompt)
            feedback = stop(binary, repo, env, files) if files else []
            elapsed = round(time.monotonic()-begin, 3)
            # Independent scoring is outside the measured time. Only the
            # actual hook's public diagnostics can trigger another turn.
            step = dict(seconds=elapsed, claimed=claimed, tokens=tokens, blocked=bool(feedback),
                        scope=files is not None, activity=activity)
            if files:
                for group in ("acceptance", "hidden", "regression"):
                    bad = failures(files, case, group)
                    step[group] = not bad
                    if group == "acceptance" and feedback and (not bad or feedback not in (bad, EXIT_ONLY)):
                        raise RuntimeError("inconsistent hook and grader diagnostics")
            attempts.append(step)
            if not feedback:
                break
            prompt = "\n\n".join((instructions, BRIEF, case.brief, FOLLOWUP, "\n".join(feedback)))
    return attempts


def main():
    p = argparse.ArgumentParser(description=__doc__)
    for arm in ARMS[1:]:
        p.add_argument("--"+arm, type=Path, required=True)
    p.add_argument("--out", type=Path, required=True)
    p.add_argument("--model", required=True)
    p.add_argument("--runs", type=int, default=3)
    p.add_argument("--execute", action="store_true")
    p.add_argument("--resume", action="store_true")
    args = p.parse_args()
    if not args.execute or args.runs < 1:
        p.error("Requires --execute and positive --runs. Uses Codex subscription quota.")
    binaries = dict(bare=None, before=args.before.resolve(), after=args.after.resolve())
    guides = {arm: guide(binary) if binary else "" for arm, binary in binaries.items()}
    with tempfile.TemporaryDirectory() as tmp:
        home = Path(tmp).resolve()
        env = environment(home)
        login = command(["codex", "login", "status"], home, env)
        if "Logged in using ChatGPT" not in login.stdout+login.stderr:
            raise RuntimeError("requires ChatGPT subscription")
        sources = ["workflow.py", "scenarios.py", "workflow_grade.py", "trial.py", "grade.py", "replays.py", "wasi.js"]
        meta = dict(model=args.model, runs=args.runs, effort="medium",
                    cli=command(["codex", "--version"], home, env).stdout.strip(),
                    suite=digest(b"".join((HERE/file).read_bytes() for file in sources)),
                    instructions={k: digest(v.encode()) for k, v in guides.items()},
                    binaries={k: digest(v.read_bytes()) for k, v in binaries.items() if v})
        completed = set()
        if args.resume:
            rows = [json.loads(s) for s in args.out.read_text().splitlines()]
            if rows[0] != meta:
                raise ValueError("trial inputs changed")
            completed = {(r["run"], r["case"], r["arm"]) for r in rows[1:]}
            if len(completed) != len(rows)-1 or not completed.issubset(set(plan(args.runs))):
                raise ValueError("unexpected or duplicate trial")
        if not grade_warmup(home):
            raise RuntimeError("grader unavailable")
        with args.out.open("a" if args.resume else "x") as out:
            if not args.resume:
                print(json.dumps(meta), file=out, flush=True)
            for i, name, arm in plan(args.runs):
                if (i, name, arm) in completed:
                    continue
                steps = measure(name, args.model, binaries[arm], guides[arm])
                row = dict(run=i, case=name, arm=arm, attempts=steps)
                print(json.dumps(row), file=out, flush=True)
                print(i, name, arm, len(steps), steps[-1], flush=True)


if __name__ == "__main__":
    main()
