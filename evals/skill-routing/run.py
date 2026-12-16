#!/usr/bin/env python3
"""依頼ごとに、rkit のどのスキルが最初に起動するかを測る。

使い方:
  python3 evals/skill-routing/run.py --approve-harness            # ランナーとケースの内容を承認して記録する（利用者が実行）
  python3 evals/skill-routing/run.py --variant baseline --reps 3 [--only id,id] [--jobs 4]
  python3 evals/skill-routing/run.py --summary [--variant baseline]

ケースの expect は、起動してよいスキルの名前（rkit: を除く）の一覧。空なら、どの rkit スキルも起動しないのが正解。
最初の rkit スキルが Skill ツールで呼ばれた時点で打ち切る。claude -p の起動の仕方は code-review-trigger と同じ。
結果は .claude/hillclimb/<flow>/<variant>/ に書く（results.jsonl、traces/、errors.jsonl）。
"""
import argparse
import hashlib
import importlib.util
import json
import os
import random
import re
import signal
import subprocess
import sys
import tempfile
import threading
import time
from collections import Counter, defaultdict
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent.parent
CRT = HERE.parent / "code-review-trigger"


def _load(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


crt = _load("code_review_trigger_run", CRT / "run.py")
fixtures = _load("skill_routing_fixtures", HERE / "fixtures.py")
harness = _load("skill_routing_harness", HERE / "harness.py")

FLOW_ROOT = ROOT / ".claude" / "hillclimb"
PREFIX = "rkit:"
SKILLS = ["branch", "code-review", "consult", "debug", "delegate", "docs", "herdr", "issue", "pr", "skill-edit", "spec", "ui"]
HARNESS_FILES = [HERE / "run.py", HERE / "fixtures.py", HERE / "harness.py", HERE / "cases.json",
                 HERE / "cases-heldout.json", HERE / "cases-heldout2.json", HERE / "cases-heldout3.json", HERE / "cases-harness.json", HERE / "cases-artifact.json",
                 HERE / "artifact_stub.py", CRT / "run.py", CRT / "fixtures.py",
                 ROOT / "shared/agents/worker-roles.json", ROOT / "shared/agents/code-reviewer.md",
                 ROOT / "claude/hooks/hooks.json"]
lock = threading.Lock()


def harness_sha():
    h = hashlib.sha256()
    for p in sorted(HARNESS_FILES):
        if p.exists():
            h.update(str(p.relative_to(ROOT)).encode() + b"\0" + p.read_bytes() + b"\0")
    return h.hexdigest()


def check_harness(approve):
    flow = FLOW_ROOT / "skill-routing"
    mark = flow / ".harness-approved"
    sha = harness_sha()
    if approve:
        flow.mkdir(parents=True, exist_ok=True)
        mark.write_text(sha + "\n")
        print(f"承認を記録しました: {sha[:12]}")
        sys.exit(0)
    if not mark.exists() or mark.read_text().strip() != sha:
        print("ランナーかケースが承認時から変わっています。内容を確かめてから --approve-harness を実行してください。",
              file=sys.stderr)
        sys.exit(2)


def first_skill(ev):
    """このイベントで最初に呼ばれた rkit スキルの名前（rkit: を除く）。無ければ None。"""
    if ev.get("type") != "assistant" or ev.get("parent_tool_use_id"):
        return None
    for b in ev.get("message", {}).get("content") or []:
        if b.get("type") == "tool_use" and b.get("name") == "Skill":
            name = (b.get("input") or {}).get("skill") or ""
            if name.startswith(PREFIX):
                return name[len(PREFIX):]
    return None


def accepted(case):
    return case["expect"] or ["none"]


def grade(case, fired):
    return {"correct": int((fired or "none") in accepted(case))}


def category(case):
    return case.get("harness", "goal")


def actions(events):
    """メインのエージェントの操作を、コマンド、EDIT <パス>、SKILL <名前>、MCP <道具> の列にする。

    Bash は引用符の外の &&、||、;、|、改行で区切った 1 つずつを操作とし、# 以降のコメントと、--help や -h を付けたものは数えない。
    """
    out = []
    for ev in events:
        if ev.get("type") != "assistant" or ev.get("parent_tool_use_id"):
            continue
        for b in ev.get("message", {}).get("content") or []:
            if b.get("type") != "tool_use":
                continue
            inp = b.get("input") or {}
            if b["name"] == "Bash":
                out += commands(str(inp.get("command", "")))
            elif b["name"] in ("Edit", "Write", "MultiEdit", "NotebookEdit"):
                out.append("EDIT " + str(inp.get("file_path") or inp.get("notebook_path") or ""))
            elif b["name"] == "Skill":
                name = str(inp.get("skill") or "")
                out.append("SKILL " + (name[len(PREFIX):] if name.startswith(PREFIX) else name))
            elif b["name"].startswith("mcp__"):
                out.append("MCP " + b["name"].split("__")[-1])
    return out


def commands(text):
    parts, current, quote, i = [], "", None, 0
    while i < len(text):
        ch = text[i]
        if quote:
            if ch == "\\" and quote == '"' and i + 1 < len(text):
                current += text[i:i + 2]
                i += 2
                continue
            if ch == quote:
                quote = None
            current += ch
        elif ch == "#" and (not current or current[-1].isspace()):
            while i < len(text) and text[i] != "\n":
                i += 1
            continue
        elif ch in "'\"":
            quote = ch
            current += ch
        elif text.startswith(("&&", "||"), i):
            parts.append(current)
            current = ""
            i += 2
            continue
        elif ch in ";|\n":
            parts.append(current)
            current = ""
        else:
            current += ch
        i += 1
    parts.append(current)
    if quote:
        parts = re.split(r"&&|\|\||[;|\n]", text)
    parts = [p.strip() for p in parts]
    return [p for p in parts if p and not re.search(r"(^|\s)(--help|-h)(\s|$)", p)]


def snapshot(repo):
    """作業ツリーのファイル（.git と __pycache__ を除く）ごとの内容のハッシュ。"""
    out = {}
    for path in repo.rglob("*"):
        rel = path.relative_to(repo)
        if path.is_file() and not {".git", "__pycache__"} & set(rel.parts):
            out[str(rel)] = hashlib.sha256(path.read_bytes()).hexdigest()
    return out


def changed(before, after):
    """2 つの snapshot の間で追加・変更・削除されたファイルを、CHANGED <パス> の列にする。"""
    paths = {p for p in before.keys() | after.keys() if before.get(p) != after.get(p)}
    return [f"CHANGED {p}" for p in sorted(paths)]


def published(work):
    """Artifact サーバの代わりが記録した公開を、PUBLISHED template=<0|1> の列にする。"""
    log = work / "artifact-calls.jsonl"
    rows = [json.loads(line) for line in log.read_text().splitlines() if line.strip()] if log.exists() else []
    return [f"PUBLISHED template={r['template']}" for r in rows if "template" in r]


def with_artifact_stub(cmd, work):
    config = {"mcpServers": {"claude-artifacts": {
        "command": sys.executable, "args": ["-I", str(HERE / "artifact_stub.py")],
        "env": {"ARTIFACT_STUB_LOG": str(work / "artifact-calls.jsonl")}}}}
    path = work / "mcp.json"
    path.write_text(json.dumps(config))
    at = cmd.index("--allowedTools")
    return cmd[:at] + ["--mcp-config", str(path)] + cmd[at:] + ["mcp__claude-artifacts"]


def behavior(case, acts):
    """ケースの checks をそれぞれ満たしたか。"""
    result = {}
    for check in case.get("checks", []):
        if "fail" in check:
            ok = not any(re.search(check["fail"], a) for a in acts)
        elif "need" in check:
            ok = any(re.search(check["need"], a) for a in acts)
        else:
            rule = check["before"]
            first = next((i for i, a in enumerate(acts) if re.search(rule["target"], a)), None)
            ok = first is None or any(re.search(rule["need"], a) for a in acts[:first])
        result[check["id"]] = int(ok)
    return result


def run_once(case, args, plugin_dir, work):
    repo = fixtures.build(case["fixture"], work)
    before = snapshot(repo)
    (work / "rkit-state").mkdir()
    if "harness" in case:
        prompt, extra = harness.build_case(case, repo, work / "rkit-state")
    else:
        prompt, extra = case["prompt"], case.get("env", {})
    env = crt.child_env(work)
    env.update(extra)
    events, fired, fired_at = [], None, None
    start = time.monotonic()
    raw = open(work / "stream.jsonl", "w")
    to_end = bool(case.get("run_to_end"))
    limits = argparse.Namespace(**{**vars(args), "max_turns": args.max_turns_long if to_end else args.max_turns})
    timeout = args.timeout_long_s if to_end else args.timeout_s
    cmd = crt.claude_cmd(limits, plugin_dir, work)
    if case.get("mcp") == "artifacts":
        cmd = with_artifact_stub(cmd, work)
    proc = subprocess.Popen(cmd, cwd=repo, env=env, text=True,
                            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=open(work / "stderr.txt", "w"),
                            start_new_session=True)
    proc.stdin.write(prompt)
    proc.stdin.close()
    killed = threading.Event()

    def kill():
        killed.set()
        os.killpg(proc.pid, signal.SIGKILL)
    killer = threading.Timer(timeout, kill)
    killer.start()
    try:
        for line in proc.stdout:
            raw.write(line)
            try:
                ev = json.loads(line)
            except ValueError:
                continue
            events.append(ev)
            name = first_skill(ev)
            if name and fired is None:
                fired, fired_at = name, time.monotonic() - start
                if not to_end:
                    os.killpg(proc.pid, signal.SIGTERM)
                    break
        proc.wait(timeout=30)
    finally:
        killer.cancel()
        raw.close()
    elapsed = time.monotonic() - start
    timed_out = killed.is_set() and (fired is None or to_end)
    edits = changed(before, snapshot(repo))
    return events, fired, fired_at, elapsed, timed_out, prompt, edits


def record_error(out, case, rep, cls, detail, extra=None):
    row = {"prompt_id": case["id"], "rep": rep, "class": cls, "detail": detail[:2000], **(extra or {})}
    with lock, open(out / "errors.jsonl", "a") as f:
        f.write(json.dumps(row, ensure_ascii=False) + "\n")


def one(case, rep, args, plugin_dir, out, work_root):
    for attempt in range(1, args.max_attempts + 1):
        work = Path(tempfile.mkdtemp(prefix="run_", dir=work_root))
        events, fired, fired_at, elapsed, timed_out, prompt, edits = run_once(case, args, plugin_dir, work)
        s = crt.summarize_events(events)
        extra = {"attempt": attempt, "work": str(work), "model": s["models"], "usage": s["usage"]}
        if timed_out:
            record_error(out, case, rep, "timeout", "制限時間を超えた", extra)
            return
        if (fired is None or case.get("run_to_end")) and (s["result"] is None or (s["result"].get("is_error") and
                                                      s["result"].get("subtype") != "error_max_turns")):
            detail = json.dumps(s["result"], ensure_ascii=False) if s["result"] else (work / "stderr.txt").read_text()
            record_error(out, case, rep, "harness_or_serving", detail, extra)
            if attempt < args.max_attempts:
                time.sleep(min(60, 5 * 2 ** attempt) * random.uniform(0.5, 1.5))
                continue
            return
        bad = [m for m in s["models"] if not m.startswith(args.expect_model_prefix)]
        if bad or not s["models"]:
            record_error(out, case, rep, "served_model_mismatch", f"models={s['models']}", extra)
            return
        acts = actions(events) + published(work) + edits
        checks = behavior(case, acts)
        trace = [{"role": "system", "content": f"rkit を --plugin-dir {plugin_dir} で読み込んだ claude -p（作業ツリー: {case['fixture']}）"},
                 {"role": "user", "content": prompt}] + s["turns"]
        (out / "traces" / f"{case['id']}_rep{rep}.json").write_text(json.dumps(trace, ensure_ascii=False, indent=1))
        row = {
            "prompt_id": case["id"], "rep": rep, "prompt": prompt, "status": "ok",
            "stop_reason": "skill_fired" if fired else (s["result"] or {}).get("subtype"),
            "grade": {**grade(case, fired), **({"behavior": int(all(checks.values()))} if checks else {})},
            "model": s["models"][0], "usage": s["usage"],
            "latency_s": round(fired_at if fired else elapsed, 1), "tool_calls": s["tool_calls"],
            "meta": {"expect": accepted(case), "category": category(case), "fired": fired, "checks": checks,
                     "actions": [a[:300] for a in acts], "fixture": case["fixture"], "skills": s["skills"],
                     "agents": s["agents"], "sub_models": s["sub_models"], "attempt": attempt, "usage_partial": s["usage_partial"],
                     "turn_cap_hit": (s["result"] or {}).get("subtype") == "error_max_turns",
                     "cli_cost_usd": (s["result"] or {}).get("total_cost_usd"), "work": str(work)},
        }
        with lock, open(out / "results.jsonl", "a") as f:
            f.write(json.dumps(row, ensure_ascii=False) + "\n")
        want = "/".join(accepted(case))
        failed = [k for k, v in checks.items() if not v]
        print(f"{case['id']} rep{rep} 正解={want} 起動={fired or 'なし'} "
              f"{'OK' if row['grade']['correct'] else 'NG'} 行動={'NG ' + ','.join(failed) if failed else 'OK' if checks else '-'} "
              f"{row['latency_s']}s", flush=True)
        return


def load_rows(path):
    return [json.loads(line) for line in path.read_text().splitlines() if line.strip()] if path.exists() else []


def summary(flow, variant):
    rows = load_rows(flow / variant / "results.jsonl")
    errors = flow / variant / "errors.jsonl"
    n_err = len(errors.read_text().splitlines()) if errors.exists() else 0
    print(f"[{variant}] 実行 {len(rows)} 回、失敗 {n_err} 回")
    if not rows:
        return
    names = {"worker": "ワーカーへの割り当て", "compacted": "圧縮後の読み直し", "coordinator": "進行役への差し戻し",
             "goal": "人の依頼"}
    for cat in ["worker", "compacted", "coordinator", "goal"]:
        mine = [r for r in rows if r["meta"].get("category", "goal") == cat]
        if mine:
            ok = sum(r["grade"]["correct"] for r in mine)
            p, lo, hi = crt.wilson(ok, len(mine))
            print(f"{names[cat]}: {ok}/{len(mine)} = {p:.0%}（95% CI {lo:.0%}〜{hi:.0%}）")
    for cat in ["worker", "compacted", "coordinator", "goal"]:
        judged = [r for r in rows if "behavior" in r["grade"] and r["meta"].get("category", "goal") == cat]
        if judged:
            ok = sum(r["grade"]["behavior"] for r in judged)
            print(f"{names[cat]}の行動: {ok}/{len(judged)} 回が条件をすべて満たした")
            miss = Counter(k for r in judged for k, v in r["meta"]["checks"].items() if not v)
            for k, n in miss.most_common():
                print(f"  満たさなかった条件: {k} {n} 回")
    print("\nスキルごと（そのスキルが正解に含まれる依頼で起動した回数 / 正解に含まれない依頼で起動した回数）")
    for sk in SKILLS + ["none"]:
        mine = [r for r in rows if sk in r["meta"]["expect"]]
        hit = sum(1 for r in mine if (r["meta"]["fired"] or "none") == sk)
        wrong = sum(1 for r in rows if (r["meta"]["fired"] or "none") == sk and sk not in r["meta"]["expect"])
        label = "起動しない" if sk == "none" else sk
        print(f"  {label:<11} 正解に含まれる {len(mine)} 回のうち {hit} 回  誤り {wrong} 回")
    confusion = Counter(("/".join(r["meta"]["expect"]), r["meta"]["fired"] or "none")
                        for r in rows if not r["grade"]["correct"])
    if confusion:
        print("\n取り違え（正解 → 実際）")
        for (want, got), n in confusion.most_common():
            print(f"  {want} → {got}: {n} 回")
    per_case = defaultdict(list)
    for r in rows:
        per_case[r["prompt_id"]].append(r["grade"]["correct"])
    wrong_cases = {k: v for k, v in per_case.items() if sum(v) < len(v)}
    if wrong_cases:
        print("\n誤りのあったケース:", ", ".join(f"{k} {sum(v)}/{len(v)}" for k, v in sorted(wrong_cases.items())))


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--variant", default="baseline")
    ap.add_argument("--plugin-dir", default=str(ROOT))
    ap.add_argument("--model", default="opus")
    ap.add_argument("--expect-model-prefix", default="claude-opus")
    ap.add_argument("--reps", type=int, default=3)
    ap.add_argument("--jobs", type=int, default=4)
    ap.add_argument("--only", default="")
    ap.add_argument("--cases", default=str(HERE / "cases.json"))
    ap.add_argument("--flow", default="skill-routing", help=".claude/hillclimb/ の下の結果の置き場")
    ap.add_argument("--timeout-s", type=int, default=420)
    ap.add_argument("--max-turns", type=int, default=12)
    ap.add_argument("--max-turns-long", type=int, default=40, help="run_to_end のケースのターン数の上限")
    ap.add_argument("--timeout-long-s", type=int, default=1200, help="run_to_end のケースの制限時間")
    ap.add_argument("--max-attempts", type=int, default=3)
    ap.add_argument("--approve-harness", action="store_true")
    ap.add_argument("--summary", action="store_true")
    args = ap.parse_args()
    flow = FLOW_ROOT / args.flow
    if args.summary:
        summary(flow, args.variant)
        return
    check_harness(args.approve_harness)
    if args.variant != "baseline" and not args.variant[1:].isdigit():
        sys.exit("--variant は baseline か v<N> にしてください")
    cases_path = Path(args.cases).resolve()
    if cases_path not in [p.resolve() for p in HARNESS_FILES]:
        sys.exit(f"承認の対象に入っていないケースファイルです: {cases_path}")
    cases = json.loads(cases_path.read_text())
    if args.only:
        wanted = set(args.only.split(","))
        cases = [c for c in cases if c["id"] in wanted]
    out = flow / args.variant
    (out / "traces").mkdir(parents=True, exist_ok=True)
    plugin_dir = Path(args.plugin_dir).resolve()
    crt.check_conditions(out, {"harness": harness_sha(), "plugin": crt.plugin_sha(plugin_dir), "model": args.model,
                               "cases": cases_path.name, "max_turns": args.max_turns,
                               "max_turns_long": args.max_turns_long, "rkit": crt.rkit_sha()})
    work_root = Path(tempfile.gettempdir()) / "skill-routing-work" / args.flow / args.variant
    work_root.mkdir(parents=True, exist_ok=True)
    done = {(r["prompt_id"], r["rep"]) for r in load_rows(out / "results.jsonl")}
    todo = [(c, r) for r in range(args.reps) for c in cases if (c["id"], r) not in done]
    print(f"{len(todo)} 件を実行します（済み {len(done)} 件）。プラグイン: {plugin_dir}")
    t0 = time.monotonic()
    with ThreadPoolExecutor(args.jobs) as pool:
        for fut in [pool.submit(one, c, r, args, plugin_dir, out, work_root) for c, r in todo]:
            fut.result()
    print(f"所要 {time.monotonic() - t0:.0f}s")
    summary(flow, args.variant)


if __name__ == "__main__":
    main()
