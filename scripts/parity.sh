#!/usr/bin/env bash
# Keep the reference implementation and all of its original fixtures together.
set -euo pipefail
ref=9cdfd4e393eb92064728df67304b33b055ad6410
# Byte-for-byte fixtures describe the Go migration, including the old CLI name.
migration_ref=5ff387f3b42a5c9c74d90f7e90d736bd063c1a8c
root=$(pwd -P)
work=$(mktemp -d "${TMPDIR:-/tmp}/ai-harness-parity.XXXXXXXX")
work=$(cd "$work" && pwd -P)
reference="$work/reference"
migration="$work/migration"
cleanup() {
  if [[ -f "$reference/.git" ]]; then
    git -C "$root" worktree remove "$reference"
  fi
  rm -rf "$work"
}
trap cleanup EXIT
unset AI_HARNESS_REFERENCE AI_HARNESS_PARITY_BIN
if [[ -n "${AI_HARNESS_UPDATE_SNAPSHOTS+x}" ]]; then
  echo 'Snapshot updates are disabled during comparison.' >&2
  exit 1
fi
git worktree add --quiet --detach "$reference" "$ref"
mkdir "$migration"
git archive "$migration_ref" | tar -x -C "$migration"
# Backport just the test fixture that stages invalid UTF-8 via the git index.
git show b237144295709e4e7261083e418fc356ba63c15c:internal/check/tree_test.go > "$migration/internal/check/tree_test.go"
# Rust resolves symlinks in temporary paths, while Go preserves them.
export TMPDIR="${work%/*}"
mkdir -p target
export CARGO_TARGET_DIR="$root/target/reference"
go build -C "$migration" -tags harness_test -o "$work/go/ai-harness" ./cmd/ai-harness
(
  cd "$reference"
  tests=(cargo test --locked --no-fail-fast -p ai-harness --test cli --test snapshot --)
  if [[ -n "${FILTER:-}" ]]; then tests+=("$FILTER"); fi
  "${tests[@]}"
  AI_HARNESS_PARITY_BIN="$work/go/ai-harness" "${tests[@]}"
)
if [[ -z "${FILTER:-}" ]]; then
  (cd "$reference" && cargo build --locked -p xtask)
  AI_HARNESS_XTASK_REFERENCE="$CARGO_TARGET_DIR/debug/xtask" \
    AI_HARNESS_REFERENCE="$CARGO_TARGET_DIR/debug/ai-harness" \
    AI_HARNESS_PARITY_BIN="$work/go/ai-harness" go test -C "$migration" -count=1 ./...
  # Exercise today's CLI against real legacy data and binaries as well.
  go build -tags harness_test -o "$work/go/rkit" ./cmd/rkit
  AI_HARNESS_PARITY_BIN="$work/go/rkit" go test -count=1 ./...
  # Only the persisted formats are shared. The CLI name and help have changed.
  AI_HARNESS_REFERENCE="$CARGO_TARGET_DIR/debug/ai-harness" \
    AI_HARNESS_PARITY_BIN="$work/go/rkit" go test -count=1 ./internal/delivery ./internal/run ./internal/review
  if [[ "$(go env GOOS)" = linux ]]; then
    go build -C "$migration" -tags harness_test,test_macos_policy -o "$work/mac-policy/ai-harness" ./cmd/ai-harness
    (cd "$reference" && AI_HARNESS_PARITY_BIN="$work/mac-policy/ai-harness" \
      cargo test --locked -p ai-harness --test snapshot -- --ignored --exact \
        dispatch::worker_launch_on_macos dispatch::generated_launch_bytes_on_macos)
  fi
fi
