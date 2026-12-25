"""rkit をプラグインとして読み込んだ claude -p を起動し、stream-json のイベントを読む。"""
import hashlib
import json
import os
import shlex
import signal
import subprocess
import threading
import time
from pathlib import Path

RUNNING = set()
STOPPED = threading.Event()
_running = threading.Lock()
TOOLS = ["Bash", "Read", "Edit", "Write", "Glob", "Grep", "Skill", "Agent", "TodoWrite"]
ALIASES = ("opus", "sonnet", "haiku", "fable")


def model_prefix(model):
    return next((f"claude-{alias}" for alias in ALIASES if model.startswith(alias)), model)


def settings_file(plugin, work):
    base = json.loads((plugin / "claude" / "settings.json").read_text())
    base.pop("statusLine", None)
    home = Path.home()
    base["claudeMdExcludes"] = [str(home / ".claude/CLAUDE.md"), str(home / ".claude/CLAUDE.local.md"),
                                str(home / ".claude/AGENTS.md"), str(home / ".claude/rules/**")]
    path = work / "settings.json"
    path.write_text(json.dumps(base, ensure_ascii=False, indent=1))
    return path


def instructions_file(plugin, work):
    path = work / "instructions.md"
    path.write_text((plugin / "shared/AGENTS.md").read_text() + "\n" + (plugin / "shared/modes/interactive.md").read_text())
    return path


def mcp_file(servers, work):
    path = work / "mcp.json"
    path.write_text(json.dumps({"mcpServers": servers}))
    return path


def command(plugin, work, model, max_turns, tools, mcp=None):
    cmd = ["claude", "-p", "--model", model, "--output-format", "stream-json", "--verbose",
           "--setting-sources", "project", "--strict-mcp-config", "--no-session-persistence",
           "--permission-mode", "acceptEdits", "--max-turns", str(max_turns),
           "--settings", str(settings_file(plugin, work)), "--plugin-dir", str(plugin),
           "--append-system-prompt-file", str(instructions_file(plugin, work))]
    if mcp:
        cmd += ["--mcp-config", str(mcp_file(mcp, work))]
    return cmd + ["--allowedTools", *tools, *(f"mcp__{name}" for name in mcp or {})]


def _signal_group(proc, sig):
    try:
        os.killpg(proc.pid, sig)
    except ProcessLookupError:
        pass
    except PermissionError:
        # macOS can return EPERM when only an exited child is left in the group.
        if proc.poll() is None:
            raise


def _write_prompt(proc, prompt, cancelled):
    try:
        with proc.stdin:
            proc.stdin.write(prompt)
    except BrokenPipeError:
        if not cancelled():
            raise


def launch(cmd, prompt, cwd, env, work, timeout, stop=None):
    """claude を動かし、(イベント列, stop で打ち切った時刻, 所要秒, 制限時間で止めたか) を返す。"""
    events, stopped_at = [], None
    start = time.monotonic()
    with open(work / "stream.jsonl", "w", encoding="utf-8") as raw, open(work / "stderr.txt", "w") as err:
        with _running:
            if STOPPED.is_set():
                return events, None, time.monotonic() - start, False
            proc = subprocess.Popen(cmd, cwd=cwd, env=env, encoding="utf-8", stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                    stderr=err, start_new_session=True)
            RUNNING.add(proc)
        killed = threading.Event()

        def cancelled():
            return killed.is_set() or STOPPED.is_set()

        def kill():
            with _running:
                killed.set()
                _signal_group(proc, signal.SIGKILL)

        killer = threading.Timer(timeout, kill)
        with proc:
            try:
                killer.start()
                _write_prompt(proc, prompt, cancelled)
                # Decode one line at a time so a truncated last character cannot
                # hide a complete event earlier in the same read.
                for data in proc.stdout.buffer:
                    try:
                        line = data.decode("utf-8")
                    except UnicodeDecodeError as err_decode:
                        if cancelled() and err_decode.reason == "unexpected end of data" and err_decode.end == len(data):
                            break
                        raise
                    raw.write(line)
                    try:
                        ev = json.loads(line)
                    except ValueError:
                        continue
                    events.append(ev)
                    if stop and not cancelled() and stop(ev):
                        with _running:
                            if cancelled():
                                continue
                            stopped_at = time.monotonic() - start
                            _signal_group(proc, signal.SIGTERM)
                        break
                proc.wait(timeout=30)
            finally:
                killer.cancel()
                if killer.ident is not None:
                    killer.join()
                with _running:
                    RUNNING.discard(proc)
                if proc.returncode is None:
                    _signal_group(proc, signal.SIGKILL)
    return events, stopped_at, time.monotonic() - start, killed.is_set() and stopped_at is None


def stop_all():
    """動いている claude をすべて止め、これから起動するものもすぐ止める。中断したときに使う。"""
    with _running:
        STOPPED.set()
        for proc in RUNNING:
            _signal_group(proc, signal.SIGKILL)


def summarize(events):
    """使ったツール、呼ばれたスキル、モデル、使用量、トランスクリプトをまとめる。

    スキルとモデルはメインのエージェントの分だけを数え、サブエージェントのモデルは sub_models に分ける。
    """
    skills, agents, tools, models, sub_models, seen = [], [], 0, set(), set(), {}
    turns, result = [], None
    for ev in events:
        kind = ev.get("type")
        if kind == "result":
            result = ev
        if kind == "assistant":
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
        if kind == "user":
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
            "sub_models": sorted(sub_models), "usage": usage, "usage_partial": not (result and result.get("usage")),
            "cost_usd": (result or {}).get("total_cost_usd"), "turns": turns, "result": result}


def plugin_sha(plugin):
    """起動の判断と採点に効くプラグインのファイル（スキルとその参照、エージェント、共通の指示、設定、フック）の内容のハッシュ。"""
    tree = [p for d in ("shared/skills", "shared/agents") for p in (plugin / d).rglob("*") if p.is_file()]
    paths = sorted(tree) + [plugin / "shared/AGENTS.md", plugin / "shared/modes/interactive.md",
                            plugin / "claude/settings.json", plugin / "claude/hooks/hooks.json",
                            plugin / ".claude-plugin/plugin.json"]
    h = hashlib.sha256()
    for p in paths:
        h.update(str(p.relative_to(plugin)).encode() + b"\0" + p.read_bytes() + b"\0")
    return h.hexdigest()


def hook_binary_sha(plugin):
    """フックが呼ぶ rkit の実行ファイルの内容のハッシュ。無ければ None。"""
    hooks = json.loads((plugin / "claude/hooks/hooks.json").read_text())["hooks"]
    command = next(h["command"] for groups in hooks.values() for g in groups for h in g["hooks"] if h.get("command"))
    path = Path(os.path.expandvars(shlex.split(command)[0]))
    return hashlib.sha256(path.read_bytes()).hexdigest() if path.exists() else None


def version():
    try:
        return subprocess.run(["claude", "--version"], capture_output=True, text=True, timeout=30).stdout.strip()
    except (OSError, subprocess.TimeoutExpired):
        return None
