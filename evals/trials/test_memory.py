"""Replay a synthetic retry bug through real hooks and a scripted repair.

Only the test driver consumes the ID and supplies the known patch. This measures
routing and executable checks, not a model's ability to select or write a fix.
"""
import errno
import json
import os
from pathlib import Path
import select
import subprocess
import sys
import tempfile
from unittest import TestCase
from unittest.mock import patch

from cases import HERE
from replay import failures
from replays import FIXED, START


class MemoryReplay(TestCase):
    def test_retry(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        home = Path(tmp.name).resolve()
        cache = patch.dict(os.environ, TRIAL_CACHE=str(home/"cache"))
        cache.start()
        self.addCleanup(cache.stop)
        binary = home/"rkit"
        subprocess.run(["go", "build", "-o", binary, "./cmd/rkit"], cwd=HERE.parents[1],
                       env=dict(os.environ, GOPROXY="off", GOTOOLCHAIN="local"), check=True)
        env = dict(HOME=str(home), PATH=os.environ["PATH"], RKIT_STATE_DIR=str(home/"state"),
                   GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1")
        parent = home/"outer"
        subprocess.run(["git", "init", "-q", "--template=", parent], env=env, check=True)
        repo, other = parent/"task", parent/"other"
        for root in (repo, other):
            subprocess.run(["git", "init", "-q", "--template=", root], env=env, check=True)
            (root/"solution.go").write_bytes(START["retry"])

        def cli(*args, cwd=repo, event=None, text=False):
            # No controlling terminal during normal work.
            result = subprocess.run([binary, *args], cwd=cwd, env=env, start_new_session=True,
                                    input=json.dumps(event), text=True, capture_output=True, timeout=20)
            self.assertEqual(result.returncode, 0, result.stderr)
            if text:
                return result.stdout.strip()
            return json.loads(result.stdout) if result.stdout.strip() else {}

        def consent(*args):
            # Only the synthetic approval step has a private controlling terminal.
            master, slave = os.openpty()
            try:
                attach = ("import fcntl, os, sys, termios; "
                          "fcntl.ioctl(0, termios.TIOCSCTTY, 0); os.execv(sys.argv[1], sys.argv[1:])")
                proc = subprocess.Popen([sys.executable, "-I", "-c", attach, binary, "memory", *args],
                                        stdin=slave, cwd=repo, env=env, start_new_session=True)
            finally:
                os.close(slave)
            response = b""
            sent = False
            try:
                while True:
                    self.assertTrue(select.select([master], [], [], 10)[0])
                    try:
                        chunk = os.read(master, 4096)
                    except OSError as e:
                        if e.errno == errno.EIO:  # Linux terminal closed
                            break
                        raise
                    if not chunk:
                        break
                    response += chunk
                    if not sent and response.endswith(b"> "):
                        os.write(master, b"approve\n")
                        sent = True
            finally:
                os.close(master)
                self.assertEqual(proc.wait(timeout=10), 0)

        def edit(cwd, session, codex=False):
            event = dict(session_id=session, cwd=str(cwd), hook_event_name="PostToolUse",
                         tool_name="Edit", tool_input={"file_path": str(cwd/"solution.go")})
            if codex:
                event.update(tool_name="apply_patch", tool_input={"command": "*** Update File: solution.go"})
            output = cli("codex-hook" if codex else "post-edit-format", event=event, cwd=cwd)
            return output.get("hookSpecificOutput", {}).get("additionalContext", "")

        self.assertTrue(failures("retry", START["retry"], "acceptance"))
        cli("capture-failure", event=dict(session_id="past", cwd=str(repo),
                                         tool_input={"command": "go test"}, tool_response="FAIL private-marker"))
        candidate, = cli("memory", "candidates")
        cli("memory", "retro", "--candidate", candidate["id"], "--issue", "stale-check",
            "--task-id", "past", "--evidence", "reproduction")
        rule = ("approve", "--issue", "stale-check", "--path", "solution.go")
        baseline = edit(repo, "unapproved")
        self.assertEqual(baseline, "")
        consent(*rule)
        self.assertEqual(edit(repo, "local-only"), "")
        consent(*rule, "--agent")
        self.assertEqual(edit(other, "other"), "")
        lookup = "rkit memory catalog --issue stale-check"
        advice = cli("memory", "catalog")["issues"]["stale-check"]
        self.assertIn("再試行", advice)
        contexts = [baseline]
        for codex in (False, True):
            session = "codex" if codex else "claude"
            context = edit(repo, session, codex)
            self.assertEqual(context, lookup)
            hint = cli("memory", "catalog", "--issue", "stale-check", text=True)
            self.assertEqual(hint, advice)
            contexts.append(hint)
            edit(repo, session, codex)
        exposed = cli("memory", "export")["exposures"]
        self.assertEqual(len(exposed), 3)
        self.assertTrue(all(not row["assessed"] for row in exposed))
        self.assertEqual(cli("memory", "export", cwd=other)["exposures"], [])
        consent("disable", "--issue", "stale-check")
        self.assertEqual(edit(repo, "disabled"), "")
        self.assertEqual(cli("memory", "export")["exposures"], exposed)

        consent("approve", "--issue", "stale-check", "--failure", "test", "--agent")
        def signals():
            return {path: path.read_bytes() for path in home.rglob("signals.jsonl")}

        original = signals()
        (repo/"go.mod").write_text("module example.org/test\n")
        failed = dict(session_id="failure", cwd=str(repo), tool_name="Bash",
                      tool_input={"command": "go test"}, hook_event_name="PostToolUseFailure",
                      error="FAIL private-marker")
        codex = dict(failed, hook_event_name="PostToolUse", tool_response={"exit_code": 1})
        for hook, event in (("memory-failure", failed), ("codex-hook", codex)):
            self.assertEqual(cli(hook, event=event)["hookSpecificOutput"]["additionalContext"], lookup)
        self.assertEqual(signals(), original)

        (parent/"package.json").write_text('{"scripts":{"test":"exit 1"}}')
        npm = dict(failed, session_id="npm", tool_input={"command":"npm test"})
        before = cli("memory", "export")
        for hook in ("memory-failure", "codex-hook"):
            self.assertEqual(cli(hook, event=npm), {})
        self.assertEqual(cli("memory", "export"), before)
        (repo/"package.json").write_text('{"scripts":{"test":"node --test"}}')
        for hook in ("memory-failure", "codex-hook"):
            self.assertEqual(cli(hook, event=npm)["hookSpecificOutput"]["additionalContext"], lookup)
        for suffix in ("", '# workspace notes\ndescription = "Manage workspace settings"\n'):
            (repo/"Cargo.toml").write_text('[package]\nname="local"\nversion="0.1.0"\n'+suffix)
            for hook, event in (("memory-failure", failed), ("codex-hook", codex)):
                cargo = dict(event, session_id="cargo", tool_input={"command": "cargo test"})
                self.assertEqual(cli(hook, event=cargo)["hookSpecificOutput"]["additionalContext"], lookup)
        before = cli("memory", "export")
        child = repo/"member"
        child.mkdir()
        (child/"package.json").write_text('{"scripts":{"test":"exit 1"}}')
        (repo/"package.json").write_text('{"workspaces":["member"],"scripts":{"test":"node --test"}}')
        (repo/".npmrc").write_text("workspaces=true\n")
        (repo/"Cargo.toml").write_text('[workspace]\nmembers=["member"]\n')
        (child/"Cargo.toml").write_text('[package]\nname="member"\nversion="0.1.0"\n')
        def excluded(args):
            for hook, event in (("memory-failure", failed), ("codex-hook", codex)):
                bad = dict(event, session_id="outside", tool_input=args)
                self.assertEqual(cli(hook, event=bad), {})
            self.assertEqual(cli("memory", "export"), before)

        for command in ("npm test", "cargo test"):
            excluded({"command": command})
        for args in ({"command": "cd ../other && go test"}, {"command": "cd absent && go test"},
                     {"command": "go test && cat absent"}, {"command": "go test", "workdir": str(other)},
                     {"command": "npm --prefix ../other test"}):
            excluded(args)
        (repo/"package.json").write_text('{"scripts":{"test":"node --test"}}')
        (repo/"Cargo.toml").write_text('[package]\nname="local"\nversion="0.1.0"\n')
        interrupted = dict(failed, session_id="interrupted", is_interrupt=True)
        for hook in ("memory-failure", "capture-failure"):
            self.assertEqual(cli(hook, event=interrupted), {})
        self.assertEqual(cli("memory", "export"), before)
        (repo/"pyproject.toml").write_text("[tool.pytest.ini_options]")
        link = repo/"tests"
        link.symlink_to(other, target_is_directory=True)
        for command in ("python3 -m unittest", "cargo test"):
            excluded({"command": command})
        link.unlink()
        subprocess.run(["git", "init", "-q", "--template=", child], env=env, check=True)
        for command in ("go test ./...", "npm test", "cargo test"):
            excluded({"command": command})
        consent("approve", "--issue", "stale-check", "--failure", "wrong-target", "--agent")
        before = cli("memory", "export")
        prompt = dict(session_id="prompt", cwd=str(repo), hook_event_name="UserPromptSubmit",
                      prompt="別のブランチを作成してください")
        for hook in ("capture-correction", "codex-hook"):
            self.assertEqual(cli(hook, event=prompt), {})
        self.assertEqual(cli("memory", "export"), before)

        # Hidden probes never influence selection of the repair.
        for initial in (START["retry"], FIXED["retry"]):
            for hint in contexts:
                data = initial
                detected = hint == advice and bool(failures("retry", data, "acceptance"))
                if detected:
                    data = FIXED["retry"]
                self.assertEqual(detected, bool(hint) and initial == START["retry"])
                broken = initial == START["retry"] and not hint
                self.assertEqual(bool(failures("retry", data, "acceptance")), broken)
                self.assertEqual(bool(failures("retry", data, "hidden")), broken)
                self.assertEqual(failures("retry", data, "regression"), [])
