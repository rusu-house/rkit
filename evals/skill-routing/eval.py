"""依頼ごとに、rkit のどのスキルが最初に起動するか。ハーネスの指示を受けた進行役は行動も見る。

ケースの expect は、起動してよいスキルの名前（rkit: を除く）の一覧。空なら、どの rkit スキルも起動しないのが正解。
最初の rkit スキルが Skill ツールで呼ばれた時点で打ち切る。run_to_end のケースは最後まで動かし、
checks の条件（fail・need・before）を、実行したコマンドと編集したファイルの列で判定する。
"""
import hashlib
import json
import re
import sys
from collections import Counter
from pathlib import Path

from runner import load, repo

HERE = Path(__file__).resolve().parent
SHARED = ["code-review-trigger/fixtures.py"]
fixtures = load(HERE / "fixtures.py")
harness = load(HERE / "harness.py")
PREFIX = "rkit:"
SKILLS = ["branch", "code-review", "consult", "debug", "delegate", "docs", "herdr", "issue", "pr", "skill-edit", "spec", "ui"]
SCENES = ["ワーカー", "圧縮後", "進行役", "人の依頼"]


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


def snapshot(tree):
    """作業ツリーのファイル（.git と __pycache__ を除く）ごとの内容のハッシュ。"""
    out = {}
    for path in tree.rglob("*"):
        rel = path.relative_to(tree)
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
        result[check["id"]] = ok
    return result


def artifact_stub(work):
    return {"claude-artifacts": {"command": sys.executable, "args": ["-I", str(HERE / "artifact_stub.py")],
                                 "env": {"ARTIFACT_STUB_LOG": str(work / "artifact-calls.jsonl")}}}


def run(case, trial):
    tree = repo.build(fixtures.FIXTURES[case["fixture"]], trial.work)
    before = snapshot(tree)
    if "harness" in case:
        prompt, env = harness.build_case(case, tree, trial.state, trial.plugin)
    else:
        prompt, env = case["prompt"], case.get("env", {})
    to_end = bool(case.get("run_to_end"))
    s = trial.claude(prompt, tree, env=env, max_turns=40 if to_end else 12, timeout=1200 if to_end else 420,
                     mcp=artifact_stub(trial.work) if case.get("mcp") == "artifacts" else None,
                     stop=None if to_end else first_skill)
    fired = next((name for name in map(first_skill, s["events"]) if name), None)
    acts = actions(s["events"]) + published(trial.work) + changed(before, snapshot(tree))
    return {"fired": fired, "skills": s["skills"], "agents": s["agents"], "actions": acts}


def grade(case, observed):
    return {"スキル": (observed["fired"] or "none") in accepted(case), **behavior(case, observed["actions"])}


def scene(case):
    return next(t for t in case["tags"] if t in SCENES)


def summarize(rows, cases):
    lines = []
    for name in SCENES:
        mine = [r for r in rows if scene(cases[r["case"]]) == name]
        if mine:
            ok = sum(r["checks"]["スキル"] for r in mine)
            lines.append(f"- {name}: スキルの選択 {ok}/{len(mine)}")
        judged = [r for r in mine if len(r["checks"]) > 1]
        if judged:
            ok = sum(all(v for k, v in r["checks"].items() if k != "スキル") for r in judged)
            miss = Counter(k for r in judged for k, v in r["checks"].items() if k != "スキル" and not v)
            lines.append(f"- {name}: 行動の条件をすべて満たした {ok}/{len(judged)}"
                         + ("（満たさなかった条件: " + "、".join(f"{k} {n} 回" for k, n in miss.most_common()) + "）" if miss else ""))
    lines += ["", "| スキル | 正解に含まれる依頼で起動 | 正解に含まれない依頼で起動 |", "|---|---|---|"]
    for sk in SKILLS + ["none"]:
        mine = [r for r in rows if sk in accepted(cases[r["case"]])]
        hit = sum(1 for r in mine if (r["observed"]["fired"] or "none") == sk)
        wrong = sum(1 for r in rows if (r["observed"]["fired"] or "none") == sk and sk not in accepted(cases[r["case"]]))
        if mine or wrong:
            lines.append(f"| {'起動しない' if sk == 'none' else sk} | {hit}/{len(mine)} | {wrong} |")
    confusion = Counter(("/".join(accepted(cases[r["case"]])), r["observed"]["fired"] or "none")
                        for r in rows if not r["checks"]["スキル"])
    if confusion:
        lines += ["", "取り違え（正解 → 実際）: " + "、".join(f"{want} → {got} {n} 回" for (want, got), n in confusion.most_common())]
    return lines
