"""評価の子を、利用者の環境（Herdr、GitHub、Git の設定とフック、rkit の状態）から切り離す。"""
import os
from pathlib import Path

SCRUB_PREFIXES = ("CLAUDECODE", "CLAUDE_CODE_", "CLAUDE_PID", "CLAUDE_EFFORT", "HERDR_", "RKIT_", "GIT_", "GH_", "GITHUB_")
KEEP_PREFIXES = ("CLAUDE_CODE_USE_", "CLAUDE_CODE_SKIP_")
KEEP_NAMES = {"CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_API_KEY_HELPER_TTL_MS"}
STUBBED = ("herdr", "gh")
AUTHOR = {"name": "Fixture", "email": "fixture@example.invalid"}


def child_env(work):
    work = Path(work)
    env = {k: v for k, v in os.environ.items()
           if not k.startswith(SCRUB_PREFIXES) or k in KEEP_NAMES or k.startswith(KEEP_PREFIXES)}
    env.update(CLAUDE_CODE_DISABLE_AUTO_MEMORY="1", RKIT_STATE_DIR=str(work / "rkit-state"), GOTOOLCHAIN="local",
               PATH=f"{stub_bin(work)}{os.pathsep}{env.get('PATH', '')}",
               HERDR_SOCKET_PATH=str(work / "herdr" / "none.sock"), GH_CONFIG_DIR=str(work / "gh-config"),
               GIT_CONFIG_GLOBAL=str(git_config(work)), GIT_CONFIG_NOSYSTEM="1")
    return env


def git_config(work):
    path = Path(work) / "gitconfig"
    path.write_text(f"[user]\n\tname = {AUTHOR['name']}\n\temail = {AUTHOR['email']}\n")
    return path


def stub_bin(work):
    """呼び出しを <名前>-calls.log に記録して失敗するだけの herdr と gh を置いた場所。"""
    work = Path(work)
    bin_dir = work / "bin"
    bin_dir.mkdir(exist_ok=True)
    for name in STUBBED:
        stub = bin_dir / name
        stub.write_text(f'#!/bin/sh\nprintf "%s\\n" "$*" >> "{work / (name + "-calls.log")}"\n'
                        f'echo "{name}: この評価の中では外部に接続できない" >&2\nexit 1\n')
        stub.chmod(0o755)
    return bin_dir
