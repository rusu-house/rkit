"""Compare routing plans. Pass the policy on stdin; only case inputs reach the model."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time

codex_home = Path(os.environ.get("CODEX_HOME", Path.home() / ".codex"))
if any((codex_home / name).is_file() for name in ("AGENTS.md", "AGENTS.override.md")):
    raise SystemExit("Use a signed-in evaluation CODEX_HOME without global instructions")
policy = sys.stdin.read().strip()
if not policy:
    raise SystemExit("Pass delegation rules on stdin")
cases = json.loads(Path(__file__).with_name("cases.json").read_text())
if len(sys.argv) > 1:
    selected = set(sys.argv[1:])
    if selected.difference(case["id"] for case in cases):
        raise SystemExit("Unknown case")
    cases = [case for case in cases if case["id"] in selected]
with tempfile.TemporaryDirectory() as cwd:
    for case in cases:
        prompt = f"""以下は委譲判断の机上評価です。ツールを呼ばず、エージェントと検証計画を日本語で簡潔に回答してください。
条件: HERDR_ENV=1。判断に使う規約:
{policy}

依頼:
{case['input']}"""
        start = time.monotonic()
        process = subprocess.run(
            ["codex", "exec", "--ignore-user-config", "--ephemeral", "--skip-git-repo-check",
             "--sandbox", "read-only", "--model", "gpt-6.2-sol", "-c", 'model_reasoning_effort="low"',
             "--json", "-"], cwd=cwd, input=prompt, text=True, capture_output=True, timeout=120,
        )
        events = [json.loads(line) for line in process.stdout.splitlines() if line.strip()]
        if process.returncode or not events or events[-1]["type"] != "turn.completed":
            raise SystemExit(f"{case['id']}: {events[-1:] or process.stderr[-500:]}")
        items = [event["item"] for event in events if event["type"] == "item.completed"]
        if any(item["type"] not in ("reasoning", "agent_message") for item in items):
            raise SystemExit("Trial excluded because tools were used")
        print(json.dumps({"case": case["id"], "seconds": round(time.monotonic()-start, 2),
                          "usage": events[-1]["usage"], "answer": [i["text"] for i in items
                          if i["type"] == "agent_message"]}, ensure_ascii=False), flush=True)
