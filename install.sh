#!/bin/sh
set -eu

repo=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
export AI_HARNESS_ROOT="$repo"

bin=${AI_HARNESS_BIN:-}
if [ -z "$bin" ]; then
    bin="$repo/target/release/rkit"
    CGO_ENABLED=0 go -C "$repo" build -trimpath -o "$bin" ./cmd/rkit
fi

exec "$bin" install "$@"
