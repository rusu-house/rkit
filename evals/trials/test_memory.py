"""Replay a synthetic retry bug through the learning commands and a scripted repair.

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
        repo = parent/"task"
        subprocess.run(["git", "init", "-q", "--template=", repo], env=env, check=True)
        (repo/"solution.go").write_bytes(START["retry"])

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

        self.assertTrue(failures("retry", START["retry"], "acceptance"))
        failed = dict(session_id="past", cwd=str(repo), tool_input={"command": "go test"},
                      tool_response="FAIL private-marker")
        self.assertEqual(cli("capture-failure", event=dict(failed, is_interrupt=True)), {})
        cli("capture-failure", event=failed)
        candidate, = cli("memory", "candidates")
        cli("memory", "retro", "--candidate", candidate["id"], "--issue", "stale-check",
            "--task-id", "past", "--evidence", "reproduction")
        consent("approve", "--issue", "stale-check", "--path", "solution.go")
        advice = cli("memory", "catalog")["issues"]["stale-check"]
        self.assertIn("再試行", advice)
        self.assertEqual(cli("memory", "catalog", "--issue", "stale-check", text=True), advice)
        contexts = ["", advice]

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
