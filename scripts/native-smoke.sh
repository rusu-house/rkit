#!/usr/bin/env bash
set -euo pipefail
binary=$1
work=$(cd "$2" && pwd -P)
version=$3
export HOME="$work/home"
mkdir -p "$HOME" "$work/bin"
unset HERDR_ENV HERDR_PANE_ID HERDR_SOCKET_PATH CODEX_HOME CLAUDE_HOME CLAUDE_CONFIG_DIR XDG_CONFIG_HOME XDG_DATA_HOME XDG_STATE_HOME RKIT_CONFIG RKIT_ROOT RKIT_STATE_DIR RKIT_SKILLS_DIR
# No package managers or real agent accounts in the test environment.
printf '%s\n' '#!/bin/sh' 'echo "fake agent $*"' > "$work/bin/claude"
chmod +x "$work/bin/claude"
run() { PATH="$work/bin" "$binary" "$@"; }
run --help >/dev/null
test "$(run --version)" = "rkit $version"
for agent in claude codex mixed; do
  run setup --config "examples/$agent.json" --dry-run >/dev/null
done
test -z "$(ls -A "$HOME")"
run setup --config examples/claude.json >/dev/null
binary="$HOME/.local/bin/rkit"
run setup >/dev/null
test "$(run --version)" = "rkit $version"
run | grep -q '^fake agent'
python3 scripts/terminal-smoke.py "$binary" "$work/bin"
run uninstall >/dev/null
