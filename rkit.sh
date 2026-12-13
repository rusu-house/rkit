#!/bin/sh
set -eu

repo=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
config="$repo/rkit.local.json"
if [ -z "${RKIT_CONFIG:-}" ] && [ -f "$config" ]; then
    export RKIT_CONFIG="$config"
fi

# Keep free-form prompts working. Use -- to pass a command name as a prompt.
case ${1-} in
    -h|--help|-V|--version|--list-commands|setup|install|update|uninstall) ;;
    resume|config|session|worker|inbox|review|pr|layout|advisor|land) ;;
    *) set -- launch "$@" ;;
esac
bin=${RKIT_BIN:-$HOME/.local/bin/rkit}
if [ -z "${RKIT_BIN:-}" ]; then
    if [ ! -e "$bin" ]; then bin=$(command -v rkit || true); fi
    # Read Go metadata without invoking an unrelated executable of the same name.
    if [ -z "$bin" ] || ! go version -m "$bin" 2>/dev/null | (
        while read -r key value; do
            if [ "$key" = path ] && [ "$value" = rkit/cmd/rkit ]; then exit 0; fi
        done
        exit 1
    ); then
        echo "Cannot verify Rusu Kit at ${bin:-rkit}. Run ./install.sh or set RKIT_BIN to a trusted executable." >&2
        exit 1
    fi
fi
exec "$bin" "$@"
