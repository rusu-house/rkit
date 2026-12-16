#!/usr/bin/env python3
"""eval を変更前と変更後の rkit で流し、判定のページを出す。

  python3 evals/run.py skill-routing code-review-trigger --before <変更前の rkit> --after <変更後の rkit>
  python3 evals/run.py skill-routing --after . --tag 進行役 --reps 1
  python3 evals/run.py --approve skill-routing        # ランナーとケースの今の内容を承認する
  python3 evals/run.py --resume .claude/hillclimb/<日時>
  python3 evals/run.py --report .claude/hillclimb/<日時>
  python3 evals/run.py --regrade .claude/hillclimb/<日時>
"""
import argparse
import json
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from runner import execute, report  # noqa: E402


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("evals", nargs="*", help=f"流す eval（{', '.join(execute.names())}）")
    ap.add_argument("--before", type=Path, help="変更前の rkit のディレクトリ。比べる基準になる")
    ap.add_argument("--after", type=Path, help="変更後の rkit のディレクトリ")
    ap.add_argument("--model", default="opus")
    ap.add_argument("--reps", type=int, default=3)
    ap.add_argument("--jobs", type=int, default=4)
    ap.add_argument("--split", choices=["train", "heldout", "all"], default="all")
    ap.add_argument("--only", default="", help="流すケースの id（カンマ区切り）")
    ap.add_argument("--tag", default="", help="このタグを持つケースだけを流す")
    ap.add_argument("--approve", action="store_true", help="指定した eval のランナーとケースの今の内容を承認する")
    ap.add_argument("--resume", type=Path, metavar="DIR", help="止まった実行を続ける")
    ap.add_argument("--report", type=Path, metavar="DIR", help="判定のページを作り直す")
    ap.add_argument("--regrade", type=Path, metavar="DIR", help="記録した観測を採点し直し、判定の一致率を出す")
    args = ap.parse_args()
    if args.resume:
        execute.resume(args.resume.resolve(), args.jobs)
    elif args.report or args.regrade:
        out = (args.report or args.regrade).resolve()
        execute.check_approved(list(json.loads((out / "conditions.json").read_text())["evals"]))
        if args.report:
            report.write(out)
        else:
            execute.regrade(out)
    elif not args.evals:
        ap.error("eval を 1 つ以上指定してください")
    elif args.approve:
        execute.approve(args.evals)
    else:
        arms = {arm: path.resolve() for arm, path in (("before", args.before), ("after", args.after)) if path}
        if not arms:
            ap.error("--before か --after に rkit のディレクトリを指定してください")
        splits = ["train", "heldout"] if args.split == "all" else [args.split]
        opts = {"model": args.model, "reps": args.reps, "jobs": args.jobs, "splits": splits,
                "only": {s for s in args.only.split(",") if s}, "tag": args.tag}
        execute.start(args.evals, arms, opts)


if __name__ == "__main__":
    main()
