#!/usr/bin/env bash
set -euo pipefail

FRONTEND_ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd -- "$FRONTEND_ROOT"

exec pnpm exec vue-tsc -b --force --noEmit
