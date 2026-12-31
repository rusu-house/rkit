"""Exercise the native binary with a pseudo-terminal and the smoke test's fake CLI."""

import os
import pty
import select
import subprocess
import sys
import termios
import time


def wait_for(fd, text):
    data = b""
    deadline = time.monotonic() + 10
    while text.encode() not in data:
        if time.monotonic() > deadline:
            raise RuntimeError(f"terminal did not show {text!r}")
        if select.select([fd], [], [], 0.1)[0]:
            data += os.read(fd, 65536)
    return data


def check(launch):
    master, slave = pty.openpty()
    try:
        before = termios.tcgetattr(slave)
        env = {"HOME": os.environ["HOME"], "PATH": sys.argv[2]}
        with subprocess.Popen(
            [sys.argv[1]], cwd=env["HOME"], env=env,
            stdin=slave, stdout=slave, stderr=slave,
        ) as proc:
            try:
                wait_for(master, "Claude Code を起動")
                if launch:
                    os.write(master, b"\r")
                    wait_for(master, "fake agent")
                else:
                    os.write(master, b"\x1b[C")
                    wait_for(master, "ディレクトリに戻る")
                    os.write(master, b"\x1b[D\x1b[A")
                    wait_for(master, "Claude Code を起動")
                    os.write(master, b"q")
                    wait_for(master, "変更はありません")
                if proc.wait(timeout=10) != 0:
                    raise RuntimeError("terminal command failed")
            finally:
                if proc.poll() is None:
                    proc.kill()
        # Darwin can set PENDIN while returning to canonical input.
        mask = termios.ECHO | termios.ICANON | termios.ISIG
        if (termios.tcgetattr(slave)[3] ^ before[3]) & mask:
            raise RuntimeError("terminal settings changed")
    finally:
        os.close(master)
        os.close(slave)


check(launch=False)
check(launch=True)
