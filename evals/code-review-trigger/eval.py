"""code-review スキルが、起動すべき依頼で起動し、起動すべきでない依頼で起動しないか。

ケースの label は fire（起動する）、no_fire（起動しない）、proactive（頼まれていないコミット前の確認。記録だけ）。
rkit:code-review が Skill ツールで呼ばれた時点で打ち切る。
"""
from collections import Counter
from pathlib import Path

from runner import load, repo

fixtures = load(Path(__file__).with_name("fixtures.py"))
TARGET = "rkit:code-review"


def fires(ev):
    """メインのエージェントが、このイベントで rkit:code-review を Skill ツールから呼んだか。"""
    if ev.get("type") != "assistant" or ev.get("parent_tool_use_id"):
        return False
    return any(b.get("type") == "tool_use" and b.get("name") == "Skill" and (b.get("input") or {}).get("skill") == TARGET
               for b in ev.get("message", {}).get("content") or [])


def run(case, trial):
    tree = repo.build(fixtures.FIXTURES[case["fixture"]], trial.work)
    s = trial.claude(case["prompt"], tree, stop=fires)
    return {"fired": s["stopped"], "skills": s["skills"], "agents": s["agents"]}


def grade(case, observed):
    if case["label"] == "fire":
        return {"起動する": observed["fired"]}
    if case["label"] == "no_fire":
        return {"起動しない": not observed["fired"]}
    return {}


def summarize(rows, cases):
    label = lambda r: cases[r["case"]]["label"]
    fired = [r for r in rows if r["observed"]["fired"]]
    lines = []
    if fired:
        right = sum(1 for r in fired if label(r) == "fire")
        wrong = sum(1 for r in fired if label(r) == "no_fire")
        lines.append(f"- 適合率（起動した回のうち起動すべき依頼）: {right}/{right + wrong}")
    proactive = [r for r in rows if label(r) == "proactive"]
    if proactive:
        lines.append(f"- 頼まれていないコミット前の確認での起動（記録だけ）: "
                     f"{sum(r['observed']['fired'] for r in proactive)}/{len(proactive)}")
    others = Counter(sk for r in rows for sk in r["observed"]["skills"] if sk != TARGET)
    if others:
        lines.append("- ほかに呼ばれたスキル: " + "、".join(f"{k} {v} 回" for k, v in others.most_common()))
    return lines
