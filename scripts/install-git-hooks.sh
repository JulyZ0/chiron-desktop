#!/usr/bin/env sh
set -eu

root="$(git rev-parse --show-toplevel)"
cd "$root"

git config core.hooksPath .githooks
chmod +x .githooks/* 2>/dev/null || true

echo "git hooks 已安装：core.hooksPath=$(git config --get core.hooksPath)"
echo "  .githooks/pre-commit → python scripts/check_source_encoding.py"
