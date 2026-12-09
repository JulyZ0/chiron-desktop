#!/bin/sh
set -eu

PROJECT_ROOT="/srv/chiron/projects/demo"

mkdir -p "$PROJECT_ROOT" /srv/chiron/checkpoints

if [ ! -f "$PROJECT_ROOT/README.md" ]; then
  printf 'integration fixture: the codeword is ORANGE-COMPASS\n' >"$PROJECT_ROOT/README.md"
fi

if [ ! -d "$PROJECT_ROOT/.git" ]; then
  git init -q "$PROJECT_ROOT"
  git -C "$PROJECT_ROOT" -c user.email=integration@chiron.local -c user.name=integration add -A
  git -C "$PROJECT_ROOT" -c user.email=integration@chiron.local -c user.name=integration \
    commit -qm "integration fixture: initial commit"
fi

exec /app/chiron
