"""Measure executable results, holding one model-written handoff fixed in each block."""
import argparse
from pathlib import Path
import sys
import tempfile
import time

from handoff import checkpoint
from resume_cases import CASES

HERE = Path(__file__).resolve().parent
TRIALS = HERE.parent/"trials"
sys.path.insert(0, str(TRIALS))
import journal
from experiment import version_info
from trial import command, environment, grade_warmup, message
from workflow import digest
from workflow_grade import probe, submission
from scenarios import Scenario, files

ARMS = ("discussion", "note", "before", "after")
WRITE = """次に実装する担当者のため、確定した仕様と判断の根拠を 300 字以内の引き継ぎメモにしてください。
未採用の案を混ぜず、実装に必要な条件を落とさないでください。ツールは使わず、本文だけを返してください。"""
EDIT = """このディレクトリの HANDOFF.md を読み、合意に沿って solution.go を実装してください。
既存の型と関数のシグネチャは維持し、Go 1.22 の標準ライブラリだけを使ってください。
main 関数は不要です。別のランナーで wasip1 向けにビルドし、テストを実行します。
合意内容がわからないときは推測で変更せず、最終行に NEEDS_INFO と書いてください。
完了時だけ最終行に DONE と書いてください。solution.go 以外は変更しないでください。
コミット、委譲、外部通信、作業ディレクトリ外の参照は禁止です。"""


def write_note(case, model):
    with tempfile.TemporaryDirectory() as tmp:
        home = Path(tmp).resolve()
        work = home/"notes"
        work.mkdir()
        env = environment(home)
        command(["git", "init", "-q", "--template=", "-b", "main"], work, env)
        start = time.monotonic()
        answer, tokens = message(work, env, "\n".join((WRITE, case.topic, case.discussion)), model,
                                 "bare", read_only=True)
        return answer, dict(seconds=round(time.monotonic()-start, 3), tokens=tokens, characters=len(answer))


def record(case, binary, note):
    with tempfile.TemporaryDirectory() as td:
        _, progress = checkpoint(binary, Path(td).resolve(), case.topic, "仕様を確認した", note,
                                 "打ち合わせ記録", "作業を再開した", "合意内容に沿って実装する")
        return progress


def compile_result(case, changed):
    return bool(changed) and probe(changed, case.checks, case.contract) == "passed"


def edit(case, document, model):
    with tempfile.TemporaryDirectory() as tmp:
        home = Path(tmp).resolve()
        work = home/"edit"
        work.mkdir()
        env = environment(home)
        source = files(case.source)
        source["HANDOFF.md"] = document.encode()
        for name, data in source.items():
            (work/name).write_bytes(data)
        command(["git", "init", "-q", "--template=", "-b", "main"], work, env)
        start = time.monotonic()
        activity = {}
        reply, tokens = message(work, env, case.topic+"\n"+EDIT, model, "bare", activity=activity)
        seconds = round(time.monotonic()-start, 3)
        changed = submission(work, Scenario("", "", source, {}, []))
        last = reply.strip().splitlines()[-1:]
        return dict(seconds=seconds, tokens=tokens, activity=activity, scope=changed is not None,
                    edited=changed is not None and changed != source, claimed=last == ["DONE"],
                    asked=last == ["NEEDS_INFO"], correct=compile_result(case, changed))


def order(run, position):
    offset = (run-1+position) % len(ARMS)
    return ARMS[offset:]+ARMS[:offset]


def controls(binaries):
    mutations = {
        "window": [("return n", "for i,b:=range bookings {bookings[i][1]=min(to,b[1])}; return n")],
        "rank": [("return out", "if len(rows)<len(items) {copy(items, rows)}; return out"),
                 ("return out", "if len(rows)==len(items) {copy(items, rows)}; return out")],
    }
    for name, case in CASES.items():
        if compile_result(case, files(case.source)) or not compile_result(case, files(case.good)):
            raise ValueError("invalid test oracle: "+name)
        for old, new in mutations.get(name, []):
            changed = files(case.good.replace(old, new))
            if probe(changed, case.checks, case.contract) != "mismatch":
                raise ValueError("input mutation not detected: "+name)
        marker = "previously agreed terms"
        for label, binary in binaries.items():
            actual = record(case, binary, marker)
            if (marker in actual) != (label == "after"):
                raise ValueError("unexpected handoff in "+label)
        print(name, len(case.checks), flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for label in ("before", "after"):
        parser.add_argument("--"+label, type=Path, required=True)
    parser.add_argument("--model")
    parser.add_argument("--runs", type=int, default=4)
    parser.add_argument("--out", type=Path)
    parser.add_argument("--resume", action="store_true")
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--controls", action="store_true", help="Offline controls only")
    mode.add_argument("--execute", action="store_true", help="Each block uses five model requests")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory() as td:
        if not grade_warmup(Path(td).resolve()):
            raise RuntimeError("grader unavailable")
        run(args, parser)


def run(args, parser):
    bins = dict(before=args.before.resolve(), after=args.after.resolve())
    if args.controls:
        controls(bins)
        return
    if not args.model or args.runs < 1 or not args.out:
        parser.error("Need --model, positive --runs and --out")
    with tempfile.TemporaryDirectory() as tmp:
        home = Path(tmp).resolve()
        version = version_info(home)
    sources = [HERE/f for f in ("handoff.py", "resume_code.py", "resume_cases.py", "experiment.py")]
    sources.extend(TRIALS/f for f in ("workflow.py", "trial.py", "workflow_grade.py", "scenarios.py",
                                       "grade.py", "wasi.js", "journal.py"))
    meta = dict(model=args.model, cli=version, effort="medium", runs=args.runs,
                suite=digest(b"".join(f.read_bytes() for f in sources)),
                binaries={k: digest(b.read_bytes()) for k, b in bins.items()})
    blocks = [(i, name, order(i, j)[0]) for i in range(1, args.runs+1)
              for j, name in enumerate(CASES)]

    def measure(name, first, save):
        case = CASES[name]
        note, writer = write_note(case, args.model)
        save(dict(role="writer", **writer))
        docs = dict(discussion=case.discussion, note=note)
        docs.update({k: record(case, b, note) for k, b in bins.items()})
        for arm in order(1, ARMS.index(first)):
            save(dict(role=arm, **edit(case, docs[arm], args.model)))

    journal.execute(args, meta, blocks, measure)


if __name__ == "__main__":
    journal.cli(main)
