#!/usr/bin/env python3
"""docs スキルの評価: ケースごとに文書を生成し、Claude と Codex に独立してレビューさせる。

使い方:
  python3 evals/write-doc/run.py gen <round> [--baseline] [--only 01,02] [--jobs 5]
  python3 evals/write-doc/run.py review <round> [--who codex]

結果は evals/results/write-doc/<round>/ に保存する。Git の追跡対象には含めない。
  round.json          生成のモード（skill あり / baseline）
  skill/              生成に使った docs スキルのコピー（SKILL.md・assets・references）
  outputs/<case>.md   生成された文書
  meta/<case>.json    スキルの読み込みの有無、読み込み元のパス、所要時間、終了コード
  reviews/claude.md, reviews/codex.md
--baseline は Skill ツールを禁止し、依頼文からスキルを読み込む指示だけを除いて実行する（効果の比較用）。
"""
import argparse
import filecmp
import json
import os
import shutil
import subprocess
import sys
import time
from concurrent.futures import ThreadPoolExecutor

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(HERE))
CASES = os.path.join(HERE, "cases")
SKILL_DIR = os.path.join(ROOT, "shared", "skills", "docs")
RESULTS = os.path.join(ROOT, "evals", "results", "write-doc")
REVIEWERS = ("claude", "codex")

# 比較の条件をそろえるため、baseline も同じ依頼文を使い、スキルを読み込む指示だけを外す
SKILL_INSTRUCTION = "Skill ツールで `rkit:docs` を読み込み、その手順に従って、"
# Skill ツールの結果に出る、読み込んだスキルの保存先
BASE_DIR_MARK = "Base directory for this skill:"


def case_files(only):
    names = sorted(f for f in os.listdir(CASES) if f.endswith(".md"))
    if not only:
        return names
    wanted = set(only.split(","))
    unknown = wanted - {n.split("-")[0] for n in names}
    if unknown:
        sys.exit(f"Unknown case IDs: {', '.join(sorted(unknown))} (use two digits, e.g. 01,02)")
    return [n for n in names if n.split("-")[0] in wanted]


def same_tree(a, b):
    """2 つのディレクトリの中身（ファイル名と内容）が同じか。"""
    cmp = filecmp.dircmp(a, b)
    if cmp.left_only or cmp.right_only or cmp.funny_files:
        return False
    _, mismatch, errors = filecmp.cmpfiles(a, b, cmp.common_files, shallow=False)
    return not mismatch and not errors and all(same_tree(os.path.join(a, d), os.path.join(b, d))
                                               for d in cmp.common_dirs)


def loaded_skill_dir(stdout):
    """stream-json から、Skill ツールが読み込んだスキルの保存先を拾う。"""
    for line in stdout.splitlines():
        try:
            event = json.loads(line)
        except json.JSONDecodeError:
            continue
        if event.get("type") != "user":
            continue
        content = event.get("message", {}).get("content", [])
        if isinstance(content, str):
            content = [{"type": "text", "text": content}]
        for block in content:
            if not isinstance(block, dict):
                continue
            # スキルの本文は tool_result の後の text として届く（tool_result 側は "Launching skill" だけ）
            if block.get("type") == "text":
                texts = [block.get("text", "")]
            elif block.get("type") == "tool_result":
                inner = block.get("content")
                texts = [inner] if isinstance(inner, str) else [
                    c.get("text", "") for c in inner or [] if isinstance(c, dict)]
            else:
                continue
            for text in texts:
                for row in text.splitlines():
                    if row.startswith(BASE_DIR_MARK):
                        return row[len(BASE_DIR_MARK):].strip()
    return None


def generate(name, out_dir, baseline):
    case = open(os.path.join(CASES, name), encoding="utf-8").read()
    base = open(os.path.join(HERE, "gen-prompt.md"), encoding="utf-8").read().rstrip("\n") + "\n\n"
    assert SKILL_INSTRUCTION in base, "Missing skill instruction in gen-prompt.md"
    if baseline:
        prompt = base.replace(SKILL_INSTRUCTION, "") + case
        tools = ["--disallowedTools", "Skill"]
    else:
        prompt = base + case
        tools = ["--allowedTools", "Skill Read"]
    work = os.path.join(out_dir, "work", name[:-3])
    os.makedirs(work, exist_ok=True)
    started = time.time()
    result, skill_used, skill_dir, code, stderr = "", False, None, None, ""
    try:
        proc = subprocess.run(
            ["claude", "-p", prompt, "--output-format", "stream-json", "--verbose", *tools],
            cwd=work, capture_output=True, text=True, timeout=1200,
        )
        code, stderr = proc.returncode, proc.stderr[-500:]
        for line in proc.stdout.splitlines():
            try:
                event = json.loads(line)
            except json.JSONDecodeError:
                continue
            if event.get("type") == "assistant":
                for block in event.get("message", {}).get("content", []):
                    if block.get("type") == "tool_use" and block.get("name") == "Skill":
                        skill_used = True
            if event.get("type") == "result":
                result = event.get("result", "")
        skill_dir = loaded_skill_dir(proc.stdout)
    except subprocess.TimeoutExpired:
        code = "timeout"
    # 失敗したときも前回の出力を残さない（作り直したのに古い出力がレビューされるのを防ぐ）
    with open(os.path.join(out_dir, "outputs", name), "w", encoding="utf-8") as f:
        f.write(result)
    # skill ありのときは、作業ツリーの docs を読み込んだことまで確かめる
    # （プラグインの読み込み元が別の版を指していると、保存したコピーと異なるバージョンで生成される）
    right_skill = baseline or (skill_dir is not None and os.path.realpath(skill_dir) == os.path.realpath(SKILL_DIR))
    meta = {"case": name, "skill_used": skill_used, "skill_dir": skill_dir,
            "seconds": round(time.time() - started), "exit": code, "chars": len(result),
            "stderr": stderr, "ok": code == 0 and bool(result.strip()) and right_skill}
    with open(os.path.join(out_dir, "meta", name[:-3] + ".json"), "w", encoding="utf-8") as f:
        json.dump(meta, f, ensure_ascii=False, indent=2)
    return meta


def cmd_gen(args):
    out_dir = os.path.join(RESULTS, args.round)
    names = case_files(args.only)
    mode = "baseline" if args.baseline else "skill"
    round_file = os.path.join(out_dir, "round.json")
    snapshot = os.path.join(out_dir, "skill")
    # 一部だけ作り直すとき、モードやスキルの内容が前回と違えば、新旧の出力が混ざるので止める
    if args.only and os.path.exists(round_file):
        if json.load(open(round_file, encoding="utf-8")).get("mode") != mode:
            sys.exit(f"{args.round} already uses another mode. Choose a new round name.")
        if mode == "skill" and not (os.path.isdir(snapshot) and same_tree(snapshot, SKILL_DIR)):
            sys.exit(f"{args.round} uses another version of the docs skill. Choose a new round name.")
    for sub in ("outputs", "meta", "work"):
        os.makedirs(os.path.join(out_dir, sub), exist_ok=True)
    with open(round_file, "w", encoding="utf-8") as f:
        json.dump({"mode": mode}, f)
    if mode == "skill":
        shutil.rmtree(snapshot, ignore_errors=True)
        shutil.copytree(SKILL_DIR, snapshot)
    failed = []
    with ThreadPoolExecutor(max_workers=args.jobs) as pool:
        for meta in pool.map(lambda n: generate(n, out_dir, args.baseline), names):
            flag = "skill" if meta["skill_used"] else "no-skill"
            print(f"{meta['case']}: exit={meta['exit']} {flag} {meta['chars']}字 {meta['seconds']}s", flush=True)
            if not meta["ok"]:
                failed.append(meta["case"])
    if failed:
        print("Failed (nonzero exit, empty output, or local docs skill not loaded): "
              + ", ".join(failed), flush=True)
        return 1
    return 0


def run_reviewers(jobs, cwd, reviews_dir, timeout, header=""):
    """レビューエージェントを並行して実行し、成功したものだけレポートを差し替える。

    jobs は {エージェント: (コマンド, 結果の受け取り方)}。受け取り方は "stdout" か、
    コマンドが書き出す一時ファイルのパス。空の出力や失敗で、前回のレポートを消さない。
    """
    os.makedirs(reviews_dir, exist_ok=True)

    def run(item):
        who, (cmd, source) = item
        if source != "stdout" and os.path.exists(source):
            os.remove(source)
        try:
            proc = subprocess.run(cmd, cwd=cwd, stdin=subprocess.DEVNULL, capture_output=True,
                                  text=True, timeout=timeout)
        except subprocess.TimeoutExpired:
            return who, "timeout", ""
        if source == "stdout":
            body = proc.stdout
        else:
            body = open(source, encoding="utf-8").read() if os.path.exists(source) else ""
            if os.path.exists(source):
                os.remove(source)
        if proc.returncode != 0 or not body.strip():
            return who, proc.returncode or "empty", proc.stderr[-300:]
        with open(os.path.join(reviews_dir, f"{who}.md"), "w", encoding="utf-8") as f:
            f.write(header + body)
        return who, 0, proc.stderr[-300:]

    with ThreadPoolExecutor(max_workers=len(jobs)) as pool:
        results = list(pool.map(run, jobs.items()))
    for who, code, err in results:
        print(f"{who}: exit={code} {err.strip()[:200]}", flush=True)
    return all(code == 0 for _, code, _ in results)


def pick_reviewers(who):
    if not who:
        return list(REVIEWERS)
    picked = who.split(",")
    unknown = set(picked) - set(REVIEWERS)
    if unknown:
        sys.exit(f"Unknown reviewer: {', '.join(sorted(unknown))} (use claude or codex)")
    return picked


def cmd_review(args):
    out_dir = os.path.join(RESULTS, args.round)
    picked = pick_reviewers(args.who)
    round_file = os.path.join(out_dir, "round.json")
    mode = json.load(open(round_file, encoding="utf-8")).get("mode") if os.path.exists(round_file) else "skill"
    snapshot = os.path.join(out_dir, "skill", "SKILL.md")
    if not os.path.exists(snapshot):
        snapshot = os.path.join(out_dir, "SKILL.md")  # 古いラウンドは SKILL.md だけを写していた
    prompt = open(os.path.join(HERE, "review-prompt.md"), encoding="utf-8").read().format(
        skill=snapshot, cases=CASES, outputs=os.path.join(out_dir, "outputs"))
    if mode == "baseline":
        prompt = ("注: このラウンドはスキルを使わずに生成した（比較用）。SKILL.md は読まず、"
                  "「SKILL.md の箇所」「SKILL.md の読みやすさ」「SKILL.md への提案」は書かない。\n\n" + prompt)
    codex_tmp = os.path.join(out_dir, "reviews", ".codex.tmp.md")
    jobs = {
        "claude": (["claude", "-p", prompt, "--model", "opus", "--allowedTools", "Read Glob Grep",
                    "--add-dir", CASES, "--add-dir", out_dir], "stdout"),
        "codex": (["codex", "exec", "--ephemeral", "--skip-git-repo-check", "-s", "read-only",
                   "-c", "model_reasoning_effort=\"high\"", "-C", out_dir, "-o", codex_tmp, prompt],
                  codex_tmp),
    }
    jobs = {k: v for k, v in jobs.items() if k in picked}
    return 0 if run_reviewers(jobs, out_dir, os.path.join(out_dir, "reviews"), 5400) else 1


def main():
    parser = argparse.ArgumentParser()
    sub = parser.add_subparsers(dest="cmd", required=True)
    g = sub.add_parser("gen")
    g.add_argument("round")
    g.add_argument("--baseline", action="store_true")
    g.add_argument("--only")
    g.add_argument("--jobs", type=int, default=5)
    r = sub.add_parser("review")
    r.add_argument("round")
    r.add_argument("--who", help="レビューに使うエージェントを claude または codex から選択（省略時は両方）")
    args = parser.parse_args()
    return {"gen": cmd_gen, "review": cmd_review}[args.cmd](args)


if __name__ == "__main__":
    sys.exit(main())
