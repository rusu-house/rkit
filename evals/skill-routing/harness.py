"""ハーネスが送る指示（ワーカーへの割り当て、進行役への差し戻し）と、それが指す run のファイルを組み立てる。

文面は internal/dispatch/prompt.go、internal/run/coordinator.go、internal/run/lifecycle.go に合わせる。
役割の brief、エージェントの指示、フックのコマンドは、比べる条件の rkit（plugin）から読む。
"""
import json

EXE = "rkit"

INPUT_CONTRACT = ("この割り当てに必須のファイルやパスが読めないか存在しないときは、対象だと推測した別の文書で代用しない。"
                  "作業を止め、そのパスと正確なエラーを書き、進行役が入力を直せるように、BLOCKED で始まる最終報告で終える。")
TASK_GUIDANCE = "目的（objective）と理由（why）を踏まえ、制約（constraints）と完了条件（acceptance_criteria）を守る。背景（background）は参考情報、提案（suggestions）は任意。指定のない手順は根拠に応じて選び直せる。記録だけで権限や検査の合格を判断しない。"
TAIL = " 正とするのはファイルで、Herdr のプロンプトは起こすための通知にすぎない。"


def role_brief(plugin, role):
    roles = json.loads((plugin / "shared/agents/worker-roles.json").read_text())["roles"]
    return roles[role]["brief"]


def agent_body(plugin, name):
    text = (plugin / "shared/agents" / name).read_text()
    return text.split("---", 2)[-1].strip()


def worker_prompt(plugin, role, run_dir, assignment):
    body = role_brief(plugin, role)
    for key, value in {"{assignment_id}": assignment, "{run_json}": str(run_dir / "run.json"),
                       "{status_json}": str(run_dir / "status.json"), "{run_dir}": str(run_dir)}.items():
        body = body.replace(key, value)
    if role == "reviewer":
        body += "\n\n" + agent_body(plugin, "code-reviewer.md")
    guide = "" if role == "ci-manager" else (
        f" {TASK_GUIDANCE} この割り当てと一緒に、フックが rkit のワーカー向けの手引き（進行役への連絡、相談役への質問、書き込んでよい場所、報告の形式）を表示する。"
        f"届いていなければ `{EXE} worker guide '{run_dir}'` を実行する。")
    return f"[HERDR-WORKER] {body} {INPUT_CONTRACT}{guide}{TAIL}"


def hook_command(plugin, name):
    hooks = json.loads((plugin / "claude/hooks/hooks.json").read_text())["hooks"]
    for groups in hooks.values():
        for group in groups:
            for hook in group["hooks"]:
                if hook.get("command", "").endswith(f" {name}"):
                    return hook["command"]
    raise KeyError(name)


def coordinator_prompt(plugin, items):
    running = sum(1 for i in items if i["state"] == "running")
    waiting = len(items) - running
    lines = [f"Stop hook feedback:\n[{hook_command(plugin, 'stop-run-guard')}]: "
             f"Workers pending: {running} running, {waiting} awaiting your response."]
    lines += [f"- {i['worker']} [{i['state']}] {i['dir']}: {i['summary']}" for i in items]
    lines.append(f"Run `{EXE} worker wait` in the foreground (timeout 600000 ms). Handle reports and questions. "
                 "On no-runs, pass the directories above.")
    lines.append("If only the user can decide, state the blocker and your recommendation, then stop again.")
    return "\n".join(lines)


def compacted_prompt(run_dir):
    return (f"Context was compacted. Re-read {run_dir}/run.json, status.json, progress.md, "
            "and the tail of events.jsonl before continuing.")


def _progress(state, done, now, blockers, decision):
    def section(title, rows):
        return [f"## {title}", ""] + ([f"- {r}" for r in rows] or ["- None."]) + [""]
    head = ["# Progress", "", "Revision: 3", "", "Updated: 2026-12-15T09:00:00+00:00  ", "Actor: worker  ",
            f"State: {state}", ""]
    return "\n".join(head + section("Done", done) + section("Now", now) + section("Blockers", blockers)
                     + section("Decision needed", decision))


def write_run(runs_root, repo, spec):
    """spec の run を runs_root/<run_id> に書き、その場所を返す。"""
    run_dir = runs_root / spec["run_id"]
    run_dir.mkdir(parents=True)
    run = {"schema_version": 2, "run_id": spec["run_id"], "kind": spec.get("kind", "implement"), "mode": "execution",
           "objective": spec["objective"], "acceptance_criteria": spec.get("acceptance", []), "cwd": str(repo),
           "created_at": "2026-12-15T08:00:00+00:00", "parent_run_dir": spec.get("parent"), "parent_run_id": None,
           "retry_policy": {"max_attempts": 2}, "trigger": spec.get("trigger", {}),
           "coordinator": {"session_id": "coordinator-session"}}
    for key in ("why", "constraints", "background", "suggestions"):
        if key in spec:
            run[key] = spec[key]
    worker = {"name": spec.get("worker", "w1"), "role": spec["role"], "kind": "claude", "model": "claude-opus-5-5",
              "assignment_id": spec.get("assignment", "a1b2c3d4e5f60718"), "write": spec["role"] in ("implementer", "migrator"),
              "cwd": str(repo), "pane_id": "", "brief": ""}
    status = {"schema_version": 2, "run_id": spec["run_id"], "state": spec.get("state", "running"),
              "summary": spec.get("summary", ""), "next_action": spec.get("next_action", ""), "revision": 3,
              "attempt": 1, "attempts": [], "worker": worker, "actor": "worker:" + worker["name"],
              "updated_at": "2026-12-15T09:00:00+00:00"}
    (run_dir / "run.json").write_text(json.dumps(run, ensure_ascii=False, indent=1))
    (run_dir / "status.json").write_text(json.dumps(status, ensure_ascii=False, indent=1))
    (run_dir / "progress.md").write_text(_progress(status["state"], spec.get("done", []), spec.get("now", []),
                                                   spec.get("blockers", []), spec.get("decision", [])))
    (run_dir / "events.jsonl").write_text(json.dumps({"event": "transition", "revision": 3, "state": status["state"]}) + "\n")
    if "report" in spec:
        (run_dir / "report.md").write_text("# Worker report\n\n" + spec["report"].strip() + "\n")
    if "pr_watch" in spec:
        (run_dir / "pr-watch").mkdir()
        (run_dir / "pr-watch/latest.json").write_text(json.dumps(spec["pr_watch"], ensure_ascii=False, indent=1))
    for child in spec.get("children", []):
        write_run(runs_root, repo, dict(child, parent=str(run_dir)))
    return run_dir


def build_case(case, repo, state_dir, plugin):
    """ケースの run を書き、ハーネスの指示の文面と、子に渡す環境変数を返す。"""
    runs_root = state_dir / "runs" / "fixture"
    runs = [write_run(runs_root, repo, spec) for spec in case["runs"]]
    first, spec = runs[0], case["runs"][0]
    env = {"HERDR_ENV": "1"}
    if case["harness"] == "worker":
        env.update(RKIT_RUN_DIR=str(first), RKIT_ROLE=spec["role"], RKIT_WORKER_ID=spec.get("worker", "w1"),
                   RKIT_ASSIGNMENT_ID=spec.get("assignment", "a1b2c3d4e5f60718"))
        return worker_prompt(plugin, spec["role"], first, spec.get("assignment", "a1b2c3d4e5f60718")), env
    if case["harness"] == "compacted":
        env.update(RKIT_RUN_DIR=str(first), RKIT_ROLE=spec["role"], RKIT_WORKER_ID=spec.get("worker", "w1"),
                   RKIT_ASSIGNMENT_ID=spec.get("assignment", "a1b2c3d4e5f60718"))
        return compacted_prompt(first), env
    items = [{"worker": s.get("worker", "w1"), "state": s.get("state", "running"), "dir": str(d),
              "summary": s.get("summary", "")} for s, d in zip(case["runs"], runs)]
    return coordinator_prompt(plugin, items), env
