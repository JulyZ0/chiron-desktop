import os
import sys
from collections.abc import Callable
from logging.config import fileConfig
from pathlib import Path
from typing import Any

from alembic import context
from dotenv import load_dotenv  # noqa: F401  - 兼容既有的环境依赖，真实加载走 dsn 模块
from sqlalchemy import engine_from_config, pool

_MIGRATIONS_DIR = Path(__file__).resolve().parent
if str(_MIGRATIONS_DIR) not in sys.path:
    sys.path.insert(0, str(_MIGRATIONS_DIR))

from dsn import (  # noqa: E402  - 必须先补 sys.path
    load_env_files,
    normalize_dsn,
    password_of,
    sanitize_text,
    target_line,
)

config = context.config

if config.config_file_name is not None:
    fileConfig(config.config_file_name)

project_root = Path(__file__).parent.parent

env_candidates = [
    project_root / '.env',
    project_root / 'config' / '.env',
]
env_loaded = load_env_files(env_candidates)

if env_loaded is not None:
    print(f"[Alembic] Loaded .env from {env_loaded} (explicit environment variables win)")
else:
    print("[Alembic] Warning: .env file not found. Searched:")
    for p in env_candidates:
        print(f"  - {p}")


def get_database_url() -> tuple[str | None, str]:
    db_dsn = os.getenv("DATABASE_DSN")
    if db_dsn:
        return db_dsn, "env:DATABASE_DSN"

    fallback = config.get_main_option("sqlalchemy.url")
    if fallback:
        return fallback, "alembic.ini"

    return None, "none"


def migration_head() -> str:
    try:
        from alembic.script import ScriptDirectory

        head = ScriptDirectory.from_config(config).get_current_head()
        return str(head or "(unknown)")
    except Exception as exc:  # noqa: BLE001 - 摘要失败不该拦住迁移
        return f"(unknown: {type(exc).__name__})"


raw_url, url_source = get_database_url()
db_url = normalize_dsn(raw_url) if raw_url else None
print(target_line(db_url, migration_head(), url_source))
if db_url and raw_url and db_url != raw_url:
    print("[Alembic] DSN normalized (scheme fixed / password percent-encoded exactly once)")


target_metadata = None



def run_migrations_offline() -> None:
    url = db_url or config.get_main_option("sqlalchemy.url")
    context.configure(
        url=url,
        target_metadata=target_metadata,
        literal_binds=True,
        dialect_opts={"paramstyle": "named"},
    )

    with context.begin_transaction():
        context.run_migrations()


def run_migrations_online() -> None:
    engine_kwargs: dict[str, Any] = {"poolclass": pool.NullPool}
    if db_url:
        engine_kwargs["url"] = db_url
    connectable = engine_from_config(
        config.get_section(config.config_ini_section, {}),
        prefix="sqlalchemy.",
        **engine_kwargs,
    )

    with connectable.connect() as connection:
        connection.exec_driver_sql(
            "DO $$ BEGIN "
            "IF to_regclass('public.alembic_version') IS NULL THEN "
            "CREATE TABLE public.alembic_version ("
            "version_num varchar(255) NOT NULL, "
            "CONSTRAINT alembic_version_pkc PRIMARY KEY (version_num)); "
            "ELSE "
            "ALTER TABLE public.alembic_version ALTER COLUMN version_num TYPE varchar(255); "
            "END IF; END $$;"
        )
        connection.commit()
        context.configure(
            connection=connection,
            target_metadata=target_metadata,
            compare_type=True,
            render_as_batch=True,
            include_schemas=True,
        )

        with context.begin_transaction():
            context.run_migrations()


def _run_guarded(target: Callable[[], None]) -> None:
    try:
        target()
    except BaseException as exc:  # noqa: BLE001 - 只做脱敏，语义不变
        message = sanitize_text(
            f"{type(exc).__name__}: {exc}",
            db_url or "",
            raw_url or "",
            password_of(db_url or ""),
            password_of(raw_url or ""),
        )
        print(f"[Alembic] migration failed: {message}", file=sys.stderr)
        raise


if context.is_offline_mode():
    _run_guarded(run_migrations_offline)
else:
    _run_guarded(run_migrations_online)
