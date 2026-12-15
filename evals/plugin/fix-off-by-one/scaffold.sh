#!/bin/bash
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
cp -R "$here"/fixture/. .
git init -q
git add .
git -c user.name=eval -c user.email=eval@example.invalid commit -qm "初版"
