#!/usr/bin/env bash
# Build under the release filenames, without installing or publishing anything.
set -euo pipefail

work=$(mktemp -d "${TMPDIR:-/tmp}/harness-go.XXXXXX")
trap 'rm -rf "$work"' EXIT
assets="$work/native"
mkdir "$assets"

native=$(go env GOOS)/$(go env GOARCH)
case "$native" in
  linux/amd64|linux/arm64|darwin/amd64|darwin/arm64) ;;
  *) echo "unsupported host: $native" >&2; exit 1 ;;
esac
version=$(python3 -c 'import json; print(json.load(open(".claude-plugin/plugin.json"))["version"])')
repo=${AI_HARNESS_RELEASE_REPO:-}
if [[ -n "$repo" && ! "$repo" =~ ^[a-zA-Z0-9_-]+/[a-zA-Z0-9._-]+$ ]]; then
  echo 'invalid release repository' >&2
  exit 1
fi
for os in linux darwin; do
  for arch in amd64 arm64; do
    # CI builds one native asset per runner. Local checks cover all targets.
    if [[ -n "${1:-}" && "$os/$arch" != "$native" ]]; then continue; fi
    host=$os
    cpu=x86_64
    if [[ "$os" == darwin ]]; then host=macos; fi
    if [[ "$arch" == arm64 ]]; then cpu=aarch64; fi
    out="$assets/rkit-$host-$cpu"
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath \
      -ldflags="-s -w -X ai-harness.ReleaseRepo=$repo" -o "$out" ./cmd/rkit
    go version -m "$out" > "$work/build"
    grep -Fq "GOARCH=$arch" "$work/build"
    grep -Fq "GOOS=$os" "$work/build"
    grep -Fq "CGO_ENABLED=0" "$work/build"
    LC_ALL=C grep -Faq "\"version\": \"$version\"" "$out"
    for dir in "$HOME" "$(pwd -P)" "$(go env GOROOT)" "$(go env GOCACHE)"; do
      if [[ -n "$dir" ]] && LC_ALL=C grep -Faq -- "$dir/" "$out"; then
        echo 'Release binary contains a build host path' >&2
        exit 1
      fi
    done
    if [[ "$os/$arch" == "$native" ]]; then
      bash scripts/native-smoke.sh "$out" "$work" "$version"
    fi
    shasum -a 256 "$out" | cut -d " " -f 1 > "$out.sha256"
  done
done
if [[ -z "${1:-}" ]]; then
  python3 scripts/formula.py "$assets" "${repo:-example/rkit}" "v$version" > "$work/rkit.rb"
  # Exercise failure paths without publishing or using the network.
  if python3 scripts/formula.py "$assets" example/rkit "v$version.1" 2>/dev/null; then exit 1; fi
  printf 'wrong' > "$assets/rkit-linux-x86_64.sha256"
  if python3 scripts/formula.py "$assets" example/rkit "v$version" 2>/dev/null; then exit 1; fi
fi
if [[ -n "${1:-}" ]]; then
  mkdir -p "$1"
  cp "$assets"/rkit-* "$1/"
fi
echo "release-check: OK ($native)"
