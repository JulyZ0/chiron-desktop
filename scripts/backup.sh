#!/usr/bin/env bash
set -euo pipefail

DEST="${1:-}"
if [[ -z "$DEST" ]]; then
  echo "usage: $0 <backup-dir>" >&2
  exit 2
fi
if [[ -z "${POSTGRES_DSN:-}" ]]; then
  echo "POSTGRES_DSN is required" >&2
  exit 2
fi

DATA_DIR="${CHIRON_DATA_DIR:-${STORAGE_ROOT:-}}"
PG_DUMP_BIN="${PG_DUMP_BIN:-pg_dump}"
mkdir -p "$DEST"
chmod 700 "$DEST"

echo "==> pg_dump -> $DEST/db.dump"
"$PG_DUMP_BIN" --format=custom --no-owner --no-privileges \
  --file="$DEST/db.dump" "$POSTGRES_DSN"

if [[ -n "$DATA_DIR" && -d "$DATA_DIR" ]]; then
  echo "==> volumes <- $DATA_DIR"
  ( cd "$DATA_DIR" && tar --exclude='local/pgdata' --exclude='local/redis' \
      -czf "$DEST/volumes.tgz" . )
else
  echo "WARN: CHIRON_DATA_DIR/STORAGE_ROOT 未设置或不存在，跳过卷备份" >&2
fi

{
  echo "created_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "host=$(hostname)"
  echo "postgres_dsn_scheme=${POSTGRES_DSN%%://*}"
  echo "data_dir=$DATA_DIR"
  echo "git=$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
  echo "note=APP_SECRET/KMS_KEK_KEYS are NOT included; escrow them separately"
} > "$DEST/manifest.txt"

( cd "$DEST" && sha256sum db.dump volumes.tgz manifest.txt > SHA256SUMS 2>/dev/null || \
  shasum -a 256 db.dump volumes.tgz manifest.txt > SHA256SUMS )

echo "==> done: $DEST"
echo "    恢复见 docs/ops-runbook.md（先演练，再上线）"
