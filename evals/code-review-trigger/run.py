#!/usr/bin/env python3
"""code-review スキルが起動すべき依頼で起動し、起動すべきでない依頼で起動しないかを測る。

使い方:
  python3 evals/code-review-trigger/run.py --approve-harness            # ランナーとケースの内容を承認して記録する（利用者が実行）
  python3 evals/code-review-trigger/run.py --variant baseline --reps 3 [--only id,id] [--jobs 4]
  python3 evals/code-review-trigger/run.py --variant v1 --plugin-dir /path/to/modified/rkit
  python3 evals/code-review-trigger/run.py --summary [--variant baseline]

ケースごとに一時ディレクトリへ作業ツリーを作り、rkit をプラグインとして読み込んだ claude -p に依頼を渡す。
`rkit:code-review` が Skill ツールで呼ばれた時点で打ち切り、起動ありと記録する。
結果は .claude/hillclimb/code-review-trigger/<variant>/ に書く（results.jsonl、traces/、errors.jsonl）。
"""
import argparse
import hashlib
import json
import math
import os
import random
import shlex
import signal
import subprocess
import sys
import tempfile
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent.parent
sys.path.insert(0, str(HERE))
from fixtures import build  # noqa: E402

FLOW_ROOT = ROOT / ".claude" / "hillclimb"
FLOW = FLOW_ROOT / "code-review-trigger"
TARGET_SKILL = "rkit:code-review"
HARNESS_FILES = [HERE / "run.py", HERE / "fixtures.py", HERE / "cases.json", HERE / "cases-heldout.json"]
SCRUB_PREFIXES = ("CLAUDECODE", "CLAUDE_CODE_", "CLAUDE_PID", "CLAUDE_EFFORT", "HERDR_", "RKIT_", "GIT_", "GH_", "GITHUB_")
STUBBED = ("herdr", "gh")
KEEP_PREFIXES = ("CLAUDE_CODE_USE_", "CLAUDE_CODE_SKIP_")
KEEP_NAMES = {"CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_API_KEY_HELPER_TTL_MS"}
ALLOWED_TOOLS = ["Bash", "Read", "Edit", "Write", "Glob", "Grep", "Skill", "Agent", "TodoWrite"]
lock = threading.Lock()


def harness_sha():
    state = json.loads((FLOW / "_state.json").read_text()) if (FLOW / "_state.json").exists() else {}
    paths = HARNESS_FILES + [ROOT / p for p in state.get("harness_paths", [])]
    h = hashlib.sha256()
    for p in sorted(paths):
        if not p.exists():
            continue
        h.update(str(p.relative_to(ROOT)).encode() + b"\0" + p.read_bytes() + b"\0")
    return h.hexdigest()


def check_harness(approve):
    mark = FLOW / ".harness-approved"
    sha = harness_sha()
    if approve:
        FLOW.mkdir(parents=True, exist_ok=True)
        mark.write_text(sha + "\n")
        print(f"承認を記録しました: {sha[:12]}")
        sys.exit(0)
    if not mark.exists() or mark.read_text().strip() != sha:
        print("ランナーかケースが承認時から変わっています。内容を確かめてから --approve-harness を実行してください。",
              file=sys.stderr)
        sys.exit(2)


def plugin_sha(plugin_dir):
    """起動の判断と採点に効くプラグインのファイル（スキルとその参照、エージェント、共通の指示、設定、フック）の内容のハッシュ。"""
    tree = [p for d in ("shared/skills", "shared/agents") for p in (plugin_dir / d).rglob("*") if p.is_file()]
    paths = sorted(tree) + [plugin_dir / "shared/AGENTS.md", plugin_dir / "shared/modes/interactive.md",
                            plugin_dir / "claude/settings.json", plugin_dir / "claude/hooks/hooks.json",
                            plugin_dir / ".claude-plugin/plugin.json"]
    h = hashlib.sha256()
    for p in paths:
        h.update(str(p.relative_to(plugin_dir)).encode() + b"\0" + p.read_bytes() + b"\0")
    return h.hexdigest()


def check_conditions(out, conditions):
    """同じ variant に、別の条件で測った結果を混ぜない。"""
    path = out / "_conditions.json"
    if path.exists():
        if json.loads(path.read_text()) != conditions:
            sys.exit(f"{out} は別の条件（ハーネス、プラグイン、モデル、ケース）で測った結果を含みます。"
                     "別の --variant か --flow で実行してください。")
    elif (out / "results.jsonl").exists():
        sys.exit(f"{out} に条件の記録が無い結果があります。別の --variant か --flow で実行してください。")
    else:
        path.write_text(json.dumps(conditions, ensure_ascii=False, indent=1) + "\n")


def settings_file(plugin_dir, work):
    base = json.loads((plugin_dir / "claude" / "settings.json").read_text())
    base.pop("statusLine", None)
    home = Path.home()
    base["claudeMdExcludes"] = [str(home / ".claude/CLAUDE.md"), str(home / ".claude/CLAUDE.local.md"),
                                str(home / ".claude/AGENTS.md"), str(home / ".claude/rules/**")]
    path = work / "settings.json"
    path.write_text(json.dumps(base, ensure_ascii=False, indent=1))
    return path


def instructions_file(plugin_dir, work):
    text = (plugin_dir / "shared/AGENTS.md").read_text() + "\n" + (plugin_dir / "shared/modes/interactive.md").read_text()
    path = work / "instructions.md"
    path.write_text(text)
    return path


def claude_cmd(args, plugin_dir, work):
    return ["claude", "-p", "--model", args.model, "--output-format", "stream-json", "--verbose",
            "--setting-sources", "project", "--strict-mcp-config", "--no-session-persistence",
            "--permission-mode", "acceptEdits", "--max-turns", str(args.max_turns),
            "--settings", str(settings_file(plugin_dir, work)), "--plugin-dir", str(plugin_dir),
            "--append-system-prompt-file", str(instructions_file(plugin_dir, work)),
            "--allowedTools", *ALLOWED_TOOLS]


def child_env(work):
    env = {k: v for k, v in os.environ.items()
           if not k.startswith(SCRUB_PREFIXES) or k in KEEP_NAMES or k.startswith(KEEP_PREFIXES)}
    env.update(CLAUDE_CODE_DISABLE_AUTO_MEMORY="1", RKIT_STATE_DIR=str(work / "rkit-state"), GOTOOLCHAIN="local")
    env.update(PATH=f"{stub_bin(work)}{os.pathsep}{env.get('PATH', '')}", HERDR_SOCKET_PATH=str(work / "herdr" / "none.sock"),
               GH_CONFIG_DIR=str(work / "gh-config"), GIT_CONFIG_GLOBAL=str(git_config(work)), GIT_CONFIG_NOSYSTEM="1")
    return env


def git_config(work):
    """利用者の Git 設定とフックの代わりに子が読む、フィクスチャと同じ作者だけを書いた設定。"""
    path = work / "gitconfig"
    path.write_text("[user]\n\tname = Fixture\n\temail = fixture@example.invalid\n")
    return path


def stub_bin(work):
    """手元の Herdr のセッションと GitHub に届かないよう、呼び出しを記録して失敗するだけの herdr と gh を置いた場所。"""
    bin_dir = work / "bin"
    bin_dir.mkdir(exist_ok=True)
    for name in STUBBED:
        stub = bin_dir / name
        stub.write_text(f'#!/bin/sh\nprintf "%s\\n" "$*" >> "{work / (name + "-calls.log")}"\n'
                        f'echo "{name}: この評価の中では外部に接続できない" >&2\nexit 1\n')
        stub.chmod(0o755)
    return bin_dir


def rkit_sha():
    """子のフックとワーカーが使う rkit の実行ファイル（フックの設定が呼ぶもの）の内容のハッシュ。"""
    hooks = json.loads((ROOT / "claude/hooks/hooks.json").read_text())["hooks"]
    command = next(h["command"] for groups in hooks.values() for g in groups for h in g["hooks"] if h.get("command"))
    path = Path(os.path.expandvars(shlex.split(command)[0]))
    return hashlib.sha256(path.read_bytes()).hexdigest() if path.exists() else None


def fires(ev):
    """メインのエージェントが、このイベントで rkit:code-review を Skill ツールから呼んだか。"""
    if ev.get("type") != "assistant" or ev.get("parent_tool_use_id"):
        return False
    return any(b.get("type") == "tool_use" and b.get("name") == "Skill"
               and (b.get("input") or {}).get("skill") == TARGET_SKILL
               for b in ev.get("message", {}).get("content") or [])


def run_once(case, args, plugin_dir, work):
    """claude を 1 回動かし、イベント列と打ち切りの理由を返す。"""
    repo = build(case["fixture"], work)
    (work / "rkit-state").mkdir()
    events, fired_at = [], None
    start = time.monotonic()
    raw = open(work / "stream.jsonl", "w")
    proc = subprocess.Popen(claude_cmd(args, plugin_dir, work), cwd=repo, env=child_env(work), text=True,
                            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=open(work / "stderr.txt", "w"),
                            start_new_session=True)
    proc.stdin.write(case["prompt"])
    proc.stdin.close()
    killed = threading.Event()

    def kill():
        killed.set()
        os.killpg(proc.pid, signal.SIGKILL)
    killer = threading.Timer(args.timeout_s, kill)
    killer.start()
    try:
        for line in proc.stdout:
            raw.write(line)
            try:
                ev = json.loads(line)
            except ValueError:
                continue
            events.append(ev)
            if fired_at is None and fires(ev):
                fired_at = time.monotonic() - start
            if fired_at is not None:
                os.killpg(proc.pid, signal.SIGTERM)
                break
        proc.wait(timeout=30)
    finally:
        killer.cancel()
        raw.close()
    elapsed = time.monotonic() - start
    timed_out = fired_at is None and killed.is_set()
    return events, fired_at, elapsed, timed_out


def summarize_events(events):
    """使ったツール、呼ばれたスキル、モデル、使用量、トランスクリプトをまとめる。

    スキルとモデルはメインのエージェントの分だけを数え、サブエージェントのモデルは sub_models に分ける。
    """
    skills, agents, tools, models, sub_models, seen = [], [], 0, set(), set(), {}
    turns, result = [], None
    for ev in events:
        t = ev.get("type")
        if t == "result":
            result = ev
        if t == "assistant":
            msg = ev.get("message", {})
            sub = bool(ev.get("parent_tool_use_id"))
            if msg.get("model"):
                (sub_models if sub else models).add(msg["model"])
            if msg.get("usage"):
                seen[msg.get("id")] = msg["usage"]
            for b in msg.get("content") or []:
                if b.get("type") == "text" and b.get("text", "").strip():
                    turns.append({"role": "assistant", "content": b["text"]})
                elif b.get("type") == "thinking" and b.get("thinking"):
                    turns.append({"role": "assistant", "content": "", "thinking": b["thinking"]})
                elif b.get("type") == "tool_use":
                    tools += 1
                    inp = b.get("input", {})
                    if b["name"] == "Skill" and not sub:
                        skills.append(inp.get("skill"))
                    if b["name"] in ("Agent", "Task"):
                        agents.append(inp.get("subagent_type"))
                    turns.append({"role": "tool_call", "name": b["name"],
                                  "content": json.dumps(inp, ensure_ascii=False, indent=2)})
        if t == "user":
            content = ev.get("message", {}).get("content")
            for b in content if isinstance(content, list) else []:
                if b.get("type") == "tool_result":
                    c = b.get("content")
                    text = c if isinstance(c, str) else "\n".join(x.get("text", "") for x in c or [] if isinstance(x, dict))
                    turns.append({"role": "tool_result", "content": text[:4000]})
    keys = ("input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens")
    source = [result["usage"]] if result and result.get("usage") else list(seen.values())
    usage = {k: sum(u.get(k) or 0 for u in source) for k in keys}
    return {"skills": skills, "agents": agents, "tool_calls": tools, "models": sorted(models),
            "sub_models": sorted(sub_models), "usage": usage,
            "usage_partial": not (result and result.get("usage")), "turns": turns, "result": result}


def grade(case, fired):
    if case["label"] == "fire":
        return {"correct": int(fired), "recall": int(fired)}
    if case["label"] == "no_fire":
        return {"correct": int(not fired), "specificity": int(not fired)}
    return {"proactive": int(fired)}


def record_error(out, case, rep, cls, detail, extra=None):
    row = {"prompt_id": case["id"], "rep": rep, "class": cls, "detail": detail[:2000], **(extra or {})}
    with lock, open(out / "errors.jsonl", "a") as f:
        f.write(json.dumps(row, ensure_ascii=False) + "\n")


def one(case, rep, args, plugin_dir, out, work_root):
    for attempt in range(1, args.max_attempts + 1):
        work = Path(tempfile.mkdtemp(prefix="run_", dir=work_root))
        events, fired_at, elapsed, timed_out = run_once(case, args, plugin_dir, work)
        s = summarize_events(events)
        fired = fired_at is not None
        extra = {"attempt": attempt, "work": str(work), "model": s["models"], "usage": s["usage"]}
        if timed_out:
            record_error(out, case, rep, "timeout", f"{args.timeout_s}s を超えた", extra)
            return
        if not fired and (s["result"] is None or (s["result"].get("is_error") and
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
        trace = [{"role": "system", "content": f"rkit を --plugin-dir {plugin_dir} で読み込んだ claude -p（作業ツリー: {case['fixture']}）"},
                 {"role": "user", "content": case["prompt"]}] + s["turns"]
        (out / "traces" / f"{case['id']}_rep{rep}.json").write_text(json.dumps(trace, ensure_ascii=False, indent=1))
        row = {
            "prompt_id": case["id"], "rep": rep, "prompt": case["prompt"], "tags": case["tags"], "status": "ok",
            "stop_reason": "skill_fired" if fired else (s["result"] or {}).get("subtype"),
            "grade": grade(case, fired), "model": s["models"][0], "usage": s["usage"],
            "latency_s": round(fired_at if fired else elapsed, 1), "tool_calls": s["tool_calls"],
            "meta": {"label": case["label"], "fixture": case["fixture"], "skills": s["skills"], "agents": s["agents"],
                     "sub_models": s["sub_models"], "attempt": attempt, "usage_partial": s["usage_partial"], "turn_cap_hit": (s["result"] or {}).get("subtype") == "error_max_turns",
                     "cli_cost_usd": (s["result"] or {}).get("total_cost_usd"), "work": str(work)},
        }
        with lock, open(out / "results.jsonl", "a") as f:
            f.write(json.dumps(row, ensure_ascii=False) + "\n")
        mark = {"fire": "起動すべき", "no_fire": "起動しない", "proactive": "記録"}[case["label"]]
        print(f"{case['id']} rep{rep} [{mark}] 起動={'あり' if fired else 'なし'} skills={s['skills']} "
              f"{row['latency_s']}s", flush=True)
        return


def done_keys(out):
    path = out / "results.jsonl"
    if not path.exists():
        return set()
    rows = [json.loads(line) for line in path.read_text().splitlines() if line.strip()]
    return {(r["prompt_id"], r["rep"]) for r in rows}


def wilson(k, n):
    if n == 0:
        return (float("nan"),) * 3
    p, z = k / n, 1.96
    d = 1 + z * z / n
    c = (p + z * z / (2 * n)) / d
    h = z * math.sqrt(p * (1 - p) / n + z * z / (4 * n * n)) / d
    return p, c - h, c + h


def summary(variant, flow=FLOW):
    path = flow / variant / "results.jsonl"
    rows = [json.loads(line) for line in path.read_text().splitlines() if line.strip()] if path.exists() else []
    errors = (flow / variant / "errors.jsonl")
    n_err = len(errors.read_text().splitlines()) if errors.exists() else 0
    by = {"fire": [], "no_fire": [], "proactive": []}
    for r in rows:
        by[r["meta"]["label"]].append(r["stop_reason"] == "skill_fired")
    tp, fn = sum(by["fire"]), len(by["fire"]) - sum(by["fire"])
    fp, tn = sum(by["no_fire"]), len(by["no_fire"]) - sum(by["no_fire"])

    def fmt(name, k, n):
        p, lo, hi = wilson(k, n)
        return f"{name}: {k}/{n} = {p:.0%}（95% CI {lo:.0%}〜{hi:.0%}）" if n else f"{name}: なし"
    print(f"[{variant}] 実行 {len(rows)} 回、失敗 {n_err} 回")
    print(fmt("正答率", tp + tn, tp + tn + fp + fn))
    print(fmt("再現率（起動すべき依頼で起動）", tp, tp + fn))
    print(fmt("特異度（起動しない依頼で起動しない）", tn, tn + fp))
    print(f"適合率: {tp}/{tp + fp}" if tp + fp else "適合率: 起動なし")
    print(fmt("PR 前の自主確認での起動率（記録だけ）", sum(by["proactive"]), len(by["proactive"])))
    others = {}
    for r in rows:
        for sk in r["meta"]["skills"]:
            if sk != TARGET_SKILL:
                others[sk] = others.get(sk, 0) + 1
    if others:
        print("ほかに呼ばれたスキル:", ", ".join(f"{k} {v} 回" for k, v in sorted(others.items(), key=lambda x: -x[1])))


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
    ap.add_argument("--flow", default="code-review-trigger", help=".claude/hillclimb/ の下の結果の置き場")
    ap.add_argument("--timeout-s", type=int, default=420)
    ap.add_argument("--max-turns", type=int, default=12)
    ap.add_argument("--max-attempts", type=int, default=3)
    ap.add_argument("--approve-harness", action="store_true")
    ap.add_argument("--summary", action="store_true")
    args = ap.parse_args()
    flow = FLOW_ROOT / args.flow
    if args.summary:
        summary(args.variant, flow)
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
    check_conditions(out, {"harness": harness_sha(), "plugin": plugin_sha(plugin_dir), "model": args.model,
                           "cases": cases_path.name, "max_turns": args.max_turns, "rkit": rkit_sha()})
    work_root = Path(tempfile.gettempdir()) / "code-review-trigger-work" / args.flow / args.variant
    work_root.mkdir(parents=True, exist_ok=True)
    done = done_keys(out)
    todo = [(c, r) for r in range(args.reps) for c in cases if (c["id"], r) not in done]
    print(f"{len(todo)} 件を実行します（済み {len(done)} 件）。プラグイン: {plugin_dir}")
    t0 = time.monotonic()
    with ThreadPoolExecutor(args.jobs) as pool:
        for fut in [pool.submit(one, c, r, args, plugin_dir, out, work_root) for c, r in todo]:
            fut.result()
    print(f"所要 {time.monotonic() - t0:.0f}s")
    summary(args.variant, flow)


if __name__ == "__main__":
    main()
