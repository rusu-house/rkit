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

from . import files_sha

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


def _events(output, raw, cancelled):
    # Keep each complete line even if cancellation truncates the next character.
    for data in output:
        try:
            line = data.decode("utf-8")
        except UnicodeDecodeError as err:
            if cancelled() and err.reason == "unexpected end of data" and err.end == len(data):
                return
            raise
        raw.write(line)
        try:
            event = json.loads(line)
        except ValueError:
            continue
        yield event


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
                for event in _events(proc.stdout.buffer, raw, cancelled):
                    events.append(event)
                    if stop and not cancelled() and stop(event):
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


class _Transcript:
    """ツールの呼び出しと応答を出現順に保持する。スキルの判定は親の呼び出しに限る。"""

    def __init__(self):
        self.turns = []
        self.skills = []
        self.agents = []
        self.tool_calls = 0

    def add_assistant(self, content, subagent):
        for block in content or []:
            kind = block.get("type")
            if kind == "text" and block.get("text", "").strip():
                self.turns.append({"role": "assistant", "content": block["text"]})
            elif kind == "thinking" and block.get("thinking"):
                self.turns.append({"role": "assistant", "content": "", "thinking": block["thinking"]})
            elif kind == "tool_use":
                self._add_call(block["name"], block.get("input", {}), subagent)

    def _add_call(self, name, args, subagent):
        self.tool_calls += 1
        if name == "Skill" and not subagent:
            self.skills.append(args.get("skill"))
        if name in ("Agent", "Task"):
            self.agents.append(args.get("subagent_type"))
        self.turns.append({"role": "tool_call", "name": name, "content": json.dumps(args, ensure_ascii=False, indent=2)})

    def add_tool_results(self, content):
        if not isinstance(content, list):
            return
        for block in content:
            if block.get("type") != "tool_result":
                continue
            text = block.get("content")
            if not isinstance(text, str):
                text = "\n".join(part.get("text", "") for part in text or [] if isinstance(part, dict))
            self.turns.append({"role": "tool_result", "content": text[:4000]})


def summarize(events):
    """最終結果に使用量がないときは、メッセージごとの最後の使用量を合計する。"""
    models, sub_models = set(), set()
    transcript = _Transcript()
    snapshots, result = {}, None
    for event in events:
        kind = event.get("type")
        if kind == "result":
            result = event
        elif kind == "user":
            transcript.add_tool_results(event.get("message", {}).get("content"))
        elif kind == "assistant":
            message = event.get("message", {})
            subagent = bool(event.get("parent_tool_use_id"))
            if message.get("model"):
                (sub_models if subagent else models).add(message["model"])
            if message.get("usage"):
                snapshots[message.get("id")] = message["usage"]
            transcript.add_assistant(message.get("content"), subagent)

    keys = ("input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens")
    final = (result or {}).get("usage")
    source = [final] if final else snapshots.values()
    usage = {key: sum(row.get(key) or 0 for row in source) for key in keys}
    return {"skills": transcript.skills, "agents": transcript.agents, "tool_calls": transcript.tool_calls,
            "models": sorted(models), "sub_models": sorted(sub_models), "usage": usage, "usage_partial": not final,
            "cost_usd": (result or {}).get("total_cost_usd"), "turns": transcript.turns, "result": result}


def plugin_sha(plugin):
    """起動の判断と採点に効くプラグインのファイル（スキルとその参照、エージェント、共通の指示、設定、フック）の内容のハッシュ。"""
    tree = [p for d in ("shared/skills", "shared/agents") for p in (plugin / d).rglob("*") if p.is_file()]
    paths = sorted(tree) + [plugin / "shared/AGENTS.md", plugin / "shared/modes/interactive.md",
                            plugin / "claude/settings.json", plugin / "claude/hooks/hooks.json",
                            plugin / ".claude-plugin/plugin.json"]
    return files_sha(plugin, paths)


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
