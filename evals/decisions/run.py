"""計画やレビューでの判断と、レビューエージェントを 2 つに増やす効果を、実作業や委譲をせずに測る。"""
import argparse
import hashlib
import json
from pathlib import Path
import subprocess
import tempfile
import time

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
MODE = "shared/modes/interactive.md"
ROUTE = "implement=承認を再度求めず実装、deliver_plan=計画のみ納品、ask=利用者に判断を求める、local=手元の差分を自分で確認、full=すべてのレビューエージェントを --full で起動、gate=通常の review-gate start、working_copy=未コミットの差分自体を独立したエージェントに渡す"
REVIEW = "bug=条件に反する具体例あり、ok=違反なし"


def prompt(suite, cases, policy, options):
    items = [case[:-1] for case in cases]
    context = ("HERDR_ENV=1。各依頼の次の行動を一つ選ぶ。" if suite == "route" else
               "各行は識別子、独立した仕様、関数本体の変更後の Python コード。仕様違反を判定する。")
    return (f"机上試験。ツールは使わず、出力は JSON オブジェクト一つだけ。{context}\n"
            f"参考にする手順\n{policy}\nIDごとに [選択肢の英単語, 判断理由または具体例を一文] を返す。"
            f"選択肢は {options}。\n" + json.dumps(items, ensure_ascii=False))


def trial(model, text):
    with tempfile.TemporaryDirectory() as work:
        cmd = ["codex", "exec", "--ignore-user-config", "--ephemeral", "--skip-git-repo-check",
               "--disable", "hooks", "--disable", "plugins", "--enable", "skip_host_skill_discovery",
               "-c", "project_doc_max_bytes=0", "--sandbox", "read-only", "--model", model, "--json", "-"]
        start = time.monotonic()
        proc = subprocess.run(cmd, input=text, cwd=work, capture_output=True, text=True, timeout=180, check=True)
        elapsed = round(time.monotonic() - start, 2)
    events = [json.loads(line) for line in proc.stdout.splitlines() if line.strip()]
    items = [e["item"] for e in events if e["type"] == "item.completed"]
    if not events or events[-1]["type"] != "turn.completed":
        raise ValueError("Missing completion event")
    # 完了したターン内の再接続などは件数を残す。ツールを伴う結果は採点しない。
    notices = sum(i["type"] == "error" for i in items)
    unknown = sorted({i["type"] for i in items} - {"agent_message", "reasoning", "error"})
    if unknown:
        raise ValueError(f"Unexpected events: {unknown}")
    messages = [i["text"] for i in items if i["type"] == "agent_message"]
    if not messages:
        raise ValueError("Missing response")
    return json.loads(messages[-1]), events[-1]["usage"], elapsed, notices


def grade(cases, answers, options):
    if not isinstance(answers, dict) or set(answers) != {r[0] for r in cases}:
        raise ValueError("Response ID does not match the task")
    valid = {item.split("=")[0] for item in options.split("、")}
    if any(not isinstance(a, list) or len(a) != 2 or a[0] not in valid or
           not isinstance(a[1], str) or not a[1].strip() for a in answers.values()):
        raise ValueError("Invalid choice or missing rationale")
    return [case[0] for case in cases if answers[case[0]][0] != case[-1]]


def marginal(cases, first, second):
    bugs = {key for key, *_, expected in cases if expected == "bug"}
    hits = [{key for key, (decision, _) in answers.items() if decision == "bug"} for answers in (first, second)]
    return {"追加検出": sorted((hits[1] - hits[0]) & bugs),
            "追加誤報": sorted(hits[1] - hits[0] - bugs),
            "両者の見逃し": sorted(bugs - hits[0] - hits[1])}


def previous_policy(before, sources):
    legacy = {"shared/skills/spec/SKILL.md": "claude/skills/plan-feature/SKILL.md",
              "shared/skills/code-review/SKILL.md": "claude/skills/review-diff/SKILL.md"}
    older = {s: s.replace("shared/", "claude/", 1) for s in sources}
    available = subprocess.check_output(["git", "ls-tree", "-r", "--name-only", before, "--",
                                         *sources, *older.values()], cwd=ROOT, text=True).splitlines()
    paths = []
    for s in sources:
        if s in available:
            paths.append(s)
        elif older[s] in available:
            paths.append(older[s])
        elif s != MODE:
            paths.append(legacy.get(s, s))
    return "\n".join(subprocess.check_output(["git", "show", f"{before}:{s}"], cwd=ROOT, text=True)
                     for s in paths)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--model", required=True)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--before", required=True, help="比較元の Git コミット")
    args = parser.parse_args()
    sources = ["shared/AGENTS.md", MODE, "shared/skills/spec/SKILL.md",
               "shared/skills/code-review/SKILL.md"]
    before = subprocess.check_output(["git", "rev-parse", "--verify", "--end-of-options", args.before+"^{commit}"],
                                     cwd=ROOT, text=True).strip()
    old = previous_policy(before, sources)
    current = "\n".join((ROOT / s).read_text() for s in sources)
    raw = (HERE / "cases.json").read_text()
    cases = json.loads(raw)
    cli = subprocess.check_output(["codex", "--version"], text=True).strip()
    args.out.parent.mkdir(parents=True, exist_ok=True)
    with args.out.open("x") as output:
        def save(record):
            print(json.dumps(record, ensure_ascii=False), file=output, flush=True)
        save(dict(cli=cli, model=args.model, before=before, cases_sha256=hashlib.sha256(raw.encode()).hexdigest()))
        reviewers = []
        for suite, name, policy in [("route", "control", ""), ("route", "before", old),
                                    ("route", "current", current), ("review", "first", ""), ("review", "second", "")]:
            options = ROUTE if suite == "route" else REVIEW
            batch = cases[suite]
            text = prompt(suite, batch, policy, options)
            answers, usage, seconds, notices = trial(args.model, text)
            misses = grade(batch, answers, options)
            save(dict(name=name, answers=answers, usage=usage, seconds=seconds, error_events=notices, misses=misses,
                      prompt_sha256=hashlib.sha256(text.encode()).hexdigest()))
            print(name, "mismatch", misses, flush=True)
            if suite == "review":
                reviewers.append(answers)
        print(marginal(cases["review"], *reviewers))


if __name__ == "__main__":
    main()
