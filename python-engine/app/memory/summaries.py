from __future__ import annotations

import hashlib
import json
import logging
import time
import uuid
from typing import Any

from app.memory.layers import SummaryEntry
from app.memory.vector_backend import MILVUS, FailureLog, parse_vector, resolve

logger = logging.getLogger(__name__)

_COLUMNS = (
    "id, tenant_id, user_id, session_id, content, topics, entities, "
    "turn_start, turn_end, content_hash, access_count, last_accessed_at, "
    "status, created_at"
)

_COLUMNS_WITH_VECTOR = f"{_COLUMNS}, embedding, embedding_model, embedding_dim"

_MILVUS_COLLECTION = "memory_store"


def new_summary_id() -> str:
    return f"sms_{uuid.uuid4().hex[:20]}"


def compute_hash(tenant_id: int, user_id: str, content: str) -> str:
    raw = f"{tenant_id}:{user_id}:{content}"
    return f"sha256:{hashlib.sha256(raw.encode()).hexdigest()[:40]}"


def _row_to_entry(row: Any) -> SummaryEntry:
    topics_raw = row["topics"]
    topics = (
        json.loads(topics_raw) if isinstance(topics_raw, str) else (topics_raw or [])
    )
    entities_raw = row["entities"]
    entities = (
        json.loads(entities_raw)
        if isinstance(entities_raw, str)
        else (entities_raw or {})
    )
    return SummaryEntry(
        id=row["id"],
        tenant_id=row["tenant_id"],
        user_id=row["user_id"],
        session_id=row["session_id"],
        content=row["content"],
        topics=topics,
        entities=entities,
        turn_start=row["turn_start"],
        turn_end=row["turn_end"],
        content_hash=row["content_hash"],
        access_count=row["access_count"],
        last_accessed_at=row["last_accessed_at"],
        status=row["status"],
        created_at=row["created_at"],
        embedding=parse_vector(row.get("embedding")),
        embedding_model=row.get("embedding_model"),
        embedding_dim=row.get("embedding_dim"),
    )


class SummaryStore:

    def __init__(self, pool: Any, milvus_collection: Any = None) -> None:
        self._pool = pool
        self._milvus_collection = milvus_collection
        self._milvus_fail = FailureLog("Milvus 摘要写入")

    def _get_milvus(self) -> Any:
        if self._milvus_collection is not None:
            return self._milvus_collection
        try:
            from pymilvus import MilvusClient

            from app.config import settings

            address = (settings.milvus_address or "127.0.0.1:19530").strip()
            if not address.startswith(("http://", "https://")):
                address = f"http://{address}"
            client = MilvusClient(uri=address)
            self._ensure_collection(client)
            client.load_collection(_MILVUS_COLLECTION)
            self._milvus_collection = client
            self._milvus_fail.success()
        except Exception as e:
            self._milvus_fail.failure(str(e))
            self._milvus_collection = None
        return self._milvus_collection

    def _ensure_collection(self, client: Any) -> None:
        if client.has_collection(_MILVUS_COLLECTION):
            return
        from pymilvus import DataType

        from app.config import settings

        schema = client.create_schema(auto_id=False, enable_dynamic_field=False)
        schema.add_field("id", DataType.VARCHAR, is_primary=True, max_length=64)
        schema.add_field("tenant_id", DataType.VARCHAR, max_length=64)
        schema.add_field("user_id", DataType.VARCHAR, max_length=64)
        schema.add_field("session_id", DataType.VARCHAR, max_length=64)
        schema.add_field("content", DataType.VARCHAR, max_length=65535)
        schema.add_field("memory_type", DataType.VARCHAR, max_length=32)
        schema.add_field(
            "embedding", DataType.FLOAT_VECTOR, dim=settings.embedding_dim
        )
        schema.add_field("created_at", DataType.VARCHAR, max_length=32)
        schema.add_field("metadata_json", DataType.VARCHAR, max_length=65535)
        index_params = client.prepare_index_params()
        index_params.add_index(
            field_name="embedding",
            index_type="IVF_FLAT",
            metric_type="COSINE",
            params={"nlist": 256},
        )
        client.create_collection(
            _MILVUS_COLLECTION, schema=schema, index_params=index_params
        )

    async def insert(
        self, entry: SummaryEntry, embedding: list[float] | None = None
    ) -> SummaryEntry:
        pool = self._pool
        ch = entry.content_hash or compute_hash(
            entry.tenant_id, entry.user_id, entry.content
        )
        topics_json = json.dumps(entry.topics, ensure_ascii=False)
        entities_json = json.dumps(entry.entities, ensure_ascii=False)

        try:
            row = await pool.fetchrow(
                """INSERT INTO memory_summaries
                   (id, tenant_id, user_id, session_id, content, topics, entities,
                    turn_start, turn_end, content_hash, access_count, last_accessed_at,
                    status, created_at, embedding, embedding_model, embedding_dim)
                   VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 0, NULL, 'active',
                           NOW(), $11, $12, $13)
                   ON CONFLICT (tenant_id, user_id, content_hash) DO NOTHING
                   RETURNING id""",
                entry.id,
                entry.tenant_id,
                entry.user_id,
                entry.session_id,
                entry.content,
                topics_json,
                entities_json,
                entry.turn_start,
                entry.turn_end,
                ch,
                list(embedding) if embedding else None,
                entry.embedding_model,
                len(embedding) if embedding else None,
            )
        except Exception as e:
            logger.error("SummaryStore insert PG failed: %s", e)
            raise

        if row is None:
            existing = await self.get_by_hash(entry.tenant_id, entry.user_id, ch)
            if existing is not None:
                return existing

        created = await self.get_by_id(entry.tenant_id, entry.user_id, entry.id)
        if created is None:
            raise RuntimeError(
                f"summary insert succeeded but row not found: {entry.id}"
            )
        created.embedding = embedding
        created.embedding_model = entry.embedding_model
        created.embedding_dim = len(embedding) if embedding else None

        if embedding and resolve() == MILVUS:
            await self._milvus_insert(created, embedding)

        return created

    async def _milvus_insert(self, entry: SummaryEntry, embedding: list[float]) -> None:
        coll = self._get_milvus()
        if coll is None:
            return
        try:
            metadata = json.dumps(
                {
                    "session_id": entry.session_id,
                    "turn_range": [entry.turn_start, entry.turn_end],
                    "topics": entry.topics,
                    "entities": entry.entities,
                    "content_hash": entry.content_hash,
                    "access_count": 0,
                    "last_accessed_at": int(time.time()),
                    "status": "active",
                },
                ensure_ascii=False,
            )
            coll.insert(
                _MILVUS_COLLECTION,
                [
                    {
                        "id": entry.id,
                        "tenant_id": str(entry.tenant_id),
                        "user_id": entry.user_id,
                        "session_id": entry.session_id or "",
                        "content": entry.content,
                        "memory_type": "summary",
                        "embedding": embedding,
                        "created_at": str(int(time.time())),
                        "metadata_json": metadata,
                    }
                ],
            )
            coll.flush(_MILVUS_COLLECTION)
            self._milvus_fail.success()
        except Exception as e:
            self._milvus_fail.failure(f"insert summary {entry.id}: {e}")

    async def get_by_id(
        self, tenant_id: int, user_id: str, summary_id: str
    ) -> SummaryEntry | None:
        row = await self._pool.fetchrow(
            f"SELECT {_COLUMNS} FROM memory_summaries WHERE id=$1 AND tenant_id=$2 AND user_id=$3",
            summary_id,
            tenant_id,
            user_id,
        )
        return _row_to_entry(row) if row else None

    async def get_by_hash(
        self, tenant_id: int, user_id: str, content_hash: str
    ) -> SummaryEntry | None:
        row = await self._pool.fetchrow(
            f"SELECT {_COLUMNS} FROM memory_summaries WHERE content_hash=$1 AND tenant_id=$2 AND user_id=$3",
            content_hash,
            tenant_id,
            user_id,
        )
        return _row_to_entry(row) if row else None

    async def list_active(
        self, tenant_id: int, user_id: str, limit: int = 50, *, with_embedding: bool = False
    ) -> list[SummaryEntry]:
        columns = _COLUMNS_WITH_VECTOR if with_embedding else _COLUMNS
        rows = await self._pool.fetch(
            f"""SELECT {columns} FROM memory_summaries
                WHERE tenant_id=$1 AND user_id=$2 AND status='active'
                ORDER BY created_at DESC LIMIT $3""",
            tenant_id,
            user_id,
            limit,
        )
        return [_row_to_entry(r) for r in rows]

    async def touch(self, summary_id: str) -> None:
        await self._pool.execute(
            """UPDATE memory_summaries
               SET access_count = access_count + 1, last_accessed_at = NOW()
               WHERE id = $1""",
            summary_id,
        )

    async def archive(self, summary_id: str) -> bool:
        result = await self._pool.execute(
            "UPDATE memory_summaries SET status='archived' WHERE id=$1 AND status='active'",
            summary_id,
        )
        return "UPDATE 1" in (result or "")

    async def archive_expired(self, tenant_id: int, user_id: str, days: int) -> int:
        result = await self._pool.execute(
            """UPDATE memory_summaries SET status='archived'
               WHERE tenant_id=$1 AND user_id=$2 AND status='active'
                 AND (last_accessed_at IS NULL AND created_at < NOW() - ($3 || ' days')::INTERVAL
                   OR last_accessed_at < NOW() - ($3 || ' days')::INTERVAL)""",
            tenant_id,
            user_id,
            str(days),
        )
        return (
            int((result or "").replace("UPDATE ", ""))
            if "UPDATE" in (result or "")
            else 0
        )

    async def count_by_topic(self, tenant_id: int, user_id: str, topic: str) -> int:
        row = await self._pool.fetchrow(
            """SELECT COUNT(*) as cnt FROM memory_summaries
               WHERE tenant_id=$1 AND user_id=$2 AND status='active'
                 AND topics @> $3::jsonb""",
            tenant_id,
            user_id,
            json.dumps([topic]),
        )
        return row["cnt"] if row else 0

    async def delete_all(self, tenant_id: int, user_id: str) -> int:
        result = await self._pool.execute(
            "DELETE FROM memory_summaries WHERE tenant_id=$1 AND user_id=$2",
            tenant_id,
            user_id,
        )
        return (
            int((result or "").replace("DELETE ", ""))
            if "DELETE" in (result or "")
            else 0
        )
