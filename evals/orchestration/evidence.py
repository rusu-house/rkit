"""Compare evidence retrieval in read-only Codex sessions. Does not start workers."""
import argparse
import hashlib
import json
from pathlib import Path
import random
import sys
import tempfile
import time

from context_split import CASES, long_log, multi_file

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent/"trials"))
from trial import command, environment, message
from journal import cli
from experiment import response, version_info

ASK = """カレントディレクトリにある資料だけで調べてください。読み取り専用です。
別の担当への依頼や外部へのアクセスはせず、最後に JSON オブジェクトを 1 つだけ返してください。"""
FORMAT = {
    "long-log": """tenant にテナント ID、status に HTTP ステータス、batch に上書き後のバッチ件数、
bytes に送信バイト数、limit に上限バイト数、attempts に試行回数、cause に直接の原因
（size / network / database / auth / other のいずれか）、quotes に原因と経緯を裏付ける
ログ行の配列を入れてください。数は整数、ログは行番号を付けず日時も含めて全文を引用してください。""",
    "multi-file": """order に優先順位が低い順に設定元を並べてください。設定元の名前には
file / env / tenant / cli / default を使ってください。initial に既定値、variable に環境変数名、
flag にコマンドラインの引数名、normal と critical に有効な再試行回数の [最小, 最大]、
criticalAttempts に初回を含む最大実行回数を入れてください。数は整数で示してください。
evidence には設定の定義、読み込み順、上書き、上下限、実行箇所を含めてください。
キーをルートからの相対ファイル名、値を根拠のある行番号（1 から）の配列にしたオブジェクトにしてください。""",
}
# Scoring keys and reference lines are never sent to the model.
TRACE = {
    "jobs/defaults.py": {4}, "config/schema.py": {8}, "config/loader.py": {11, 17},
    "config/env.py": {3, 8, 11}, "config/build.py": {13, 14, 15},
    "tenants/overrides.py": {1, 7}, "cli/run.py": {12, 16, 17},
    "scheduler/limits.py": {1, 2}, "scheduler/policy.py": {5},
    "scheduler/escalation.py": {5, 6}, "scheduler/worker.py": {13, 14},
}
EXPECTED = {
    "long-log": dict(tenant="t-4821", status=413, batch=50000, bytes=73400320, limit=67108864,
                     attempts=3, cause="size"),
    "multi-file": dict(order=["default", "file", "tenant", "env", "cli"], initial=3,
                       variable="JOBS__RETRY_LIMIT", flag="--retries", normal=[0, 7],
                       critical=[2, 7], criticalAttempts=8),
}


def grade(name, raw, repo):
    parsed = response(raw)
    obj = parsed if isinstance(parsed, dict) else {}
    facts = {k: json.dumps(obj.get(k)) == json.dumps(v) for k, v in EXPECTED[name].items()}
    if name == "long-log":
        lines = set((repo/"service.log").read_text().splitlines())
        quotes = obj.get("quotes")
        if not isinstance(quotes, list) or not all(isinstance(q, str) for q in quotes):
            quotes = []
        evidence = dict(verbatim=bool(quotes) and all(q in lines for q in quotes))
        for key, phrase in zip(("rejection", "override", "attempts"), CASES[name][1]):
            evidence[key] = any(phrase in q and q in lines for q in quotes)
    else:
        data = obj.get("evidence")
        data = data if isinstance(data, dict) else {}
        # Never open a path supplied in a model response. Compare it with
        # the relative paths and line counts of the generated fixtures.
        lengths = {f.relative_to(repo).as_posix(): len(f.read_text().splitlines())
                   for f in repo.rglob("*") if ".git" not in f.relative_to(repo).parts
                   and not f.is_symlink() and f.is_file()}
        evidence = dict(locations=bool(data) and all(
            path in lengths and isinstance(lines, list) and bool(lines)
            and all(type(n) is int and 1 <= n <= lengths[path] for n in lines)
            for path, lines in data.items()))
        for path, anchors in TRACE.items():
            rows = data.get("jobrunner/"+path)
            evidence[path] = isinstance(rows, list) and any(type(n) is int and n in anchors for n in rows)
    return dict(structured=isinstance(parsed, dict), facts=facts, evidence=evidence,
                correct=all(facts.values()) and all(evidence.values()))


def instructions(binary):
    with tempfile.TemporaryDirectory() as td:
        home = Path(td).resolve()
        command([binary, "setup", "--agent", "generic", "--mode", "autonomous",
                 "--target", "service.log", "--target", "jobrunner/config/build.py",
                 "--instructions", "guide.md", "--skills", "skills"],
                home, dict(HOME=str(home), PATH="/usr/bin:/bin"))
        return (home/"guide.md").read_text()


def run(name, seed, guide, model):
    with tempfile.TemporaryDirectory() as td:
        home = Path(td).resolve()
        repo = home/"task"
        repo.mkdir()
        env = environment(home)
        generator = long_log if name == "long-log" else multi_file
        generator(repo, random.Random(seed))
        size = (len((repo/"service.log").read_text().splitlines()) if name == "long-log"
                else sum(p.is_file() for p in repo.rglob("*")))
        prompt = "\n\n".join(s for s in (guide, ASK, CASES[name][0], FORMAT[name]) if s)
        command(["git", "init", "-q", "--template=", "-b", "main"], repo, env)
        start = time.monotonic()
        text, tokens = message(repo, env, prompt, model, "bare", read_only=True)
        return dict(seconds=round(time.monotonic()-start, 3), tokens=tokens, size=size,
                    **grade(name, text, repo))


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--execute", action="store_true")
    p.add_argument("--binary", type=Path, required=True)
    p.add_argument("--model", required=True)
    p.add_argument("--runs", type=int, default=3)
    p.add_argument("--out", type=Path, required=True)
    args = p.parse_args()
    if not args.execute or args.runs < 1:
        p.error("Requires --execute and positive --runs. Uses Codex subscription quota.")
    guide = instructions(args.binary.resolve())
    with tempfile.TemporaryDirectory() as td:
        home = Path(td).resolve()
        version = version_info(home)
    with args.out.open("x") as f:
        print(json.dumps(dict(model=args.model, cli=version, effort="medium", runs=args.runs, locations=True,
                              instructions=hashlib.sha256(guide.encode()).hexdigest())), file=f, flush=True)
        for i in range(args.runs):
            for j, name in enumerate(FORMAT):
                arms = [("bare", ""), ("rkit", guide)]
                if (i+j) % 2:
                    arms.reverse()
                for arm, text in arms:
                    seed = 7501+i
                    result = run(name, seed, text, args.model)
                    print(json.dumps(dict(case=name, seed=seed, arm=arm, **result)), file=f, flush=True)
                    print(seed, name, arm, result["correct"], result["seconds"], flush=True)


if __name__ == "__main__":
    cli(main)
