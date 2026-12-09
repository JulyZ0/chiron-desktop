from __future__ import annotations

import logging
import os
from typing import TYPE_CHECKING, Any, cast

import asyncpg

from app.config import settings

if TYPE_CHECKING:
    from app.db_client import UnifiedDBClient

logger = logging.getLogger(__name__)

USE_UNIFIED = os.getenv("USE_UNIFIED_DB_CLIENT", "false").lower() == "true"

_pool: asyncpg.Pool | None = None
_unified_client: UnifiedDBClient | None = None
_unified_pool_wrapper: _UnifiedPoolWrapper | None = None


def _get_unified_client() -> UnifiedDBClient | None:
    global _unified_client
    if _unified_client is None and USE_UNIFIED:
        from app.db_client import get_db_client

        _unified_client = get_db_client()
    return _unified_client


async def init_pool(dsn: str) -> asyncpg.Pool | None:
    if USE_UNIFIED:
        logger.info("Using unified DB client through Go gateway")
        return None

    global _pool
    _pool = await asyncpg.create_pool(
        dsn,
        min_size=settings.db_pool_min_size,
        max_size=settings.db_pool_max_size,
        statement_cache_size=settings.pg_statement_cache_size,
    )
    logger.info(
        "PostgreSQL connected directly (pool=%d-%d, statement_cache_size=%d)",
        settings.db_pool_min_size,
        settings.db_pool_max_size,
        settings.pg_statement_cache_size,
    )
    await _log_pool_capacity(_pool)
    return _pool


async def _log_pool_capacity(pool: asyncpg.Pool) -> None:
    own = settings.db_pool_max_size
    try:
        pg_max = await pool.fetchval("SELECT current_setting('max_connections')::int")
    except Exception as e:  # noqa: BLE001
        logger.debug("read pg max_connections failed: %s", e)
        return
    if not pg_max or not own:
        return
    instances = int(pg_max) // int(own)
    logger.info(
        "PostgreSQL pool capacity: pool_max_size=%d pg_max_connections=%d "
        "instances_supported=%d (the gateway holds its own pool against the same PG)",
        own,
        pg_max,
        instances,
    )
    if instances < 4:
        logger.warning(
            "PostgreSQL pool headroom is thin for horizontal scaling: "
            "pool_max_size=%d pg_max_connections=%d instances_supported=%d",
            own,
            pg_max,
            instances,
        )


async def close_pool() -> None:
    global _pool
    if _pool:
        await _pool.close()
        _pool = None

    if _unified_client:
        from app.db_client import close_clients

        await close_clients()


def get_pool() -> asyncpg.Pool:
    if USE_UNIFIED:
        client = _get_unified_client()
        if client is None:
            raise RuntimeError("Unified DB client not initialized")
        global _unified_pool_wrapper
        if _unified_pool_wrapper is None:
            _unified_pool_wrapper = _UnifiedPoolWrapper(client)
        return cast("asyncpg.Pool", _unified_pool_wrapper)

    if _pool is None:
        raise RuntimeError("PostgreSQL pool not initialized")
    if getattr(_pool, "_closed", False):
        raise RuntimeError("PostgreSQL pool was closed")
    return _pool


class _UnifiedPoolWrapper:

    def __init__(self, client: UnifiedDBClient):
        self._client = client

    async def fetchrow(self, query: str, *args: Any) -> _RowDict | None:
        result = await self._client.fetch_one(query, list(args))
        return _RowDict(result) if result else None

    async def fetch(self, query: str, *args: Any) -> list[_RowDict]:
        results = await self._client.fetch_all(query, list(args))
        return [_RowDict(r) for r in results]

    async def execute(self, query: str, *args: Any) -> str:
        affected = await self._client.execute(query, list(args))
        return str(affected)

    async def executemany(self, query: str, args_list: list[Any]) -> bool:
        queries = [
            query % tuple(a) if isinstance(a, tuple) else query for a in args_list
        ]
        return await self._client.batch_execute(queries)

    async def transaction(self, **kwargs: Any) -> Any:
        raise NotImplementedError("Transactions not supported in unified mode yet")


class _RowDict(dict[str, Any]):

    def __getattr__(self, key: str) -> Any:
        try:
            return self[key]
        except KeyError:
            raise AttributeError(key) from None


REQUIRED_TABLES = [
    "users",
    "sessions",
    "agents",
    "messages",
    "unified_sessions",
    "unified_messages",
    "turns",
    "tool_calls",
    "agent_runs",
    "subagent_runs",
    "pending_interactions",
    "knowledge_bases",
    "knowledge_documents",
    "media_assets",
    "uploads",
    "audit_logs",
    "usage_events",
    "project_checkpoints",
    "checkpoint_untracked",
    "session_map_workspaces",
    "session_map_nodes",
    "task_idempotency",
    "memory_summaries",
    "user_memory_entries",
    "user_memory_profile",
]


async def ensure_tables() -> bool:
    pool = get_pool()

    try:
        existing = await pool.fetch("""
            SELECT table_name
            FROM information_schema.tables
            WHERE table_schema = 'public'
        """)
        existing_names = {row["table_name"] for row in existing}

        missing = [t for t in REQUIRED_TABLES if t not in existing_names]

        if missing:
            logger.warning(
                f"Missing database tables: {', '.join(missing)}. "
                f"Please run: alembic upgrade head"
            )
            return False

        logger.info("All required database tables exist")
        return True

    except Exception as e:
        logger.error(f"Failed to check database tables: {e}")
        return False
