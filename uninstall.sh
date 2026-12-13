#!/bin/sh
set -eu

repo=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
exec "$repo/rkit.sh" uninstall "$@"
