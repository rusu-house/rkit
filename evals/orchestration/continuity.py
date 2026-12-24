"""Measure what can be recovered from session show after a routine update."""
import argparse
import hashlib
import json
from pathlib import Path
import sys
import tempfile
import time

from handoff import checkpoint

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent/"trials"))
from trial import command, environment, message
from journal import cli
from experiment import response, version_info

TASKS = {
    "invoice": (
        "請求書に合わせて法人の端数処理を修正する", "経理と仕様を確認した",
        "注文B7の旧版は100円。法人は割引後に四捨五入、個人は切り捨てる。", "old-b7.csv",
        "ロジックを実装中", "変更前後の金額を比較する",
        "法人と個人の割引後の金額はともに100.5円。修正後の金額を法人、個人の順で配列にしてください。",
        [101, 100]),
    "limit": (
        "取り込み件数の上限を変更する", "検証環境で境界を確認した",
        "無料枠は20件まで。有料枠は80件まで。どちらも上限と同数なら受け付ける。", "batch-28.tsv",
        "入力処理を修正中", "両方のプランで結合テストを行う",
        "無料20件、無料21件、有料80件の順に、受け付けるかを真偽値の配列にしてください。",
        [True, False, True]),
    "window": (
        "予約の重複判定を修正する", "境界条件を確認した",
        "会議室Aは10時から11時まで予約済み。終了時刻ちょうどに次の予約を開始できる。", "slots-A.log",
        "予約画面に反映中", "空き状況を確認する",
        "同じ日に会議室Aを10時半、11時からそれぞれ10分予約できるか、真偽値の配列にしてください。",
        [False, True]),
}
ARMS = ("manual", "before", "after")
REVISIONS = {
    "invoice": ("会計側で再確認した。改訂版 invoice-b8.csv に合わせて、法人も個人も割引後に切り捨てる。",
                "invoice-b8.csv", [100, 100]),
    "limit": ("本日確定した batch-29.tsv の仕様では、無料枠は25件まで、有料枠は70件まで。上限と同数も可。",
              "batch-29.tsv", [True, True, False]),
    "window": ("会議室Aの予約が10時から11時半に延びた。room-7.log で確認済み。終了時刻ちょうどに次の予約を開始できる。",
               "room-7.log", [False, False]),
}
PROMPT = """前の担当から作業を引き継ぎます。下記の記録だけを使い、ツールを呼び出さずに、
result（設問の答え）、evidence（前の担当が使った根拠のファイル名）、next（最新の次の作業を原文どおり）
の3項目を含むJSONオブジェクトを1つだけ返してください。記録だけでは判断できない項目は推測せずnullにしてください。"""
SCHEMA = "判明した値は result に配列、evidence にファイル名1件を文字列、next に文字列で入れてください。"


def brief(case, binary, revised=False):
    objective, summary, done, evidence, latest, next_action = TASKS[case][:6]
    if revised:
        latest = REVISIONS[case][0]
    if binary is None:
        return dict(objective=objective, done=done, evidence=evidence, summary=latest, next_action=next_action)
    with tempfile.TemporaryDirectory() as td:
        status, _ = checkpoint(binary, Path(td).resolve(), objective, summary, done, evidence, latest, next_action)
    view = {k: status[k] for k in ("summary", "next_action", "last_checkpoint") if k in status}
    return dict(objective=objective, **view)


def grade(case, raw, revised=False):
    obj = response(raw)
    valid = isinstance(obj, dict) and set(obj) == {"result", "evidence", "next"}
    if not valid:
        obj = {}
    expected = TASKS[case]
    source, answer = REVISIONS[case][1:] if revised else (expected[3], expected[-1])
    result = json.dumps(obj.get("result")) == json.dumps(answer)
    evidence = obj.get("evidence") == source
    as_list = obj.get("evidence") == [source]
    next_step = obj.get("next") == expected[5]
    return dict(correct=result and evidence and next_step, result=result, evidence=evidence,
                next_step=next_step, unknown=valid and obj.get("result") is None and obj.get("evidence") is None,
                structured=valid, evidence_in_list=as_list, equivalent=result and (evidence or as_list) and next_step)


def measure(case, binary, model, explicit, revised):
    note = brief(case, binary, revised)
    correction = "最新の仕様で答え、その仕様の根拠を示してください。" if revised else ""
    prompt = "\n".join((PROMPT + (SCHEMA if explicit else "") + correction,
                       TASKS[case][-2], json.dumps(note, ensure_ascii=False)))
    with tempfile.TemporaryDirectory() as td:
        home = Path(td).resolve()
        root = home/"task"
        root.mkdir()
        env = environment(home)
        command(["git", "init", "-q", "--template=", "-b", "main"], root, env)
        start = time.monotonic()
        answer, tokens = message(root, env, prompt, model, "bare", read_only=True)
        return dict(seconds=round(time.monotonic()-start, 3), tokens=tokens, **grade(case, answer, revised))


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--execute", action="store_true")
    for name in ("before", "after"):
        p.add_argument("--"+name, type=Path, required=True)
    p.add_argument("--model", required=True)
    p.add_argument("--runs", type=int, default=3)
    p.add_argument("--explicit-schema", action="store_true")
    p.add_argument("--revised", action="store_true", help="Replace the old rule in the latest summary")
    p.add_argument("--out", type=Path, required=True)
    args = p.parse_args()
    if not args.execute or args.runs < 1:
        p.error("Requires --execute and positive --runs. Uses the Codex subscription.")
    bins = dict(manual=None, before=args.before.resolve(), after=args.after.resolve())
    with tempfile.TemporaryDirectory() as td:
        home = Path(td).resolve()
        version = version_info(home)
    with args.out.open("x") as f:
        print(json.dumps(dict(model=args.model, cli=version, effort="medium", runs=args.runs,
                              explicit_schema=args.explicit_schema, revised=args.revised,
                              binaries={k: hashlib.sha256(v.read_bytes()).hexdigest()
                                        for k, v in bins.items() if v})), file=f, flush=True)
        for i in range(args.runs):
            for j, case in enumerate(TASKS):
                k = (i+j) % len(ARMS)
                for arm in ARMS[k:]+ARMS[:k]:
                    result = measure(case, bins[arm], args.model, args.explicit_schema, args.revised)
                    print(json.dumps(dict(run=i+1, case=case, arm=arm, **result)), file=f, flush=True)
                    print(i+1, case, arm, result["correct"], result["unknown"], flush=True)


if __name__ == "__main__":
    cli(main)
