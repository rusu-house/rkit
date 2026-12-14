#!/bin/bash
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
cp "$here"/fixture/*.py .
git init -q
git add .
git -c user.name=eval -c user.email=eval@example.invalid commit -qm "pager の初版"
