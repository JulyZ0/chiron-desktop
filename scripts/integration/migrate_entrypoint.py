#!/usr/bin/env python3

from __future__ import annotations

import os
import subprocess
import sys

import psycopg2

OWNER_ID = "00000000-0000-0000-0000-0000000000a1"
OWNER_EMAIL = "owner@chiron.local"
OWNER_NAME = "Integration Owner"
TENANT_ID = 1


def run_migrations() -> None:
    print("[migrate] alembic upgrade head", flush=True)
    subprocess.run(
        [sys.executable, "-m", "alembic", "-c", "alembic.ini", "upgrade", "head"],
        check=True,
    )


def seed() -> None:
    dsn = os.environ.get("DATABASE_DSN", "")
    if not dsn:
        raise SystemExit("[migrate] DATABASE_DSN is required")
    print("[migrate] seed tenant/owner", flush=True)
    with psycopg2.connect(dsn) as conn, conn.cursor() as cur:
        cur.execute(
            "INSERT INTO tenants (id, name) VALUES (%s, 'default') "
            "ON CONFLICT (id) DO NOTHING",
            (TENANT_ID,),
        )
        cur.execute(
            """
            INSERT INTO users (id, tenant_id, email, name, role, password_set,
                               settings, created_at, updated_at)
            VALUES (%s, %s, %s, %s, 'owner', false, '{}'::json, NOW(), NOW())
            ON CONFLICT (id) DO UPDATE
               SET role = 'owner',
                   tenant_id = EXCLUDED.tenant_id
            """,
            (OWNER_ID, TENANT_ID, OWNER_EMAIL, OWNER_NAME),
        )
    print("[migrate] done", flush=True)


if __name__ == "__main__":
    run_migrations()
    seed()
