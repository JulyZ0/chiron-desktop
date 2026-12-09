from __future__ import annotations

import builtins
import json
import logging
import uuid
from datetime import UTC, datetime
from typing import Any, NamedTuple

from app.memory.layers import MemoryEntry

logger = logging.getLogger(__name__)

_COLUMNS = (
    "id, tenant_id, user_id, slot, item_key, item_value, confidence, source, "
    "embedding, access_count, last_accessed_at, status, created_at, updated_at, project"
)

_EVICTION_COLUMNS = "id, confidence, source, last_accessed_at"


class EvictionRow(NamedTuple):

    id: str
    confidence: int
    source: Any
    last_accessed_at: Any


class UpsertResult(NamedTuple):

    entry: MemoryEntry
    inserted: bool
    protected: bool


def _to_jsonb(value: Any) -> Any:
    if value is None:
        return None
    return json.dumps(value, ensure_ascii=False)


def _from_jsonb(value: Any) -> Any:
    if isinstance(value, str):
        try:
            return json.loads(value)
        except (json.JSONDecodeError, TypeError):
            return value
    return value


def _row_to_entry(row: Any) -> MemoryEntry:
    emb_raw = row["embedding"]
    embedding: list[float] | None = None
    if emb_raw is not None:
        if isinstance(emb_raw, str):
            try:
                emb_raw = json.loads(emb_raw)
            except (json.JSONDecodeError, TypeError):
                emb_raw = None
        if isinstance(emb_raw, (list, tuple)):
            embedding = [float(x) for x in emb_raw] or None
    return MemoryEntry(
        id=row["id"],
        tenant_id=row["tenant_id"],
        user_id=row["user_id"],
        slot=row["slot"],
        item_key=row["item_key"],
        item_value=_from_jsonb(row["item_value"]),
        confidence=int(row["confidence"]),
        source=row["source"],
        embedding=embedding,
        access_count=int(row["access_count"]),
        last_accessed_at=row["last_accessed_at"],
        status=row["status"],
        created_at=row["created_at"],
        updated_at=row["updated_at"],
        project=str(row["project"] or ""),
    )


class ProfileStore:

    def __init__(self, pool: Any) -> None:
        self._pool = pool


    async def list(
        self,
        tenant_id: int,
        user_id: str,
        include_archived: bool = False,
        slot: str | None = None,
        project: str = "",
        include_global: bool = False,
    ) -> list[MemoryEntry]:
        scope_sql = "(project=$3 OR project='')" if include_global and project else "project=$3"
        sql = (
            f"SELECT {_COLUMNS} FROM user_memory_entries "
            f"WHERE tenant_id=$1 AND user_id=$2 AND {scope_sql}"
        )
        params: list[Any] = [tenant_id, user_id, project]
        sql += " AND status <> 'deleted'"
        if not include_archived:
            sql += " AND status='active'"
        if slot:
            sql += " AND slot=$4"
            params.append(slot)
        sql += " ORDER BY slot, updated_at DESC"
        rows = await self._pool.fetch(sql, *params)
        return [_row_to_entry(r) for r in rows]

    async def list_evictable(
        self, tenant_id: int, user_id: str, project: str = ""
    ) -> builtins.list[EvictionRow]:
        rows = await self._pool.fetch(
            f"SELECT {_EVICTION_COLUMNS} FROM user_memory_entries "
            "WHERE tenant_id=$1 AND user_id=$2 AND project=$3 AND status='active' "
            "ORDER BY slot, updated_at DESC",
            tenant_id,
            user_id,
            project,
        )
        return [
            EvictionRow(
                id=row["id"],
                confidence=int(row["confidence"]),
                source=row["source"],
                last_accessed_at=row["last_accessed_at"],
            )
            for row in rows
        ]

    async def get_by_id(
        self, tenant_id: int, user_id: str, entry_id: str, project: str = ""
    ) -> MemoryEntry | None:
        sql = (
            f"SELECT {_COLUMNS} FROM user_memory_entries "
            "WHERE tenant_id=$1 AND user_id=$2 AND id=$3 AND project=$4"
        )
        row = await self._pool.fetchrow(sql, tenant_id, user_id, entry_id, project)
        return _row_to_entry(row) if row else None

    async def get_by_key(
        self, tenant_id: int, user_id: str, slot: str, item_key: str, project: str = ""
    ) -> MemoryEntry | None:
        sql = (
            f"SELECT {_COLUMNS} FROM user_memory_entries "
            "WHERE tenant_id=$1 AND user_id=$2 AND slot=$3 AND item_key=$4 AND project=$5"
        )
        row = await self._pool.fetchrow(sql, tenant_id, user_id, slot, item_key, project)
        return _row_to_entry(row) if row else None

    async def get_any(
        self, tenant_id: int, user_id: str, entry_id: str
    ) -> MemoryEntry | None:
        sql = (
            f"SELECT {_COLUMNS} FROM user_memory_entries "
            "WHERE tenant_id=$1 AND user_id=$2 AND id=$3"
        )
        row = await self._pool.fetchrow(sql, tenant_id, user_id, entry_id)
        return _row_to_entry(row) if row else None

    async def move_scope(
        self,
        tenant_id: int,
        user_id: str,
        entry_id: str,
        from_project: str,
        to_project: str,
    ) -> MemoryEntry | None:
        sql = (
            "UPDATE user_memory_entries SET project=$5, updated_at=NOW() "
            "WHERE tenant_id=$1 AND user_id=$2 AND id=$3 AND project=$4 "
            "AND status='active' "
            f"RETURNING {_COLUMNS}"
        )
        row = await self._pool.fetchrow(
            sql, tenant_id, user_id, entry_id, from_project, to_project
        )
        return _row_to_entry(row) if row else None

    async def count(self, tenant_id: int, user_id: str, project: str = "") -> int:
        return int(
            await self._pool.fetchval(
                "SELECT COUNT(*) FROM user_memory_entries "
                "WHERE tenant_id=$1 AND user_id=$2 AND project=$3 AND status='active'",
                tenant_id,
                user_id,
                project,
            )
        )


    async def insert(self, entry: MemoryEntry) -> MemoryEntry:
        from app.memory.retention_guard import memory_writes_allowed

        if not memory_writes_allowed():
            return entry
        sql = (
            "INSERT INTO user_memory_entries "
            "(id, tenant_id, user_id, slot, item_key, item_value, confidence, source, "
            "embedding, status, project) "
            "VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) "
            "ON CONFLICT (tenant_id, user_id, project, slot, item_key) DO UPDATE SET "
            "item_value=EXCLUDED.item_value, confidence=EXCLUDED.confidence, "
            "source=EXCLUDED.source, embedding=EXCLUDED.embedding, "
            "status='active', deleted_at=NULL, purge_after=NULL, updated_at=NOW() "
            f"RETURNING {_COLUMNS}"
        )
        emb = json.dumps(entry.embedding) if entry.embedding else None
        row = await self._pool.fetchrow(
            sql,
            entry.id,
            entry.tenant_id,
            entry.user_id,
            entry.slot,
            entry.item_key,
            _to_jsonb(entry.item_value),
            entry.confidence,
            entry.source,
            emb,
            entry.status,
            entry.project,
        )
        return _row_to_entry(row)

    async def upsert_protected(self, entry: MemoryEntry) -> UpsertResult:
        emb = json.dumps(entry.embedding) if entry.embedding else None
        row = await self._pool.fetchrow(
            "INSERT INTO user_memory_entries "
            "(id, tenant_id, user_id, slot, item_key, item_value, confidence, source, "
            "embedding, status, project) "
            "VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) "
            "ON CONFLICT (tenant_id, user_id, project, slot, item_key) DO UPDATE SET "
            "item_value=EXCLUDED.item_value, confidence=EXCLUDED.confidence, "
            "source=EXCLUDED.source, embedding=EXCLUDED.embedding, "
            "status='active', deleted_at=NULL, purge_after=NULL, updated_at=NOW() "
            "WHERE user_memory_entries.status = 'deleted' "
            "   OR user_memory_entries.source <> 'user_confirmed' "
            "   OR EXCLUDED.source = 'user_confirmed' "
            f"RETURNING {_COLUMNS}, (xmax = 0) AS inserted",
            entry.id,
            entry.tenant_id,
            entry.user_id,
            entry.slot,
            entry.item_key,
            _to_jsonb(entry.item_value),
            entry.confidence,
            entry.source,
            emb,
            entry.status,
            entry.project,
        )
        if row is not None:
            return UpsertResult(
                entry=_row_to_entry(row), inserted=bool(row["inserted"]), protected=False
            )

        existing = await self.get_by_key(
            entry.tenant_id, entry.user_id, entry.slot, entry.item_key, project=entry.project
        )
        if existing is not None:
            return UpsertResult(entry=existing, inserted=False, protected=True)

        created = await self.insert(entry)
        return UpsertResult(entry=created, inserted=True, protected=False)

    async def update(
        self,
        tenant_id: int,
        user_id: str,
        entry_id: str,
        *,
        project: str = "",
        item_key: str | None = None,
        item_value: str | None = None,
        confidence: int | None = None,
        source: str | None = None,
        embedding: builtins.list[float] | None = None,
        embedding_set: bool = False,
    ) -> MemoryEntry | None:
        sets: list[str] = ["updated_at=NOW()"]
        params: list[Any] = [tenant_id, user_id, entry_id, project]
        idx = 5

        def _bind(sql_frag: str, value: Any) -> None:
            nonlocal idx
            params.append(value)
            sets.append(sql_frag.replace("?", f"${idx}"))
            idx += 1

        if item_key is not None:
            _bind("item_key=?", item_key)
        if item_value is not None:
            _bind("item_value=?", _to_jsonb(item_value))
        if confidence is not None:
            _bind("confidence=?", confidence)
        if source is not None:
            _bind("source=?", source)
        if embedding_set:
            emb = json.dumps(embedding) if embedding else None
            _bind("embedding=?", emb)

        sql = (
            "UPDATE user_memory_entries SET "
            + ", ".join(sets)
            + " WHERE tenant_id=$1 AND user_id=$2 AND id=$3 AND project=$4 "
            f"RETURNING {_COLUMNS}"
        )
        row = await self._pool.fetchrow(sql, *params)
        return _row_to_entry(row) if row else None

    async def set_embedding(
        self, entry_id: str, embedding: builtins.list[float]
    ) -> bool:
        row = await self._pool.fetchrow(
            "UPDATE user_memory_entries SET embedding=$2, updated_at=NOW() WHERE id=$1 RETURNING id",
            entry_id,
            json.dumps(embedding),
        )
        return row is not None

    async def delete(
        self, tenant_id: int, user_id: str, entry_id: str, project: str = ""
    ) -> bool:
        row = await self._pool.fetchrow(
            "DELETE FROM user_memory_entries "
            "WHERE tenant_id=$1 AND user_id=$2 AND id=$3 AND project=$4 RETURNING id",
            tenant_id,
            user_id,
            entry_id,
            project,
        )
        return row is not None

    async def delete_by_key(
        self,
        tenant_id: int,
        user_id: str,
        item_key: str,
        slot: str | None = None,
        project: str = "",
    ) -> int:
        if slot:
            val = await self._pool.fetchval(
                "DELETE FROM user_memory_entries "
                "WHERE tenant_id=$1 AND user_id=$2 AND item_key=$3 AND slot=$4 "
                "AND project=$5 RETURNING id",
                tenant_id,
                user_id,
                item_key,
                slot,
                project,
            )
            return 1 if val else 0
        rows = await self._pool.fetch(
            "DELETE FROM user_memory_entries "
            "WHERE tenant_id=$1 AND user_id=$2 AND item_key=$3 AND project=$4 RETURNING id",
            tenant_id,
            user_id,
            item_key,
            project,
        )
        return len(rows)

    async def delete_all(self, tenant_id: int, user_id: str, project: str = "") -> int:
        rows = await self._pool.fetch(
            "DELETE FROM user_memory_entries "
            "WHERE tenant_id=$1 AND user_id=$2 AND project=$3 RETURNING id",
            tenant_id,
            user_id,
            project,
        )
        return len(rows)


    async def soft_delete(
        self,
        tenant_id: int,
        user_id: str,
        entry_id: str,
        project: str = "",
        retention_days: int = 30,
    ) -> Any | None:
        return await self._pool.fetchval(
            "UPDATE user_memory_entries SET status='deleted', deleted_at=NOW(), "
            "purge_after=NOW() + ($5 * INTERVAL '1 day'), updated_at=NOW() "
            "WHERE tenant_id=$1 AND user_id=$2 AND id=$3 AND project=$4 "
            "AND status <> 'deleted' RETURNING purge_after",
            tenant_id,
            user_id,
            entry_id,
            project,
            max(0, int(retention_days)),
        )

    async def soft_delete_by_key(
        self,
        tenant_id: int,
        user_id: str,
        item_key: str,
        slot: str | None = None,
        project: str = "",
        retention_days: int = 30,
    ) -> int:
        params: list[Any] = [
            tenant_id,
            user_id,
            item_key,
            project,
            max(0, int(retention_days)),
        ]
        sql = (
            "UPDATE user_memory_entries SET status='deleted', deleted_at=NOW(), "
            "purge_after=NOW() + ($5 * INTERVAL '1 day'), updated_at=NOW() "
            "WHERE tenant_id=$1 AND user_id=$2 AND item_key=$3 AND project=$4 "
            "AND status <> 'deleted'"
        )
        if slot:
            sql += " AND slot=$6"
            params.append(slot)
        rows = await self._pool.fetch(sql + " RETURNING id", *params)
        return len(rows)

    async def soft_delete_all(
        self, tenant_id: int, user_id: str, project: str = "", retention_days: int = 30
    ) -> int:
        rows = await self._pool.fetch(
            "UPDATE user_memory_entries SET status='deleted', deleted_at=NOW(), "
            "purge_after=NOW() + ($4 * INTERVAL '1 day'), updated_at=NOW() "
            "WHERE tenant_id=$1 AND user_id=$2 AND project=$3 "
            "AND status <> 'deleted' RETURNING id",
            tenant_id,
            user_id,
            project,
            max(0, int(retention_days)),
        )
        return len(rows)

    async def purge(self, tenant_id: int, user_id: str, entry_id: str, project: str = "") -> bool:
        row = await self._pool.fetchrow(
            "DELETE FROM user_memory_entries "
            "WHERE tenant_id=$1 AND user_id=$2 AND id=$3 AND project=$4 "
            "AND status='deleted' RETURNING id",
            tenant_id,
            user_id,
            entry_id,
            project,
        )
        return row is not None

    async def purge_expired(
        self, tenant_id: int, user_id: str, project: str = ""
    ) -> int:
        rows = await self._pool.fetch(
            "DELETE FROM user_memory_entries "
            "WHERE tenant_id=$1 AND user_id=$2 AND project=$3 "
            "AND status='deleted' AND purge_after IS NOT NULL AND purge_after <= NOW() "
            "RETURNING id",
            tenant_id,
            user_id,
            project,
        )
        return len(rows)

    async def count_deleted(self, tenant_id: int, user_id: str, project: str = "") -> int:
        return int(
            await self._pool.fetchval(
                "SELECT COUNT(*) FROM user_memory_entries "
                "WHERE tenant_id=$1 AND user_id=$2 AND project=$3 AND status='deleted'",
                tenant_id,
                user_id,
                project,
            )
        )

    async def count_by_id(self, tenant_id: int, user_id: str, entry_id: str) -> int:
        return int(
            await self._pool.fetchval(
                "SELECT COUNT(*) FROM user_memory_entries "
                "WHERE tenant_id=$1 AND user_id=$2 AND id=$3",
                tenant_id,
                user_id,
                entry_id,
            )
        )

    async def audit_deletion(
        self,
        tenant_id: int,
        user_id: str,
        action: str,
        entry_id: str,
        details: dict[str, Any],
    ) -> None:
        try:
            await self._pool.execute(
                "INSERT INTO audit_logs "
                "(id, tenant_id, user_id, action, resource_type, resource_id, details, created_at) "
                "VALUES ($1,$2,$3,$4,$5,$6,$7,$8)",
                str(uuid.uuid4()),
                tenant_id,
                user_id,
                action,
                "memory_entry",
                entry_id,
                json.dumps(details, ensure_ascii=False, default=str),
                datetime.now(UTC).replace(tzinfo=None),
            )
        except Exception as e:  # noqa: BLE001
            logger.warning("Failed to audit memory deletion %s (%s): %s", entry_id, action, e)

    async def archive(self, entry_id: str) -> bool:
        row = await self._pool.fetchrow(
            "UPDATE user_memory_entries SET status='archived', updated_at=NOW() "
            "WHERE id=$1 AND status='active' RETURNING id",
            entry_id,
        )
        return row is not None


    async def touch(self, entry_ids: builtins.list[str]) -> None:
        if not entry_ids:
            return
        await self._pool.execute(
            "UPDATE user_memory_entries SET access_count=access_count+1, "
            "last_accessed_at=NOW() WHERE id = ANY($1)",
            entry_ids,
        )


def new_entry_id() -> str:
    return "mem_" + uuid.uuid4().hex[:24]

