#!/usr/bin/env bash

set -u

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
LIB="$HERE/verify_after_build_lib.py"

if [ ! -f "$LIB" ]; then
  echo "verify-after-build: 缺少 $LIB（脚本被搬运时只拷了壳？）" >&2
  exit 2
fi

PY_BIN=""
PY_PREFIX=()
if [ -n "${CHIRON_VERIFY_PYTHON:-}" ] && "$CHIRON_VERIFY_PYTHON" -c "" >/dev/null 2>&1; then
  PY_BIN="$CHIRON_VERIFY_PYTHON"
else
  for cand in python3 python; do
    if command -v "$cand" >/dev/null 2>&1 && "$cand" -c "" >/dev/null 2>&1; then
      PY_BIN="$cand"
      break
    fi
  done
fi
if [ -z "$PY_BIN" ] && command -v py >/dev/null 2>&1 && py -3 -c "" >/dev/null 2>&1; then
  PY_BIN="py"
  PY_PREFIX=(-3)
fi

if [ -z "$PY_BIN" ]; then
  echo "verify-after-build: 找不到可用的 Python 3（可用 CHIRON_VERIFY_PYTHON 指定解释器路径）" >&2
  exit 2
fi

export PYTHONUTF8=1
export PYTHONIOENCODING=utf-8

exec "$PY_BIN" "${PY_PREFIX[@]}" "$LIB" "$@"
