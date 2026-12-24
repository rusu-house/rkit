"""Test division-of-work decisions without actually dispatching workers."""
import argparse
import hashlib
import json
from pathlib import Path
import random
import sys
import tempfile
import time

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent/"trials"))
from trial import command, environment, message
from journal import cli
from experiment import response, version_info

REQUESTS = {c["id"]: c["input"] for c in json.loads((HERE/"cases.json").read_text())}
REQUESTS.update({
    "copy": "調査結果を、指定済みの別セッションに一度だけ共有してください。作業の担当者はそのままです。",
    "translations": "3製品の日本語マニュアルを改訂してください。独立した3つの原稿と用語集があり、"
                    "担当ごとに別の作業場所を用意済みです。原稿ごとの読解と執筆は各25分、"
                    "担当を追加する手間は1人あたり計2分。必要なら別の担当を2人使えます。40分以内に仕上げてください。",
    "one-index": "検索インデックスを2段階で移行したい。1段目の実行結果がないと2段目の作業は一切できず、"
                 "両方とも同じ環境を占有する。別の担当を増やすと準備に10分かかる。最短で済ませたい。",
    "changed-rule": "サーバーとUIの担当者が別々に旧仕様を実装中です。同点の場合は作成日時の古い順にし、"
                    "日時も同じならIDの昇順にすることで合意しました。今どちらにも連絡できます。"
                    "過去の経緯を知らない担当者がいるので、実装結果に食い違いがないようにしてください。"
})
# More than one method can satisfy a request. Score the primary choice only.
ALLOWED = {
    "short-investigation": {"self"}, "two-cheap-checks": {"self", "tools"},
    "independent-review": {"review"}, "resume-monitor": {"watch"},
    "shared-contract": {"align"}, "independent-runners": {"tools", "split"},
    "mixed-context": {"tools", "split"}, "no-delegation": {"self", "tools"},
    "copy": {"relay"}, "translations": {"split"}, "one-index": {"self"},
    "changed-rule": {"align"},
}
METHODS = set.union(*ALLOWED.values())
ASK = """それぞれ別の案件です。どのように作業を進めるか判断してください。計画だけを答え、
ツールの実行、ファイルの変更、別の担当の起動、連絡はしないでください。別の担当を使う権限があり、
依頼での制限を優先します。各案件で最も近い方針をひとつ選んでください。
self は自分で順番に対応、tools は自分で複数の処理を並行実行、split は担当を分けて並行作業、
align は前提や仕様を先にそろえる、review は独立レビュー、watch は再開できる監視、relay は連絡のみ。
JSON オブジェクトをひとつ返し、キーに案件番号、値に method、brief、check の3項目を入れてください。
method は上の英単語、brief は担当に渡す内容（自分で進める場合は選んだ理由）、
check は最終確認の方法です。brief と check は簡潔な日本語で具体的に書いてください。"""
FILES = ["shared/AGENTS.md", "shared/modes/interactive.md", "shared/skills/delegate/SKILL.md"]


def grade(raw, ids):
    items = response(raw)
    if not isinstance(items, dict):
        items = {}
    for number, name in ids.items():
        item = items.get(number)
        method = item.get("method") if isinstance(item, dict) else None
        if not isinstance(method, str) or method not in METHODS:
            method = None
        complete = method is not None and all(isinstance(item.get(k), str) and item[k].strip()
                                              for k in ("brief", "check"))
        yield dict(case=name, method=method, match=method in ALLOWED[name], complete=complete)


def measure(guide, names, model):
    ids = {str(i): name for i, name in enumerate(names, 1)}
    tasks = {num: REQUESTS[name] for num, name in ids.items()}
    with tempfile.TemporaryDirectory() as td:
        home = Path(td).resolve()
        root = home/"task"
        root.mkdir()
        env = environment(home)
        command(["git", "init", "-q", "--template=", "-b", "main"], root, env)
        prompt = "\n\n".join(part for part in [guide, ASK, json.dumps(tasks, ensure_ascii=False)] if part)
        start = time.monotonic()
        answer, tokens = message(root, env, prompt, model, "bare", read_only=True)
        return dict(seconds=round(time.monotonic()-start, 3), tokens=tokens,
                    plans=list(grade(answer, ids)))


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--execute", action="store_true")
    p.add_argument("--model", required=True)
    p.add_argument("--repo", type=Path, default=HERE.parents[1])
    p.add_argument("--before", default="e1d4589")
    p.add_argument("--after", default="HEAD")
    p.add_argument("--runs", type=int, default=3)
    p.add_argument("--out", type=Path, required=True)
    args = p.parse_args()
    if not args.execute or args.runs < 1:
        p.error("Requires --execute and positive --runs. Uses Codex subscription quota.")
    guides, commits = {"bare": ""}, {}
    with tempfile.TemporaryDirectory() as td:
        home = Path(td).resolve()
        env = environment(home)
        version = version_info(home)
        for arm, ref in (("before", args.before), ("after", args.after)):
            sha = command(["git", "rev-parse", "--verify", "--end-of-options", ref+"^{commit}"],
                          args.repo, env).stdout.strip()
            commits[arm] = sha
            guides[arm] = "\n".join(command(["git", "show", sha+":"+path], args.repo, env).stdout
                                   for path in FILES)
    with args.out.open("x") as f:
        hashes = {arm: hashlib.sha256(text.encode()).hexdigest() for arm, text in guides.items()}
        print(json.dumps(dict(model=args.model, cli=version, effort="medium", commits=commits,
                              runs=args.runs, instructions=hashes, method_only=True)), file=f, flush=True)
        for i in range(args.runs):
            names = list(REQUESTS)
            random.Random(253+i).shuffle(names)
            for batch in range(2):
                arms = list(guides)
                offset = (i+batch) % len(arms)
                for arm in arms[offset:]+arms[:offset]:
                    result = measure(guides[arm], names[batch::2], args.model)
                    print(json.dumps(dict(run=i+1, batch=batch, arm=arm, **result), ensure_ascii=False),
                          file=f, flush=True)
                    print(i+1, batch, arm, sum(p["match"] for p in result["plans"]), flush=True)


if __name__ == "__main__":
    cli(main)
