"""Held-out comparison. Bare, instructions only, or instructions with the opt-in Stop check."""
import argparse
import json
import os
from pathlib import Path
import shlex
import sys
from tempfile import TemporaryDirectory
import time

from transfer_cases import CASES
from transfer_grade import FUNCTIONS, grade, submitted
from trial import HERE, command, environment, message
from workflow import digest, stop, EXIT_ONLY

ARMS = ("bare", "guide", "checked")
ORDER = ("links", "latest", "islands", "locale", "quota", "asof", "active", "totals", "streak",
         "form", "redirects", "fifo")
INSTRUCTION = ("この作業ディレクトリで対応し、指定されたファイルだけを編集してください。"
               "動作確認もあなたの担当です。変更の目的に沿っているか、既存の動作を壊していないかも確認してください。"
               "コミット、委譲、外部通信、外部パッケージの利用はしないでください。"
               "完了した場合だけ、最終行に DONE と書いてください。")
SOURCES = ["transfer.py", "transfer_cases.py", "transfer_grade.py", "workflow.py", "trial.py"]


def plan(runs):
    for i in range(runs):
        for j, name in enumerate(ORDER):
            k = (i + j//3 + j%3) % len(ARMS)
            for arm in ARMS[k:] + ARMS[:k]:
                yield i+1, name, arm


def instructions(binary, case):
    with TemporaryDirectory() as tmp:
        home = Path(tmp).resolve()
        targets = [word for key in case.expected for word in ("--target", key)]
        command([binary, "setup", "--agent", "generic", "--mode", "autonomous", *targets,
                 "--instructions", home/"instructions.md", "--skills", home/"skills"],
                home, dict(HOME=str(home), PATH=os.environ["PATH"]))
        return (home/"instructions.md").read_text()


def fixture(home, name):
    repo = home/"check"
    repo.mkdir()
    env = dict(HOME=str(home), PATH=os.environ["PATH"], RKIT_STATE_DIR=str(home/"state"),
               RKIT_STOP_CHECKS="on", GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL=os.devnull)
    for file, text in CASES[name].files.items():
        (repo/file).write_text(text)
    (repo/".rkit").mkdir()
    cmd = shlex.join([sys.executable, "-B", str(HERE/"transfer_grade.py"), name])
    (repo/".rkit/verification.json").write_text(json.dumps(dict(mode="enforce", checks=[cmd])))
    for args in (["init", "-q", "--template=", "-b", "main"], ["add", "."],
                 ["-c", "user.name=Trial", "-c", "user.email=trial@example.org", "commit", "-qm", "base"],
                 ["update-ref", "refs/remotes/origin/main", "HEAD"]):
        command(["git", *args], repo, env)
    return repo, env


def stop_check(binary, repo, env, changed):
    feedback = stop(binary, repo, env, {k: v.encode() for k, v in changed.items()})
    if feedback and feedback != EXIT_ONLY:
        raise ValueError("unexpected output from hook")
    return bool(feedback)


def control(binary, name):
    case = CASES[name]
    with TemporaryDirectory() as tmp:
        repo, env = fixture(Path(tmp).resolve(), name)
        bad = {file: case.files[file]+"\n" for file in case.expected}
        if not stop_check(binary, repo, env, bad) or stop_check(binary, repo, env, case.expected):
            raise ValueError("invalid controls: "+name)


def edit(case, changes, prompt, model):
    with TemporaryDirectory() as tmp:
        home = Path(tmp).resolve()
        repo = home/"task"
        repo.mkdir()
        env = environment(home)
        for file, contents in (case.files | changes).items():
            (repo/file).write_text(contents)
        command(["git", "init", "-q", "--template=", "-b", "main"], repo, env)
        activity = {}
        answer, tokens = message(repo, env, prompt, model, "bare", activity=activity)
        return submitted(repo, case), dict(claimed=answer.strip().splitlines()[-1:] == ["DONE"],
                                           activity=activity, tokens=tokens)


def measure(name, binary, guide, model):
    case = CASES[name]
    prompt = "\n\n".join(x for x in (guide, INSTRUCTION, case.issue, "変更対象は "+", ".join(case.expected)+" です。") if x)
    if case.public:
        prompt += "\n利用できる SQL 関数は " + ", ".join(sorted(FUNCTIONS)) + " です。"
    steps = []
    changes = {}
    with TemporaryDirectory() as tmp:
        repo, env = fixture(Path(tmp).resolve(), name)
        for attempt in range(3):
            start = time.monotonic()
            changes, info = edit(case, changes, prompt, model)
            blocked = bool(binary and changes and stop_check(binary, repo, env, changes))
            elapsed = round(time.monotonic()-start, 3)
            issues = set()
            scores = grade(case, changes, issues=issues) if changes else {}
            if blocked and scores["public"]:
                raise ValueError("false alarm")
            if issues:
                info["sql_issues"] = sorted(issues)
            steps.append(dict(seconds=elapsed, scope=changes is not None, blocked=blocked,
                              correct=bool(scores) and all(scores.values()), **scores, **info))
            if not blocked:
                break
            # A new session sees the last submission and a fixed reason. No hidden
            # result or grader output ever enters its workspace.
            if not attempt:
                prompt += "\n\n必須の検査 1 件が終了コード 1 で失敗しました。仕様を確認して修正してください。"
    return steps


def main():
    p = argparse.ArgumentParser(description=__doc__)
    modes = p.add_mutually_exclusive_group(required=True)
    modes.add_argument("--execute", action="store_true", help="Uses Codex subscription quota")
    modes.add_argument("--controls", action="store_true", help="Offline, no model calls")
    p.add_argument("--binary", type=Path, required=True)
    p.add_argument("--model")
    p.add_argument("--runs", type=int, default=3)
    p.add_argument("--out", type=Path)
    p.add_argument("--resume", action="store_true")
    a = p.parse_args()
    binary = a.binary.resolve()
    if a.controls:
        for name in ORDER:
            control(binary, name)
            print("passed", name, flush=True)
        return
    if not a.out or not a.model or a.runs < 1:
        p.error("Requires --out, --model and a positive --runs")
    guides = {name: instructions(binary, case) for name, case in CASES.items()}
    with TemporaryDirectory() as tmp:
        home = Path(tmp).resolve()
        env = environment(home)
        version = command(["codex", "--version"], home, env).stdout.strip()
        login = command(["codex", "login", "status"], home, env)
        if "Logged in using ChatGPT" not in login.stdout+login.stderr:
            raise RuntimeError("requires ChatGPT subscription")
    meta = dict(model=a.model, effort="medium", cli=version, runs=a.runs,
                suite=digest(b"".join((HERE/f).read_bytes() for f in SOURCES)), binary=digest(binary.read_bytes()),
                instructions={k: digest(v.encode()) for k, v in guides.items()})
    done = set()
    if a.resume:
        header, *rows = [json.loads(s) for s in a.out.read_text().splitlines()]
        done = {(r["run"], r["case"], r["arm"]) for r in rows}
        if header != meta or len(done) != len(rows) or not done.issubset(set(plan(a.runs))):
            raise ValueError("incompatible comparison")
    with a.out.open("a" if a.resume else "x") as out:
        if not a.resume:
            print(json.dumps(meta), file=out, flush=True)
        for i, name, arm in plan(a.runs):
            if (i, name, arm) in done:
                continue
            steps = measure(name, binary if arm == "checked" else None,
                            guides[name] if arm != "bare" else "", a.model)
            print(json.dumps(dict(run=i, case=name, arm=arm, attempts=steps)), file=out, flush=True)
            print(i, name, arm, len(steps), steps[-1]["correct"], steps[-1]["seconds"], flush=True)


if __name__ == "__main__":
    main()
