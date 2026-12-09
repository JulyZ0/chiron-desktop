from __future__ import annotations

import hashlib
import json
import logging
import time
from typing import Any

import redis.asyncio as aioredis

from app.config import settings
from app.db import get_pool
from app.memory.layers import (
    CosineScorer,
    MemoryType,
    RecalledItem,
    Scope,
    SummaryEntry,
)
from app.memory.vector_backend import (
    MILVUS,
    FailureLog,
    active_embedding_model,
    parse_vector,
    report_space_mismatch,
    resolve,
    same_vector_space,
)
from app.redis_keys import rkey

logger = logging.getLogger(__name__)


QUERY_CACHE_TTL = 300
EMBEDDING_CACHE_TTL = 1800
TOKEN_BUDGET_L3 = 6000
DEFAULT_TOP_K = 5
FINAL_SCORE_WEIGHT_RECENCY = 0.4
FINAL_SCORE_WEIGHT_ACCESS = 0.3
FINAL_SCORE_WEIGHT_SIMILARITY = 0.3

CANDIDATE_LIMIT = 200

_RECALL_COLUMNS = (
    "id, content, topics, entities, turn_start, turn_end, session_id, "
    "access_count, last_accessed_at, created_at"
)

MILVUS_COLLECTION = "memory_store"
MILVUS_FIELD_SUMMARY_ID = "summary_id"
MILVUS_FIELD_TENANT_ID = "tenant_id"
MILVUS_FIELD_USER_ID = "user_id"
MILVUS_FIELD_SESSION_ID = "session_id"
MILVUS_FIELD_CONTENT = "content"
MILVUS_FIELD_MEMORY_TYPE = "memory_type"
MILVUS_FIELD_VECTOR = "embedding"
MILVUS_FIELD_CREATED_AT = "created_at"
MILVUS_FIELD_METADATA = "metadata"


class SummaryStore:

    def __init__(self, redis: aioredis.Redis, embedding_fn: Any = None) -> None:
        self._redis = redis
        self._pool = get_pool()
        self._embedding_fn = embedding_fn
        self._milvus_collection = None
        self._milvus_fail = FailureLog("Milvus 摘要检索")


    @staticmethod
    def _query_cache_key(tenant_id: int, user_id: str, query: str) -> str:
        raw = f"{tenant_id}:{user_id}:{query}"
        h = hashlib.sha256(raw.encode()).hexdigest()[:16]
        return rkey(f"memory:l3:query:{h}")

    @staticmethod
    def _embedding_cache_key(query: str) -> str:
        h = hashlib.sha256(query.encode()).hexdigest()[:16]
        return rkey(f"memory:l3:embed:{h}")


    async def _get_embedding(self, query: str) -> list[float] | None:
        if self._embedding_fn is None:
            return None

        cache_key = self._embedding_cache_key(query)
        cached = await self._redis.get(cache_key)
        if cached:
            try:
                parsed: list[float] = json.loads(cached)
                return parsed
            except (json.JSONDecodeError, TypeError):
                pass

        try:
            embedding: list[float] | None = await self._embedding_fn(query)
            if embedding:
                await self._redis.setex(
                    cache_key, EMBEDDING_CACHE_TTL, json.dumps(embedding)
                )
            return embedding
        except Exception as e:
            logger.error("Failed to generate embedding: %s", e)
            return None


    def _get_milvus_collection(self) -> Any:
        if self._milvus_collection is not None:
            return self._milvus_collection

        try:
            from pymilvus import Collection

            self._milvus_collection = Collection(MILVUS_COLLECTION)
            self._milvus_fail.success()
            return self._milvus_collection
        except Exception as e:
            self._milvus_fail.failure(f"connect: {e}")
            return None


    async def save_summary(
        self,
        scope: Scope,
        content: str,
        topics: list[str] | None = None,
        entities: dict[str, list[str]] | None = None,
        turn_range: tuple[int, int] = (0, 0),
        embedding: list[float] | None = None,
        embedding_model: str | None = None,
    ) -> str | None:
        from app.memory.retention_guard import memory_writes_allowed

        if not memory_writes_allowed():
            return None
        import hashlib as hl
        import uuid

        summary_id: str = f"sms_{uuid.uuid4().hex[:20]}"
        tenant_id = scope.tenant_id
        user_id = scope.user_id
        session_id = scope.session_id or ""

        raw = f"{tenant_id}:{user_id}:{content}"
        content_hash = f"sha256:{hl.sha256(raw.encode()).hexdigest()[:40]}"


        try:
            row = await self._pool.fetchrow(
                """INSERT INTO memory_summaries
                   (id, tenant_id, user_id, session_id, content, topics, entities,
                    turn_start, turn_end, content_hash, access_count, last_accessed_at,
                    status, created_at, embedding, embedding_model, embedding_dim)
                   VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 0, NULL, 'active',
                           NOW(), $11, $12, $13)
                   ON CONFLICT (tenant_id, user_id, content_hash) DO NOTHING
                   RETURNING id""",
                summary_id,
                tenant_id,
                user_id,
                session_id,
                content,
                json.dumps(topics or []),
                json.dumps(entities or {}),
                turn_range[0],
                turn_range[1],
                content_hash,
                list(embedding) if embedding else None,
                embedding_model,
                len(embedding) if embedding else None,
            )
            if row is None:
                existing = await self._pool.fetchrow(
                    "SELECT id FROM memory_summaries WHERE content_hash=$1 AND tenant_id=$2 AND user_id=$3",
                    content_hash,
                    tenant_id,
                    user_id,
                )
                return existing["id"] if existing else None

            summary_id = row["id"]
        except Exception as e:
            logger.error("PG insert failed for summary: %s", e)
            return None

        if embedding and resolve() == MILVUS:
            await self._milvus_insert(
                summary_id,
                tenant_id,
                user_id,
                session_id,
                content,
                embedding,
                turn_range,
                topics,
                entities,
            )

        await self._invalidate_query_cache(tenant_id, user_id)

        return summary_id

    async def _milvus_insert(
        self,
        summary_id: str,
        tenant_id: int,
        user_id: str,
        session_id: str,
        content: str,
        embedding: list[float],
        turn_range: tuple[int, int],
        topics: list[str] | None,
        entities: dict[str, list[str]] | None,
    ) -> None:
        coll = self._get_milvus_collection()
        if coll is None:
            return

        try:
            import time as t

            metadata = json.dumps(
                {
                    "session_id": session_id,
                    "turn_range": list(turn_range),
                    "topics": topics or [],
                    "entities": entities or {},
                    "content_hash": "",
                    "access_count": 0,
                    "last_accessed_at": int(t.time()),
                    "status": "active",
                },
                ensure_ascii=False,
            )

            coll.insert(
                [
                    [summary_id],
                    [tenant_id],
                    [user_id],
                    [session_id],
                    [content],
                    [MemoryType.SUMMARY.value],
                    [embedding],
                    [str(int(t.time()))],
                    [metadata],
                ]
            )
            coll.flush()
            self._milvus_fail.success()
        except Exception as e:
            self._milvus_fail.failure(f"insert {summary_id}: {e}")


    async def recall(
        self,
        scope: Scope,
        query: str = "",
        top_k: int = DEFAULT_TOP_K,
    ) -> list[RecalledItem]:
        tenant_id = scope.tenant_id
        user_id = scope.user_id

        if query:
            cached = await self._get_query_cache(tenant_id, user_id, query)
            if cached is not None:
                return cached

        embedding = await self._get_embedding(query) if query else None

        items: list[RecalledItem] = []
        if embedding:
            if resolve() == MILVUS:
                items = await self._milvus_search(tenant_id, user_id, embedding, top_k)
            if not items:
                items = await self._pg_vector_summaries(
                    tenant_id, user_id, embedding, top_k
                )
        if not items:
            items = await self._pg_recent_summaries(tenant_id, user_id, top_k)

        items = self._compute_final_scores(items)
        items.sort(key=lambda x: x.score, reverse=True)

        items = self._apply_token_budget(items)

        if query and items:
            await self._set_query_cache(tenant_id, user_id, query, items)

        await self._batch_touch(items)

        return items

    async def _milvus_search(
        self,
        tenant_id: int,
        user_id: str,
        embedding: list[float],
        top_k: int,
    ) -> list[RecalledItem]:
        coll = self._get_milvus_collection()
        if coll is None:
            return []

        try:
            results = coll.search(
                data=[embedding],
                anns_field=MILVUS_FIELD_VECTOR,
                param={"metric_type": "COSINE", "params": {"nprobe": 10}},
                limit=top_k * 2,
                expr=(
                    f'tenant_id == "{tenant_id}" && '
                    f'user_id == "{user_id}" && '
                    f'memory_type == "{MemoryType.SUMMARY.value}"'
                ),
                output_fields=[
                    MILVUS_FIELD_SUMMARY_ID,
                    MILVUS_FIELD_CONTENT,
                    MILVUS_FIELD_METADATA,
                    MILVUS_FIELD_CREATED_AT,
                ],
            )

            items = []
            for hits in results:
                for hit in hits:
                    metadata = json.loads(hit.entity.get(MILVUS_FIELD_METADATA, "{}"))
                    items.append(
                        RecalledItem(
                            id=hit.entity.get(MILVUS_FIELD_SUMMARY_ID, ""),
                            content=hit.entity.get(MILVUS_FIELD_CONTENT, ""),
                            topics=metadata.get("topics", []),
                            entities=metadata.get("entities", {}),
                            turn_range=tuple(metadata.get("turn_range", [0, 0])),
                            session_id=metadata.get("session_id", ""),
                            access_count=metadata.get("access_count", 0),
                            last_accessed_at=metadata.get("last_accessed_at", 0),
                            created_at=float(
                                hit.entity.get(MILVUS_FIELD_CREATED_AT, 0)
                            ),
                            score=hit.score,
                            source="vector",
                        )
                    )
            self._milvus_fail.success()
            return items

        except Exception as e:
            self._milvus_fail.failure(f"search: {e}")
            return []

    async def _pg_vector_summaries(
        self,
        tenant_id: int,
        user_id: str,
        embedding: list[float],
        top_k: int,
    ) -> list[RecalledItem]:
        try:
            rows = await self._pool.fetch(
                f"""SELECT {_RECALL_COLUMNS}, embedding, embedding_model, embedding_dim
                   FROM memory_summaries
                   WHERE tenant_id=$1 AND user_id=$2 AND status='active'
                   ORDER BY created_at DESC
                   LIMIT $3""",
                tenant_id,
                user_id,
                CANDIDATE_LIMIT,
            )
        except Exception as e:
            logger.error("PG vector query failed for summaries: %s", e)
            return []

        model_tag = active_embedding_model()
        scorer = CosineScorer(embedding)
        threshold = settings.memory_summary_min_cosine
        scored: list[tuple[float, Any]] = []
        skipped: list[Any] = []
        for row in rows:
            vec = parse_vector(row["embedding"])
            if not vec:
                continue
            recorded = (row.get("embedding_model"), row.get("embedding_dim"))
            if not same_vector_space(*recorded, model=model_tag, dim=len(embedding)):
                skipped.append(recorded)
                continue
            sim = scorer.score(vec)
            if sim < threshold:
                continue
            scored.append((sim, row))
        report_space_mismatch(skipped, model=model_tag, dim=len(embedding))

        scored.sort(key=lambda t: -t[0])
        return [
            self._row_to_recalled(row, score=sim, source="vector")
            for sim, row in scored[:top_k]
        ]

    async def _pg_recent_summaries(
        self,
        tenant_id: int,
        user_id: str,
        limit: int,
    ) -> list[RecalledItem]:
        try:
            rows = await self._pool.fetch(
                f"""SELECT {_RECALL_COLUMNS}
                   FROM memory_summaries
                   WHERE tenant_id=$1 AND user_id=$2 AND status='active'
                   ORDER BY created_at DESC
                   LIMIT $3""",
                tenant_id,
                user_id,
                limit,
            )
            return [
                self._row_to_recalled(row, score=0.0, source="recent") for row in rows
            ]
        except Exception as e:
            logger.error("PG query failed for summaries: %s", e)
            return []

    @staticmethod
    def _row_to_recalled(row: Any, *, score: float, source: str) -> RecalledItem:
        topics = row["topics"]
        entities = row["entities"]
        if isinstance(topics, str):
            topics = json.loads(topics)
        if isinstance(entities, str):
            entities = json.loads(entities)

        last_accessed = row["last_accessed_at"]
        if last_accessed is not None:
            last_accessed = last_accessed.timestamp()
        else:
            last_accessed = 0.0

        return RecalledItem(
            id=row["id"],
            content=row["content"],
            topics=topics or [],
            entities=entities or {},
            turn_range=(row["turn_start"], row["turn_end"]),
            session_id=row["session_id"],
            access_count=row["access_count"],
            last_accessed_at=last_accessed,
            created_at=(
                row["created_at"].timestamp() if row["created_at"] else time.time()
            ),
            score=score,
            source=source,
        )

    def _compute_final_scores(self, items: list[RecalledItem]) -> list[RecalledItem]:
        now = time.time()

        for item in items:
            age_hours = (now - item.created_at) / 3600
            recency = max(0, 1.0 - min(age_hours / 720, 1.0))

            import math

            access = min(math.log1p(item.access_count) / 5.0, 1.0)

            similarity = item.score if 0 <= item.score <= 1 else 0.5

            item.score = (
                FINAL_SCORE_WEIGHT_RECENCY * recency
                + FINAL_SCORE_WEIGHT_ACCESS * access
                + FINAL_SCORE_WEIGHT_SIMILARITY * similarity
            )

        return items

    def _apply_token_budget(self, items: list[RecalledItem]) -> list[RecalledItem]:
        total_chars = 0
        result = []
        for item in items:
            item_chars = len(item.content) * 2
            if total_chars + item_chars > TOKEN_BUDGET_L3:
                break
            total_chars += item_chars
            result.append(item)
        return result

    async def _batch_touch(self, items: list[RecalledItem]) -> None:
        if not items:
            return
        ids = [item.id for item in items]
        try:
            await self._pool.execute(
                """UPDATE memory_summaries
                   SET access_count = access_count + 1,
                       last_accessed_at = NOW()
                   WHERE id = ANY($1)""",
                ids,
            )
        except Exception as e:
            logger.warning("Batch touch failed: %s", e)


    async def _get_query_cache(
        self, tenant_id: int, user_id: str, query: str
    ) -> list[RecalledItem] | None:
        cache_key = self._query_cache_key(tenant_id, user_id, query)
        cached = await self._redis.get(cache_key)
        if cached:
            try:
                data = json.loads(cached)
                return [RecalledItem(**item) for item in data]
            except (json.JSONDecodeError, TypeError):
                pass
        return None

    async def _set_query_cache(
        self,
        tenant_id: int,
        user_id: str,
        query: str,
        items: list[RecalledItem],
    ) -> None:
        cache_key = self._query_cache_key(tenant_id, user_id, query)
        try:
            data = [item.__dict__ for item in items]
            await self._redis.setex(
                cache_key, QUERY_CACHE_TTL, json.dumps(data, ensure_ascii=False)
            )
        except Exception as e:
            logger.warning("Set query cache failed: %s", e)

    async def _invalidate_query_cache(self, tenant_id: int, user_id: str) -> None:
        try:
            pattern = rkey("memory:l3:query:*")
            async for key in self._redis.scan_iter(match=pattern):
                await self._redis.delete(key)
        except Exception as e:
            logger.warning("Invalidate query cache failed: %s", e)


    async def list_recent(
        self,
        tenant_id: int,
        user_id: str,
        limit: int = 50,
    ) -> list[dict[str, Any]]:
        try:
            rows = await self._pool.fetch(
                """SELECT id, content, topics, entities,
                          turn_start, turn_end, session_id,
                          access_count, created_at
                   FROM memory_summaries
                   WHERE tenant_id=$1 AND user_id=$2 AND status='active'
                   ORDER BY created_at DESC
                   LIMIT $3""",
                tenant_id,
                user_id,
                limit,
            )
            return [
                {
                    "id": row["id"],
                    "content": row["content"],
                    "topics": (
                        row["topics"]
                        if isinstance(row["topics"], list)
                        else json.loads(row["topics"] or "[]")
                    ),
                    "entities": (
                        row["entities"]
                        if isinstance(row["entities"], dict)
                        else json.loads(row["entities"] or "{}")
                    ),
                    "turn_start": row["turn_start"],
                    "turn_end": row["turn_end"],
                    "session_id": row["session_id"],
                    "access_count": row["access_count"],
                    "created_at": (
                        row["created_at"].isoformat() if row["created_at"] else None
                    ),
                }
                for row in rows
            ]
        except Exception as e:
            logger.error("List recent summaries failed: %s", e)
            return []

    async def delete_summary(
        self,
        tenant_id: int,
        user_id: str,
        summary_id: str,
    ) -> bool:
        try:
            result = await self._pool.execute(
                "DELETE FROM memory_summaries WHERE id=$1 AND tenant_id=$2 AND user_id=$3",
                summary_id,
                tenant_id,
                user_id,
            )
            deleted = "DELETE 1" in (result or "")
            if deleted:
                await self._invalidate_query_cache(tenant_id, user_id)
            return deleted
        except Exception as e:
            logger.error("Delete summary failed: %s", e)
            return False


    async def get_by_hash(
        self,
        tenant_id: int,
        user_id: str,
        content_hash: str,
    ) -> SummaryEntry | None:
        try:
            row = await self._pool.fetchrow(
                """SELECT id, tenant_id, user_id, session_id, content, topics, entities,
                          turn_start, turn_end, content_hash, access_count, last_accessed_at,
                          status, created_at
                   FROM memory_summaries
                   WHERE content_hash=$1 AND tenant_id=$2 AND user_id=$3""",
                content_hash,
                tenant_id,
                user_id,
            )
            if row is None:
                return None
            return self._row_to_entry(row)
        except Exception as e:
            logger.error("Get by hash failed: %s", e)
            return None

    async def insert(
        self,
        entry: SummaryEntry,
        embedding: list[float] | None = None,
    ) -> SummaryEntry:
        result = await self.save_summary(
            scope=Scope(
                tenant_id=entry.tenant_id,
                user_id=entry.user_id,
                session_id=entry.session_id,
            ),
            content=entry.content,
            topics=entry.topics,
            entities=entry.entities,
            turn_range=(entry.turn_start, entry.turn_end),
            embedding=embedding,
            embedding_model=entry.embedding_model,
        )
        if result is None:
            raise RuntimeError("Failed to insert summary")

        created = await self.get_by_id(entry.tenant_id, entry.user_id, result)
        if created is None:
            raise RuntimeError(f"Summary not found after insert: {result}")

        created.embedding = embedding
        created.embedding_model = entry.embedding_model
        created.embedding_dim = len(embedding) if embedding else None

        return created

    async def get_by_id(
        self,
        tenant_id: int,
        user_id: str,
        summary_id: str,
    ) -> SummaryEntry | None:
        try:
            row = await self._pool.fetchrow(
                """SELECT id, tenant_id, user_id, session_id, content, topics, entities,
                          turn_start, turn_end, content_hash, access_count, last_accessed_at,
                          status, created_at
                   FROM memory_summaries
                   WHERE id=$1 AND tenant_id=$2 AND user_id=$3""",
                summary_id,
                tenant_id,
                user_id,
            )
            if row is None:
                return None
            return self._row_to_entry(row)
        except Exception as e:
            logger.error("Get by id failed: %s", e)
            return None

    async def list_active(
        self,
        tenant_id: int,
        user_id: str,
        limit: int = 50,
        *,
        with_embedding: bool = False,
    ) -> list[SummaryEntry]:
        columns = (
            "id, tenant_id, user_id, session_id, content, topics, entities, "
            "turn_start, turn_end, content_hash, access_count, last_accessed_at, "
            "status, created_at, embedding, embedding_model, embedding_dim"
            if with_embedding
            else (
                "id, tenant_id, user_id, session_id, content, topics, entities, "
                "turn_start, turn_end, content_hash, access_count, last_accessed_at, "
                "status, created_at"
            )
        )
        try:
            rows = await self._pool.fetch(
                f"""SELECT {columns}
                   FROM memory_summaries
                   WHERE tenant_id=$1 AND user_id=$2 AND status='active'
                   ORDER BY created_at DESC
                   LIMIT $3""",
                tenant_id,
                user_id,
                limit,
            )
            return [self._row_to_entry(row) for row in rows]
        except Exception as e:
            logger.error("List active failed: %s", e)
            return []

    def _row_to_entry(self, row: Any) -> SummaryEntry:
        import json as j

        topics_raw = row["topics"]
        entities_raw = row["entities"]
        topics = (
            j.loads(topics_raw) if isinstance(topics_raw, str) else (topics_raw or [])
        )
        entities = (
            j.loads(entities_raw)
            if isinstance(entities_raw, str)
            else (entities_raw or {})
        )

        last_accessed = row["last_accessed_at"]
        if last_accessed is not None:
            last_accessed = last_accessed.timestamp()

        created_at = row["created_at"]
        if created_at is not None:
            created_at = created_at.timestamp()
        else:
            created_at = time.time()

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
            last_accessed_at=last_accessed,
            status=row["status"],
            created_at=created_at,
            embedding=parse_vector(row.get("embedding")),
            embedding_model=row.get("embedding_model"),
            embedding_dim=row.get("embedding_dim"),
        )
