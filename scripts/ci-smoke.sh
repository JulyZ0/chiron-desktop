#!/usr/bin/env bash

set -u

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT" || exit 1

FAST=0
INTEGRATION=0
RELEASE=0
for arg in "$@"; do
  case "$arg" in
    --fast) FAST=1 ;;
    --integration) INTEGRATION=1 ;;
    --release) RELEASE=1 ;;
    -h | --help)
      awk 'NR > 1 && /^set -/{exit} NR > 1' "$0"
      exit 0
      ;;
    *)
      echo "未知参数：$arg（可用：--fast --integration --release）" >&2
      exit 2
      ;;
  esac
done

if [ "$RELEASE" = "1" ] && [ "$FAST" = "1" ]; then
  echo "--release 与 --fast 互斥：发布门禁不接受跳过前端全量" >&2
  exit 2
fi

SKIP="${CHIRON_SMOKE_SKIP:-}"
skipped() {
  case ",$SKIP," in *",$1,"*) return 0 ;; *) return 1 ;; esac
}

OUT="${CHIRON_SMOKE_ARTIFACTS:-$ROOT/.artifacts/ci-smoke}"
mkdir -p "$OUT" 2>/dev/null || true
rm -f "$OUT"/*.result 2>/dev/null || true
COMMIT="$(git rev-parse HEAD 2>/dev/null || echo unknown)"
DIRTY=0
if ! git diff --quiet 2>/dev/null || ! git diff --cached --quiet 2>/dev/null; then
  DIRTY=1
fi

record_result() {
  local slug="$1" status="$2" rc="$3" secs="$4" file
  file="$OUT/$slug.result"
  {
    echo "stage=$slug"
    echo "status=$status"
    echo "exit=$rc"
    echo "duration_s=$secs"
    echo "commit=$COMMIT"
    echo "dirty=$DIRTY"
    echo "finished_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  } >"$file" 2>/dev/null || true
}

PASS=0
FAIL=0
SKIPPED=0
FAILED_NAMES=""

stage() {
  local slug="$1"
  local name="$2"
  local fn="$3"
  local start rc secs
  start=$(date +%s)
  echo ""
  echo "── $name"
  "$fn"
  rc=$?
  secs=$(( $(date +%s) - start ))
  if [ "$rc" -eq 0 ]; then
    echo "   ✔ $name（${secs}s）"
    PASS=$((PASS + 1))
    record_result "$slug" pass 0 "$secs"
  elif [ "$rc" -eq 2 ]; then
    echo "   ↷ $name：环境不具备，跳过"
    SKIPPED=$((SKIPPED + 1))
    record_result "$slug" skip "$rc" "$secs"
  else
    echo "   ✘ $name"
    FAIL=$((FAIL + 1))
    FAILED_NAMES="$FAILED_NAMES $name"
    record_result "$slug" fail "$rc" "$secs"
  fi
}

skip_stage() {
  echo ""
  echo "── $2"
  echo "   ↷ 跳过：$3"
  SKIPPED=$((SKIPPED + 1))
  record_result "$1" skip 0 0
}

stage_go() {
  go build -mod=mod ./... &&
    go test -mod=mod ./internal/... ./config/... ./cmd/... -count=1 -skip 'Live|Diag'
}

stage_vendor() {
  if [ -f vendor/modules.txt ]; then
    go build -mod=vendor ./...
  else
    echo "   （无 vendor/modules.txt：仓库 vendor/ 只有参考源码，跳过一致性检查）"
    return 0
  fi
}

stage_schema() {
  python scripts/check_migration_head.py
}

stage_python() {
  if ! python -c "import pytest" >/dev/null 2>&1; then
    echo "   ↷ python 环境缺 pytest：先 pip install -r python-engine/requirements-dev.txt"
    return 2
  fi

  local targets="tests"
  local os_name
  os_name="$(uname -s 2>/dev/null || echo unknown)"
  if [ -n "${CI:-}" ] || [ "${CHIRON_SMOKE_PY_FULL:-0}" = "1" ]; then
    echo "   （CI / CHIRON_SMOKE_PY_FULL=1：全量单测）"
  else
    case "$os_name" in
      MINGW* | MSYS* | CYGWIN*)
        targets="tests/api tests/test_engine.py tests/test_modes.py tests/test_guards.py"
        echo "   （Windows 本机：跑稳定子集；全量请设 CHIRON_SMOKE_PY_FULL=1，结果以 CI 为准）"
        ;;
    esac
  fi

  local tmp="${TMPDIR:-/tmp}/chiron-ci-smoke-pytest"
  mkdir -p "$tmp" || true
  (
    cd python-engine || exit 1
    JWT_SECRET="${JWT_SECRET:-ci-python-jwt-secret-0123456789abcdef}" \
      APP_SECRET="${APP_SECRET:-ci-python-app-secret-0123456789abcdef}" \
      TEMP="$tmp" TMP="$tmp" \
      python -m pytest $targets -q \
      -m "not live and not integration and not network" \
      --ignore-glob="tests/test_chiron_client_sdk*.py"
  )
}

stage_frontend_static() {
  node --test frontend-vue/electron/__tests__/packaging.test.cjs
}

stage_frontend_full() {
  (
    cd frontend-vue || exit 1
    if [ ! -d node_modules ]; then
      echo "   ✘ frontend-vue/node_modules 不存在：先 pnpm install --frozen-lockfile" >&2
      exit 1
    fi
    npm run check:ui || exit 1

    node --test scripts/ci-typecheck.test.cjs || exit 1
    bash scripts/ci-typecheck.sh || exit 1

    npx vitest run src || exit 1
    npx vite build
  )
}

stage_integration() {
  bash scripts/integration/run.sh
  local rc=$?
  if [ "$rc" -eq 77 ]; then
    return 2
  fi
  return "$rc"
}

stage_release_ready() {
  bash "$ROOT/scripts/check-release-ready.sh"
}

DIRTY_NOTE=""
if [ "$DIRTY" = "1" ]; then DIRTY_NOTE="，工作树已脏"; fi
echo "ci-smoke：root=$ROOT fast=$FAST integration=$INTEGRATION release=$RELEASE"
echo "         结论落盘：${OUT#"$ROOT"/}（commit ${COMMIT:0:12}${DIRTY_NOTE}）"

if skipped go; then
  skip_stage go "go（build + 单测）" "CHIRON_SMOKE_SKIP 指定"
else
  stage go "go（build + 单测，排除 live/diag）" stage_go
  stage go-vendor "go vendor 一致性" stage_vendor
fi

stage schema "schema（迁移单 head）" stage_schema

if skipped python; then
  skip_stage python "engine（pytest 单测）" "CHIRON_SMOKE_SKIP 指定"
else
  stage python "engine（pytest 单测）" stage_python
fi

if skipped frontend; then
  skip_stage frontend "frontend" "CHIRON_SMOKE_SKIP 指定"
else
  stage frontend-static "frontend 打包静态冒烟" stage_frontend_static
  if [ "$FAST" = "1" ]; then
    skip_stage frontend-full "frontend 全量（check:ui / vue-tsc / vitest / vite build）" "--fast"
  else
    stage frontend-full "frontend 全量（check:ui / vue-tsc / vitest / vite build）" stage_frontend_full
  fi
fi

if [ "$INTEGRATION" = "1" ]; then
  if skipped integration; then
    skip_stage integration "integration（真机 compose 链路）" "CHIRON_SMOKE_SKIP 指定"
  else
    stage integration "integration（真机 compose 链路）" stage_integration
  fi
else
  skip_stage integration "integration（真机 compose 链路）" "默认跳过；加 --integration 开启"
fi

if [ "$RELEASE" = "1" ]; then
  stage release-ready "release-ready（发布就绪自检）" stage_release_ready
fi

echo ""
echo "ci-smoke：pass=$PASS fail=$FAIL skip=$SKIPPED${FAILED_NAMES:+  失败环节:$FAILED_NAMES}"
[ "$FAIL" -eq 0 ]
