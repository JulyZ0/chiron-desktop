from __future__ import annotations

import asyncio
import logging
import secrets
import time
from dataclasses import dataclass, field
from datetime import UTC, datetime
from typing import Any

from app.config import settings
from app.memory.layers import (
    SLOT_LABELS,
    CosineScorer,
    EntryChannel,
    MemoryConflict,
    ProfileItem,
    ProfileUpdateResult,
    RecalledItem,
    RecallResult,
    Scope,
    SessionContext,
    SlotType,
    SourceType,
    dot_product,
    recency_decay,
    rerank_score,
    unit_vector,
)
from app.memory.profile import new_entry_id
from app.memory.profile_card import ProfileCard
from app.memory.session_meta import SessionMetaStore
from app.memory.vector_backend import (
    active_embedding_model,
    report_space_mismatch,
    same_vector_space,
)

logger = logging.getLogger(__name__)

SOURCE_LABELS: dict[str, str] = {
    "user_confirmed": "用户确认",
    "derived": "对话提炼",
    "tool_written": "工具写入",
}

SIMILARITY_THRESHOLD = 0.25

NEAR_DUPLICATE_THRESHOLD = 0.95


def _iso(value: Any) -> str | None:
    if value is None:
        return None
    if isinstance(value, datetime):
        if value.tzinfo is None:
            value = value.replace(tzinfo=UTC)
        iso: str = value.isoformat()
        return iso
    if isinstance(value, (int, float)):
        return datetime.fromtimestamp(value, tz=UTC).isoformat()
    return str(value)


def _slot_value(slot: Any) -> str:
    return slot.value if isinstance(slot, SlotType) else str(slot)


def _source_value(source: Any) -> str:
    return source.value if isinstance(source, SourceType) else str(source)


@dataclass
class OrganizeResult:

    backfilled: int = 0
    merged: int = 0
    archived: int = 0
    evicted: int = 0
    errors: list[str] = field(default_factory=list)


class MemoryService:

    def __init__(
        self,
        store: Any = None,
        embedder: Any = None,
        summary_store: Any = None,
        consolidator: Any = None,
        session_meta_store: SessionMetaStore | None = None,
        producer: Any = None,
        profile_card: ProfileCard | None = None,
        conflict_manager: Any = None,
    ) -> None:
        self._store = store
        self._embedder = embedder
        self._summary_store = summary_store
        self._consolidator = consolidator
        self._session_meta = session_meta_store
        self._producer = producer
        self._profile_card = profile_card
        self._conflict_manager = conflict_manager or getattr(
            profile_card, "_conflict_manager", None
        )
        self._conflicts: dict[str, dict[str, Any]] = {}
        self._organize_state: dict[tuple[int, str, str], dict[str, Any]] = {}
        self._organize_tasks: dict[tuple[int, str, str], asyncio.Task[Any]] = {}
        self._organize_meta: dict[tuple[int, str, str], dict[str, Any]] = {}


    async def on_session_start(
        self,
        session_id: str,
        tenant_id: int,
        user_id: str,
        entry_channel: EntryChannel = "web",
        mode: str = "agent",
    ) -> SessionContext:
        meta = None
        if self._session_meta is not None:
            meta = self._session_meta.create(
                session_id=session_id,
                tenant_id=tenant_id,
                user_id=user_id,
                entry_channel=entry_channel,
                mode=mode,
            )

        profile_cached = False
        if self._profile_card is not None:
            try:
                items = await self._profile_card.get_profile(tenant_id, user_id)
                profile_cached = len(items) > 0
            except Exception as e:
                logger.warning("L2 profile prefetch failed: %s", e)

        logger.info(
            "Session started: %s (user=%s, tenant=%s, profile_cached=%s)",
            session_id,
            user_id,
            tenant_id,
            profile_cached,
        )
        return SessionContext(
            meta=meta,
            profile_cached=profile_cached,
            summaries_prefetched=0,
        )

    async def on_turn_complete(
        self,
        session_id: str,
        tokens_in: int = 0,
        tokens_out: int = 0,
        total_tokens: int = 0,
        max_tokens: int = 8192,
        project: str = "",
    ) -> None:
        store = self._session_meta
        meta = store.get(session_id) if store else None
        if meta and store is not None:
            meta.mark_turn_complete(tokens_in, tokens_out)
            store.update(session_id)

        if meta and total_tokens > 0 and max_tokens > 0:
            usage_ratio = total_tokens / max_tokens
            if usage_ratio >= 0.8:
                logger.info(
                    "Token budget reached %.0f%%, triggering compaction for session=%s",
                    usage_ratio * 100,
                    session_id,
                )
                meta.mark_degraded("compaction_triggered")
                if store is not None:
                    store.update(session_id)

        batch = int(settings.memory_consolidate_batch or 0)
        if meta and self._producer and (batch <= 1 or meta.turn_count % batch == 0):
            await self._enqueue_consolidate(
                tenant_id=meta.tenant_id,
                user_id=meta.user_id,
                session_id=session_id,
                turn_count=meta.turn_count,
            )

        if meta:
            try:
                await self.maybe_schedule_organize(
                    meta.tenant_id, meta.user_id, project
                )
            except Exception as e:
                logger.warning("organize scheduler failed (non-blocking): %s", e)

        logger.debug(
            "Turn completed: session=%s, tokens_in=%d, tokens_out=%d",
            session_id,
            tokens_in,
            tokens_out,
        )

    async def stop_periodic_session_cleanup(self) -> None:
        if self._session_meta is not None:
            await self._session_meta.stop_periodic_cleanup()

    async def on_session_end(self, session_id: str) -> None:
        meta = self._session_meta.get(session_id) if self._session_meta else None
        if meta and self._producer:
            await self._enqueue_rollup(
                tenant_id=meta.tenant_id,
                user_id=meta.user_id,
                session_id=session_id,
            )
        if self._session_meta is not None:
            self._session_meta.delete(session_id)
        logger.info("Session ended: %s", session_id)


    def _require_store(self) -> Any:
        if self._store is None:
            raise RuntimeError("L2 memory store unavailable (PostgreSQL required)")
        return self._store

    def _require_profile_card(self) -> Any:
        if self._profile_card is None:
            raise RuntimeError("L2 profile card unavailable (PostgreSQL required)")
        return self._profile_card

    async def _embed(self, text: str) -> list[float] | None:
        if self._embedder is None or not text.strip():
            return None
        try:
            embedding: list[float] | None = await self._embedder(text)
            return embedding
        except Exception as e:
            logger.warning("embed failed (entry saved without vector): %s", e)
            return None

    @staticmethod
    def _entry_dict(entry: Any) -> dict[str, Any]:
        slot = _slot_value(entry.slot)
        source = _source_value(entry.source)
        project = str(getattr(entry, "project", "") or "")
        return {
            "id": entry.id,
            "slot": slot,
            "slot_label": SLOT_LABELS.get(slot, slot),
            "key": entry.item_key,
            "value": entry.item_value,
            "confidence": entry.confidence,
            "source": source,
            "source_label": SOURCE_LABELS.get(source, source),
            "has_embedding": entry.embedding is not None,
            "access_count": entry.access_count,
            "last_accessed_at": _iso(entry.last_accessed_at),
            "status": entry.status,
            "created_at": _iso(entry.created_at),
            "updated_at": _iso(entry.updated_at),
            "project": project,
            "scope": "project" if project else "global",
        }

    async def list_entries(
        self,
        tenant_id: int,
        user_id: str,
        include_archived: bool = False,
        slot: str | None = None,
        project: str = "",
    ) -> dict[str, Any]:
        store = self._require_store()
        try:
            await store.purge_expired(tenant_id, user_id, project=project)
        except Exception as e:  # noqa: BLE001
            logger.warning("memory tombstone purge failed: %s", e)
        items = await store.list(
            tenant_id,
            user_id,
            include_archived=include_archived,
            slot=slot,
            project=project,
            include_global=bool(project),
        )
        counts: dict[str, int] = {s: 0 for s in SLOT_LABELS}
        for item in items:
            key = _slot_value(item.slot)
            counts[key] = counts.get(key, 0) + 1
        pending = 0
        try:
            pending = await store.count_deleted(tenant_id, user_id, project=project)
        except Exception as e:  # noqa: BLE001
            logger.warning("memory tombstone count failed: %s", e)
        return {
            "entries": [self._entry_dict(i) for i in items],
            "counts": counts,
            "total": len(items),
            "pending_purge": pending,
        }

    async def upsert(
        self,
        tenant_id: int,
        user_id: str,
        slot: str,
        key: str,
        value: str,
        confidence: int = 50,
        source: str = "user_confirmed",
        project: str = "",
    ) -> dict[str, Any]:
        try:
            slot_val = SlotType(slot).value
        except ValueError:
            raise ValueError(f"invalid slot: {slot}") from None
        try:
            source_val = SourceType(source).value
        except ValueError:
            raise ValueError(f"invalid source: {source}") from None

        item_key = (key or "").strip()
        if not item_key:
            raise ValueError("key required")
        item_value = "" if value is None else str(value)
        if not item_value.strip():
            raise ValueError("value required")
        confidence = max(0, min(100, int(confidence)))

        store = self._require_store()
        embedding = await self._embed(f"{item_key}: {item_value}")

        duplicate_of = None
        if embedding:
            duplicate_of = await self._find_near_duplicate(
                tenant_id,
                user_id,
                embedding,
                exclude_key=item_key,
                slot=slot_val,
                project=project,
            )

        result = await store.upsert_protected(
            _new_memory_entry(
                tenant_id=tenant_id,
                user_id=user_id,
                slot=slot_val,
                key=item_key,
                value=item_value,
                confidence=confidence,
                source=source_val,
                embedding=embedding,
                project=project,
            )
        )

        conflict: dict[str, Any] | None = None
        if result.protected:
            conflict = await self._register_conflict(
                tenant_id=tenant_id,
                user_id=user_id,
                slot=slot_val,
                key=item_key,
                old_value=result.entry.item_value,
                new_value=item_value,
                source=source_val,
                project=project,
            )

        resp: dict[str, Any] = {
            "created": result.inserted,
            "entry": self._entry_dict(result.entry),
        }
        if conflict is not None:
            resp["conflict"] = conflict
        if duplicate_of is not None:
            resp["duplicate_of"] = self._entry_dict(duplicate_of)

        evicted = await self._evict_over_limit(tenant_id, user_id, project=project)
        if evicted:
            resp["evicted"] = evicted

        return resp

    async def ingest_candidates(
        self,
        tenant_id: int,
        user_id: str,
        candidates: list[Any],
        project: str = "",
    ) -> dict[str, int]:
        from app.memory.distill import MAX_CANDIDATE_CONFIDENCE

        store = self._require_store()
        stats = {"added": 0, "skipped_existing": 0, "skipped_invalid": 0}

        for candidate in candidates or []:
            try:
                slot_val = SlotType(str(getattr(candidate, "slot", "") or "")).value
            except ValueError:
                stats["skipped_invalid"] += 1
                continue
            key = str(getattr(candidate, "key", "") or "").strip()
            value = str(getattr(candidate, "value", "") or "").strip()
            if not key or not value:
                stats["skipped_invalid"] += 1
                continue

            if await store.get_by_key(tenant_id, user_id, slot_val, key, project=project):
                stats["skipped_existing"] += 1
                continue

            embedding = await self._embed(f"{key}: {value}")
            await store.upsert_protected(
                _new_memory_entry(
                    tenant_id=tenant_id,
                    user_id=user_id,
                    slot=slot_val,
                    key=key,
                    value=value,
                    confidence=min(
                        MAX_CANDIDATE_CONFIDENCE,
                        int(getattr(candidate, "confidence", 0) or 0),
                    ),
                    source="derived",
                    embedding=embedding,
                    project=project,
                )
            )
            stats["added"] += 1

        if stats["added"]:
            await self._evict_over_limit(tenant_id, user_id, project=project)
        return stats

    async def update_entry(
        self,
        tenant_id: int,
        user_id: str,
        entry_id: str,
        key: str | None = None,
        value: str | None = None,
        confidence: int | None = None,
        source: str | None = None,
        project: str = "",
    ) -> Any | None:
        store = self._require_store()
        source_val = None
        if source is not None:
            try:
                source_val = SourceType(source).value
            except ValueError:
                raise ValueError(f"invalid source: {source}") from None
        if confidence is not None:
            confidence = max(0, min(100, int(confidence)))

        embedding_set = False
        embedding = None
        if value is not None:
            target = await store.get_by_id(tenant_id, user_id, entry_id, project=project)
            if target is None:
                return None
            embedding = await self._embed(f"{key or target.item_key}: {value}")
            embedding_set = True

        return await store.update(
            tenant_id,
            user_id,
            entry_id,
            project=project,
            item_key=key,
            item_value=value,
            confidence=confidence,
            source=source_val,
            embedding=embedding,
            embedding_set=embedding_set,
        )

    async def soft_delete_entry(
        self, tenant_id: int, user_id: str, entry_id: str, project: str = ""
    ) -> dict[str, Any] | None:
        store = self._require_store()
        purge_after = await store.soft_delete(
            tenant_id,
            user_id,
            entry_id,
            project=project,
            retention_days=settings.memory_tombstone_days,
        )
        if purge_after is None:
            return None
        await store.audit_deletion(
            tenant_id,
            user_id,
            "memory.delete",
            entry_id,
            {"project": project, "purge_after": _iso(purge_after)},
        )
        return {"id": entry_id, "purge_after": _iso(purge_after)}

    async def delete_entry(
        self, tenant_id: int, user_id: str, entry_id: str, project: str = ""
    ) -> bool:
        return bool(
            await self.soft_delete_entry(
                tenant_id, user_id, entry_id, project=project
            )
        )

    async def purge_entry(
        self, tenant_id: int, user_id: str, entry_id: str, project: str = ""
    ) -> dict[str, Any]:
        store = self._require_store()
        purged = await store.purge(tenant_id, user_id, entry_id, project=project)
        remaining = await store.count_by_id(tenant_id, user_id, entry_id)
        await store.audit_deletion(
            tenant_id,
            user_id,
            "memory.purge",
            entry_id,
            {"project": project, "purged": purged, "remaining": remaining},
        )
        return {"purged": purged, "remaining": remaining}

    async def purge_expired(self, tenant_id: int, user_id: str, project: str = "") -> dict[str, Any]:
        store = self._require_store()
        purged = await store.purge_expired(tenant_id, user_id, project=project)
        remaining = await store.count_deleted(tenant_id, user_id, project=project)
        await store.audit_deletion(
            tenant_id,
            user_id,
            "memory.purge_expired",
            "",
            {"project": project, "purged": purged, "remaining": remaining},
        )
        return {"purged": purged, "remaining": remaining}

    async def pending_purge(self, tenant_id: int, user_id: str, project: str = "") -> int:
        return int(await self._require_store().count_deleted(tenant_id, user_id, project=project))

    async def move_entry_scope(
        self,
        tenant_id: int,
        user_id: str,
        entry_id: str,
        from_project: str = "",
        to_project: str = "",
    ) -> Any | None:
        store = self._require_store()
        entry = await store.get_any(tenant_id, user_id, entry_id)
        if entry is None:
            return None
        current = str(getattr(entry, "project", "") or "")
        if current != (from_project or ""):
            return None
        target = (to_project or "").strip()
        if target == current:
            return entry

        slot = _slot_value(entry.slot)
        if await store.get_by_key(
            tenant_id, user_id, slot, entry.item_key, project=target
        ):
            raise ValueError(
                f"target scope already has a memory with key '{entry.item_key}'"
            )
        try:
            return await store.move_scope(tenant_id, user_id, entry_id, current, target)
        except Exception as e:
            if "unique" in type(e).__name__.lower():
                raise ValueError(
                    f"target scope already has a memory with key '{entry.item_key}'"
                ) from None
            raise

    async def forget_by_key(
        self,
        tenant_id: int,
        user_id: str,
        item_key: str,
        slot: str | None = None,
        project: str = "",
    ) -> int:
        removed: int = await self._require_store().soft_delete_by_key(
            tenant_id,
            user_id,
            item_key,
            slot,
            project=project,
            retention_days=settings.memory_tombstone_days,
        )
        return removed

    async def clear_all(self, tenant_id: int, user_id: str, project: str = "") -> int:
        removed: int = await self._require_store().soft_delete_all(
            tenant_id,
            user_id,
            project=project,
            retention_days=settings.memory_tombstone_days,
        )
        return removed

    async def search(
        self,
        tenant_id: int,
        user_id: str,
        query: str,
        top_k: int = 10,
        slot: str | None = None,
        project: str = "",
    ) -> dict[str, Any]:
        q = (query or "").strip()
        if not q:
            raise ValueError("query is required")
        store = self._require_store()
        items = await store.list(
            tenant_id, user_id, slot=slot, project=project,
            include_global=bool(project),
        )

        qvec = await self._embed(q)
        hits: list[tuple[Any, float, float]] = []
        mode = "keyword"

        if qvec:
            mode = "semantic"
            scorer = CosineScorer(qvec)
            for item in items:
                if not item.embedding:
                    continue
                sim = scorer.score(item.embedding)
                if sim < SIMILARITY_THRESHOLD:
                    continue
                score = rerank_score(
                    sim,
                    item.confidence,
                    item.last_accessed_at,
                    item.status != "active",
                )
                hits.append((item, sim, score))
            hits.sort(key=lambda t: -t[2])
        else:
            needle = q.lower()
            for item in items:
                hay = f"{item.item_key} {item.item_value}".lower()
                if needle in hay:
                    hits.append((item, 0.0, float(item.confidence)))

        hits = hits[: max(1, int(top_k))]

        hit_ids = [h[0].id for h in hits]
        if hit_ids:
            try:
                await store.touch(hit_ids)
            except Exception as e:
                logger.warning("memory touch failed: %s", e)

        results = []
        for item, sim, score in hits:
            payload = self._entry_dict(item)
            payload["similarity"] = round(float(sim), 4)
            payload["score"] = round(float(score), 4)
            results.append(payload)

        summaries: list[dict[str, Any]] = []
        summary_mode = "empty"
        if self._summary_store is not None:
            try:
                data = await self.recall_summaries(tenant_id, user_id, q, top_k=top_k)
                summaries = data["summaries"]
                summary_mode = str(data.get("mode") or "empty")
            except Exception as e:
                logger.warning("L3 search failed (fail-soft): %s", e)

        return {
            "query": q,
            "mode": mode,
            "count": len(results),
            "results": results,
            "summaries": summaries,
            "summary_count": len(summaries),
            "summary_mode": summary_mode,
        }


    async def update_profile(
        self,
        tenant_id: int,
        user_id: str,
        slot: SlotType,
        item_key: str,
        item_value: Any,
        confidence: int = 50,
        source: SourceType = SourceType.DERIVED,
    ) -> ProfileUpdateResult:
        card = self._require_profile_card()
        result: ProfileUpdateResult = await card.upsert_item(
            tenant_id=tenant_id,
            user_id=user_id,
            slot=slot,
            item_key=item_key,
            item_value=item_value,
            confidence=confidence,
            source=source,
        )
        return result

    async def forget(
        self,
        tenant_id: int,
        user_id: str,
        slot: SlotType,
        item_key: str,
    ) -> bool:
        card = self._require_profile_card()
        removed: bool = await card.delete_item(
            tenant_id=tenant_id,
            user_id=user_id,
            slot=slot,
            item_key=item_key,
        )
        return removed


    async def save_summary(
        self,
        tenant_id: int,
        user_id: str,
        session_id: str,
        messages: list[dict[str, Any]],
        turn_start: int = 0,
        turn_end: int = 0,
    ) -> dict[str, Any]:
        if self._consolidator is None:
            raise RuntimeError("consolidator not bound; cannot save summary")
        result = await self._consolidator.consolidate(
            tenant_id, user_id, session_id, messages, turn_start, turn_end
        )
        return {
            "error": result.error or None,
            "summary": result.summary.to_dict() if result.summary else None,
            "deduplicated": result.deduplicated,
            "skipped": result.skipped,
        }

    async def list_summaries(
        self,
        tenant_id: int,
        user_id: str,
        limit: int = 50,
    ) -> dict[str, Any]:
        if self._summary_store is None:
            return {"summaries": [], "count": 0}
        items = await self._summary_store.list_active(tenant_id, user_id, limit)
        return {
            "summaries": [s.to_dict() for s in items],
            "count": len(items),
        }

    async def recall_summaries(
        self,
        tenant_id: int,
        user_id: str,
        query: str,
        top_k: int = 5,
    ) -> dict[str, Any]:
        store = self._summary_store
        if store is None:
            return {"summaries": [], "count": 0, "mode": "empty"}

        q = (query or "").strip()

        delegated = getattr(store, "recall", None)
        if delegated is not None:
            scope = Scope(tenant_id=tenant_id, user_id=user_id, session_id="")
            raw = await delegated(scope=scope, query=q, top_k=top_k)
            if not raw:
                return {"summaries": [], "count": 0, "mode": "empty"}

            def _as_dict(item: Any) -> dict[str, Any]:
                return {
                    "id": getattr(item, "id", ""),
                    "session_id": getattr(item, "session_id", ""),
                    "content": getattr(item, "content", ""),
                    "topics": list(getattr(item, "topics", None) or []),
                    "entities": dict(getattr(item, "entities", None) or {}),
                    "turn_range": list(getattr(item, "turn_range", (0, 0))),
                    "access_count": getattr(item, "access_count", 0),
                    "last_accessed_at": getattr(item, "last_accessed_at", None),
                    "created_at": getattr(item, "created_at", 0.0),
                    "score": float(getattr(item, "score", 0.0) or 0.0),
                    "has_embedding": getattr(item, "embedding", None) is not None,
                    "status": getattr(item, "status", "active"),
                }

            sources = {getattr(i, "source", "recent") for i in raw}
            mode = "semantic" if "vector" in sources else "recent"

            return {
                "summaries": [_as_dict(i) for i in raw],
                "count": len(raw),
                "mode": mode,
            }

        ordered: list[Any] = []
        if not q:
            items = await store.list_active(tenant_id, user_id, max(1, int(top_k)))
            if not items:
                return {"summaries": [], "count": 0, "mode": "empty"}
            ordered = list(items)
            mode = "recent"
        else:
            items = await store.list_active(
                tenant_id, user_id, 200, with_embedding=True
            )
            if not items:
                return {"summaries": [], "count": 0, "mode": "empty"}
            qvec = await self._embed(q)
            if qvec:
                mode = "semantic"
                model_tag = active_embedding_model()
                scorer = CosineScorer(qvec)
                scored = []
                skipped: list[Any] = []
                for item in items:
                    if not item.embedding:
                        continue
                    recorded = (item.embedding_model, item.embedding_dim)
                    if not same_vector_space(*recorded, model=model_tag, dim=len(qvec)):
                        skipped.append(recorded)
                        continue
                    sim = scorer.score(item.embedding)
                    if sim < float(settings.memory_summary_min_cosine):
                        continue
                    scored.append((item, sim))
                report_space_mismatch(skipped, model=model_tag, dim=len(qvec))
                scored.sort(key=lambda t: -t[1])
                ordered = [s[0] for s in scored[:top_k]]
            else:
                mode = "keyword"
                needle = q.lower()
                ordered = [
                    i for i in items
                    if needle in f"{i.content} {' '.join(i.topics or [])}".lower()
                ][:top_k]

        summaries = [item.to_dict() for item in ordered]
        if ordered:
            try:
                for item in ordered:
                    await self._summary_store.touch(item.id)
            except Exception as e:
                logger.warning("summary touch failed: %s", e)
        return {"summaries": summaries, "count": len(summaries), "mode": mode}

    async def recall(
        self,
        tenant_id: int,
        user_id: str,
        query: str = "",
        top_k: int = 5,
        exclude_turn_range: tuple[int, int] | None = None,
        slots: list[str] | None = None,
        project: str = "",
    ) -> RecallResult:
        profile_items: list[Any] = []
        try:
            if self._store is not None:
                profile_items = await self._store.list(
                    tenant_id, user_id, project=project,
                    include_global=bool(project),
                )
                if slots:
                    wanted = {str(s) for s in slots}
                    profile_items = [
                        i for i in profile_items if _slot_value(i.slot) in wanted
                    ]
        except Exception as e:
            logger.warning("L2 recall failed: %s", e)

        if self._profile_card is not None:
            try:
                profile_items += await self._profile_card.get_profile(
                    tenant_id, user_id
                )
            except Exception as e:
                logger.warning("L2 profile-card recall failed: %s", e)

        profile_block = self._serialize_entries(profile_items)

        summary_items: list[RecalledItem] = []
        if self._summary_store is not None and query:
            try:
                data = await self.recall_summaries(
                    tenant_id, user_id, query, top_k=top_k
                )
                for raw in data["summaries"]:
                    turn_range = tuple(raw.get("turn_range") or (0, 0))
                    if exclude_turn_range and self._is_turn_range_overlap(
                        turn_range, exclude_turn_range
                    ):
                        continue
                    summary_items.append(
                        RecalledItem(
                            id=raw.get("id", ""),
                            content=raw.get("content", ""),
                            topics=list(raw.get("topics") or []),
                            entities=dict(raw.get("entities") or {}),
                            turn_range=turn_range,
                            session_id=raw.get("session_id", ""),
                            access_count=raw.get("access_count", 0),
                            last_accessed_at=raw.get("last_accessed_at") or 0.0,
                            created_at=raw.get("created_at") or 0.0,
                            score=float(raw.get("score") or 0.0),
                        )
                    )
            except Exception as e:
                logger.warning("L3 recall failed (fail-soft, empty L3): %s", e)
                summary_items = []

        return RecallResult(
            profile_block=profile_block,
            summary_items=summary_items,
        )

    @staticmethod
    def _is_turn_range_overlap(
        range_a: tuple[int, int],
        range_b: tuple[int, int],
    ) -> bool:
        start_a, end_a = range_a
        start_b, end_b = range_b
        return start_a <= end_b and start_b <= end_a


    async def _register_conflict(
        self,
        tenant_id: int,
        user_id: str,
        slot: str,
        key: str,
        old_value: Any,
        new_value: Any,
        source: str,
        conflict_id: str | None = None,
        project: str = "",
    ) -> dict[str, Any]:
        cid = conflict_id or f"cfl_{secrets.token_urlsafe(32)}"
        record = {
            "conflict_id": cid,
            "slot": slot,
            "key": key,
            "old_value": old_value,
            "new_value": new_value,
            "source": source,
            "status": "pending",
            "tenant_id": tenant_id,
            "user_id": user_id,
            "project": project,
            "created_at": time.time(),
        }
        self._conflicts[cid] = record
        record["persisted"] = False
        if self._conflict_manager is not None:
            try:
                persisted = await self._conflict_manager.register_conflict(
                    MemoryConflict(
                        conflict_id=cid,
                        slot=SlotType(slot),
                        item_key=key,
                        old_value=old_value,
                        new_value=new_value,
                        source=SourceType(source),
                        tenant_id=tenant_id,
                        user_id=user_id,
                        created_at=record["created_at"],
                        project=project,
                    )
                )
                record["persisted"] = bool(persisted)
            except Exception as e:
                logger.warning(
                    "Failed to persist conflict %s to Redis (in-process only): %s",
                    cid,
                    e,
                )
        return record

    async def list_conflicts_shared(
        self,
        tenant_id: int,
        user_id: str,
    ) -> list[dict[str, Any]]:
        if self._conflict_manager is None:
            return self.list_conflicts(tenant_id, user_id)
        try:
            remote = await self._conflict_manager.get_pending_conflicts(
                tenant_id, user_id
            )
        except Exception as e:
            logger.warning(
                "Redis conflict list failed, falling back to local view: %s", e
            )
            return self.list_conflicts(tenant_id, user_id)

        merged: dict[str, dict[str, Any]] = {}
        for conflict in remote:
            if (
                conflict.tenant_id != tenant_id
                or conflict.user_id != user_id
            ):
                continue
            merged[conflict.conflict_id] = {
                "conflict_id": conflict.conflict_id,
                "slot": conflict.slot.value,
                "key": conflict.item_key,
                "old_value": conflict.old_value,
                "new_value": conflict.new_value,
                "source": conflict.source.value,
                "status": "pending",
                "tenant_id": conflict.tenant_id,
                "user_id": conflict.user_id,
                "project": str(getattr(conflict, "project", "") or ""),
                "created_at": conflict.created_at,
            }
        for local in self.list_conflicts(tenant_id, user_id):
            if not local.get("persisted"):
                merged.setdefault(local["conflict_id"], local)
        return list(merged.values())

    async def _load_conflict(
        self, conflict_id: str, tenant_id: int, user_id: str
    ) -> dict[str, Any] | None:
        if self._conflict_manager is None:
            return None
        try:
            c = await self._conflict_manager.get_conflict(
                conflict_id, tenant_id, user_id
            )
        except Exception as e:
            logger.warning("Failed to load conflict %s from Redis: %s", conflict_id, e)
            return None
        if (
            c is None
            or c.conflict_id != conflict_id
            or c.tenant_id != tenant_id
            or c.user_id != user_id
        ):
            return None
        return {
            "conflict_id": c.conflict_id,
            "slot": c.slot.value,
            "key": c.item_key,
            "old_value": c.old_value,
            "new_value": c.new_value,
            "source": c.source.value,
            "status": "pending",
            "tenant_id": c.tenant_id,
            "user_id": c.user_id,
            "project": str(getattr(c, "project", "") or ""),
            "created_at": c.created_at,
        }

    def list_conflicts(
        self,
        tenant_id: int,
        user_id: str,
    ) -> list[dict[str, Any]]:
        return [
            c for c in self._conflicts.values()
            if c["status"] == "pending"
            and c["tenant_id"] == tenant_id
            and c["user_id"] == user_id
        ]

    @staticmethod
    def _conflict_matches_scope(
        record: dict[str, Any] | None, conflict_id: str, tenant_id: int, user_id: str
    ) -> bool:
        return (
            record is not None
            and tenant_id is not None
            and bool(user_id)
            and record.get("conflict_id") == conflict_id
            and record.get("tenant_id") == tenant_id
            and record.get("user_id") == user_id
        )

    async def resolve_conflict(
        self,
        conflict_id: str,
        tenant_id: int,
        user_id: str,
        resolution: str,
        manual_value: Any = None,
    ) -> dict[str, Any]:
        if resolution == "use_new":
            resolution = "adopt_new"
        if resolution not in ("keep_old", "adopt_new", "manual"):
            raise ValueError("invalid resolution: must be keep_old, adopt_new or manual")

        record = self._conflicts.get(conflict_id)
        if record is None and self._conflict_manager is not None:
            record = await self._load_conflict(conflict_id, tenant_id, user_id)
        if not self._conflict_matches_scope(record, conflict_id, tenant_id, user_id):
            raise ValueError(f"conflict not found: {conflict_id}")
        assert record is not None

        store = self._require_store()
        if resolution == "keep_old":
            resolved_value = record["old_value"]
        elif resolution == "adopt_new":
            resolved_value = record["new_value"]
        else:
            resolved_value = manual_value

        target = await store.get_by_key(
            record["tenant_id"],
            record["user_id"],
            record["slot"],
            record["key"],
            project=str(record.get("project") or ""),
        )
        if target is not None:
            embedding = await self._embed(f"{record['key']}: {resolved_value}")
            await store.update(
                record["tenant_id"],
                record["user_id"],
                target.id,
                project=str(record.get("project") or ""),
                item_value=resolved_value,
                confidence=100,
                source="user_confirmed",
                embedding=embedding,
                embedding_set=True,
            )

        record["status"] = "resolved"
        record["resolution"] = resolution
        record["resolved_value"] = resolved_value
        self._conflicts.pop(conflict_id, None)

        if self._conflict_manager is not None:
            try:
                await self._conflict_manager.resolve_conflict(
                    conflict_id,
                    tenant_id,
                    user_id,
                    "use_new" if resolution == "adopt_new" else resolution,
                    manual_value,
                )
            except Exception as e:
                logger.warning(
                    "Failed to drop conflict %s from Redis: %s", conflict_id, e
                )

        logger.info("Conflict %s resolved: %s", conflict_id, resolution)
        return {
            "conflict_id": conflict_id,
            "status": "resolved",
            "resolution": resolution,
            "resolved_value": resolved_value,
            "slot": record["slot"],
            "key": record["key"],
        }

    async def delete_conflict(
        self, conflict_id: str, tenant_id: int, user_id: str
    ) -> bool:
        record = self._conflicts.get(conflict_id)
        if record is None and self._conflict_manager is not None:
            record = await self._load_conflict(conflict_id, tenant_id, user_id)
        if not self._conflict_matches_scope(record, conflict_id, tenant_id, user_id):
            return False

        local = self._conflicts.pop(conflict_id, None) is not None
        if self._conflict_manager is not None:
            try:
                remote = await self._conflict_manager.delete_conflict(
                    conflict_id, tenant_id, user_id
                )
                return bool(remote or local)
            except Exception as e:
                logger.warning(
                    "Failed to drop conflict %s from Redis: %s", conflict_id, e
                )
        return local


    async def maybe_schedule_organize(
        self, tenant_id: int, user_id: str, project: str = ""
    ) -> bool:
        if not settings.memory_organize_auto or self._store is None:
            return False

        key = (tenant_id, user_id, project)
        meta = self._organize_meta.setdefault(key, {"turns": 0, "last_at": 0.0})
        meta["turns"] = int(meta.get("turns", 0)) + 1

        try:
            entries = await self._store.count(tenant_id, user_id, project=project)
        except Exception as e:
            logger.warning("organize scheduler: count failed: %s", e)
            return False

        interval = int(getattr(settings, "memory_organize_interval_seconds", 0) or 0)
        last_at = float(meta.get("last_at") or 0.0)
        due = (
            entries >= int(settings.memory_organize_min_entries)
            or meta["turns"] >= int(settings.memory_organize_min_turns)
            or (interval > 0 and last_at > 0 and (time.time() - last_at) >= interval)
        )
        if not due:
            return False

        result = await self.start_organize(tenant_id, user_id, project)
        if not result.get("started"):
            return False

        meta["turns"] = 0
        meta["last_at"] = time.time()
        logger.info(
            "organize scheduled automatically: tenant=%s user=%s project=%r entries=%d",
            tenant_id,
            user_id,
            project,
            entries,
        )
        return True

    async def organize_now(
        self, tenant_id: int, user_id: str, project: str = ""
    ) -> OrganizeResult:
        store = self._require_store()
        result = OrganizeResult()
        items = await store.list(
            tenant_id, user_id, include_archived=False, project=project
        )

        for item in items:
            if item.embedding:
                continue
            vec = await self._embed(f"{item.item_key}: {item.item_value}")
            if vec is None:
                continue
            try:
                await store.update(
                    tenant_id, user_id, item.id,
                    project=project,
                    embedding=vec, embedding_set=True,
                )
                item.embedding = vec
                result.backfilled += 1
            except Exception as e:
                result.errors.append(f"backfill {item.id}: {e}")

        victims, survivors = await asyncio.to_thread(_plan_near_duplicate_merge, items)
        for victim in victims:
            try:
                await store.delete(tenant_id, user_id, victim.id, project=project)
                result.merged += 1
            except Exception as e:
                result.errors.append(f"merge {victim.id}: {e}")

        now = datetime.now(UTC)
        for item in survivors:
            if item.confidence >= 60:
                continue
            ref = item.last_accessed_at or item.updated_at or item.created_at
            if not isinstance(ref, datetime):
                continue
            if ref.tzinfo is None:
                ref = ref.replace(tzinfo=UTC)
            if (now - ref).days <= settings.memory_archive_days:
                continue
            try:
                await store.archive(item.id)
                result.archived += 1
            except Exception as e:
                result.errors.append(f"archive {item.id}: {e}")

        result.evicted = await self._evict_over_limit(
            tenant_id, user_id, project=project
        )
        return result

    async def start_organize(
        self,
        tenant_id: int,
        user_id: str,
        project: str = "",
    ) -> dict[str, Any]:
        key = (tenant_id, user_id, project)
        task = self._organize_tasks.get(key)
        if task is not None and not task.done():
            return {
                "started": False,
                "reason": "already_running",
                "status": self.organize_status(tenant_id, user_id, project),
            }

        self._organize_state[key] = {
            "running": True,
            "started_at": time.time(),
            "finished_at": None,
            "result": None,
            "error": None,
        }
        self._organize_tasks[key] = asyncio.create_task(
            self._run_organize(tenant_id, user_id, project)
        )
        return {
            "started": True,
            "status": self.organize_status(tenant_id, user_id, project),
        }

    async def _run_organize(
        self, tenant_id: int, user_id: str, project: str = ""
    ) -> None:
        key = (tenant_id, user_id, project)
        state = self._organize_state.setdefault(key, {})
        try:
            result = await self.organize_now(tenant_id, user_id, project=project)
            state.update(
                {
                    "running": False,
                    "finished_at": time.time(),
                    "result": {
                        "backfilled": result.backfilled,
                        "merged": result.merged,
                        "archived": result.archived,
                        "evicted": result.evicted,
                        "errors": result.errors,
                    },
                }
            )
        except Exception as e:
            logger.error("organize failed: %s", e)
            state.update(
                {"running": False, "finished_at": time.time(), "error": str(e)}
            )

    def organize_status(
        self, tenant_id: int, user_id: str, project: str = ""
    ) -> dict[str, Any]:
        state = self._organize_state.get((tenant_id, user_id, project), {})
        return {
            "running": bool(state.get("running", False)),
            "started_at": state.get("started_at"),
            "finished_at": state.get("finished_at"),
            "result": state.get("result"),
            "error": state.get("error"),
        }


    async def _find_near_duplicate(
        self,
        tenant_id: int,
        user_id: str,
        embedding: list[float],
        exclude_key: str | None = None,
        slot: str | None = None,
        project: str = "",
    ) -> Any | None:
        try:
            items = await self._require_store().list(
                tenant_id, user_id, include_archived=False, slot=slot, project=project
            )
        except Exception:
            return None
        scorer = CosineScorer(embedding)
        for item in items:
            if exclude_key is not None and item.item_key == exclude_key:
                continue
            if not item.embedding:
                continue
            if scorer.score(item.embedding) > NEAR_DUPLICATE_THRESHOLD:
                return item
        return None

    async def _evict_over_limit(
        self, tenant_id: int, user_id: str, project: str = ""
    ) -> int:
        store = self._require_store()
        limit = int(getattr(settings, "memory_profile_max_items", 0) or 0)
        if limit <= 0:
            return 0
        items = await store.list_evictable(tenant_id, user_id, project=project)
        overflow = len(items) - limit
        if overflow <= 0:
            return 0

        def eviction_rank(item: Any) -> tuple[Any, ...]:
            confirmed = 1 if _source_value(item.source) == "user_confirmed" else 0
            return (
                confirmed,
                item.confidence,
                recency_decay(item.last_accessed_at),
            )

        victims = sorted(items, key=eviction_rank)[:overflow]
        evicted = 0
        for victim in victims:
            try:
                await store.delete(tenant_id, user_id, victim.id, project=project)
                evicted += 1
            except Exception as e:
                logger.warning("evict failed for %s: %s", victim.id, e)
        return evicted

    _PROFILE_BLOCK_MAX_BYTES = 1500

    @staticmethod
    def _injection_rank(item: Any) -> tuple[int, int, float]:
        confirmed = (
            0 if _source_value(getattr(item, "source", "")) == "user_confirmed" else 1
        )
        confidence = int(getattr(item, "confidence", 0) or 0)
        last_used = float(getattr(item, "last_accessed_at", 0.0) or 0.0)
        return (confirmed, -confidence, -last_used)

    @classmethod
    def _serialize_entries(cls, items: list[Any]) -> str:
        if not items:
            return "暂无用户档案信息"
        parts: list[str] = []
        used = 0
        omitted = 0
        for item in sorted(items, key=cls._injection_rank):
            slot = _slot_value(item.slot)
            source = _source_value(item.source)
            tag = "✓" if source == "user_confirmed" else "◇"
            line = (
                f"- {tag} [{slot}] {item.item_key}: {item.item_value} "
                f"(置信度:{item.confidence}%)"
            )
            size = len(line.encode("utf-8")) + 1
            if used + size > cls._PROFILE_BLOCK_MAX_BYTES:
                omitted += 1
                continue
            parts.append(line)
            used += size
        text = "\n".join(parts)
        if omitted:
            logger.info("Profile block budget reached, %d entries omitted", omitted)
            text += f"\n... (另有 {omitted} 条记忆未注入，可用 memory_search 检索)"
        return text

    @staticmethod
    def _serialize_profile(items: list[ProfileItem]) -> str:
        if not items:
            return "暂无用户档案信息"
        parts = []
        for item in items:
            source_tag = "✓" if item.source == SourceType.USER_CONFIRMED else "◇"
            confirmed_tag = " [已确认]" if item.confirmed_at else ""
            parts.append(
                f"- {source_tag} [{item.slot.value}] {item.item_key}: {item.item_value} "
                f"(置信度:{item.confidence}%){confirmed_tag}"
            )
        text = "\n".join(parts)
        if len(text.encode("utf-8")) > 1500:
            text = text[:1400] + "\n... (已截断)"
        return text


    async def _enqueue_consolidate(
        self,
        tenant_id: int,
        user_id: str,
        session_id: str,
        turn_count: int,
    ) -> None:
        if not self._producer:
            return
        try:
            await self._producer.enqueue(
                task_type="memory_consolidate",
                tenant_id=tenant_id,
                payload={
                    "session_id": session_id,
                    "user_id": user_id,
                    "turn_count": turn_count,
                    "trigger": "turn_complete",
                },
                priority=0,
            )
        except Exception as e:
            logger.warning("Failed to enqueue consolidate task: %s", e)

    async def _enqueue_rollup(
        self,
        tenant_id: int,
        user_id: str,
        session_id: str,
    ) -> None:
        if not self._producer:
            return
        try:
            await self._producer.enqueue(
                task_type="memory_rollup",
                tenant_id=tenant_id,
                payload={
                    "session_id": session_id,
                    "user_id": user_id,
                    "trigger": "session_end",
                },
                priority=1,
            )
        except Exception as e:
            logger.warning("Failed to enqueue rollup task: %s", e)


def _new_memory_entry(
    tenant_id: int,
    user_id: str,
    slot: str,
    key: str,
    value: str,
    confidence: int,
    source: str,
    embedding: list[float] | None,
    project: str = "",
) -> Any:
    from app.memory.layers import MemoryEntry

    return MemoryEntry(
        id=new_entry_id(),
        tenant_id=tenant_id,
        user_id=user_id,
        slot=slot,
        item_key=key,
        item_value=value,
        confidence=confidence,
        source=source,
        embedding=embedding,
        access_count=0,
        last_accessed_at=None,
        status="active",
        created_at=None,
        updated_at=None,
        project=project,
    )


def _plan_near_duplicate_merge(items: list[Any]) -> tuple[list[Any], list[Any]]:
    units = [unit_vector(item.embedding) if item.embedding else None for item in items]
    survivors: list[int] = []
    victims: list[Any] = []

    for idx, item in enumerate(items):
        unit = units[idx]
        if unit is None:
            survivors.append(idx)
            continue
        duplicate_pos: int | None = None
        for kept_pos in survivors:
            kept_unit = units[kept_pos]
            if kept_unit is None:
                continue
            if dot_product(unit, kept_unit) <= NEAR_DUPLICATE_THRESHOLD:
                continue
            duplicate_pos = kept_pos
            break
        if duplicate_pos is None:
            survivors.append(idx)
            continue
        if item.confidence > items[duplicate_pos].confidence:
            victims.append(items[duplicate_pos])
            survivors = [p for p in survivors if p != duplicate_pos]
            survivors.append(idx)
        else:
            victims.append(item)

    return victims, [items[p] for p in survivors]



_memory_service_instance: MemoryService | None = None

_memory_init_error: str | None = None


def set_memory_init_error(reason: str | None) -> None:
    global _memory_init_error
    _memory_init_error = reason


def get_memory_init_error() -> str | None:
    return _memory_init_error


def set_memory_service(svc: MemoryService) -> None:
    global _memory_service_instance
    _memory_service_instance = svc
    logger.info("MemoryService instance set globally")


def get_memory_service() -> MemoryService | None:
    return _memory_service_instance


def get_service() -> MemoryService | None:
    return _memory_service_instance


def create_memory_service(redis: Any = None, pool: Any = None) -> MemoryService:
    store = None
    profile_card = None
    if pool is not None:
        from app.memory.profile import ProfileStore

        store = ProfileStore(pool)
    if redis is not None:
        profile_card = ProfileCard(redis)
    return MemoryService(
        store=store,
        profile_card=profile_card,
        session_meta_store=SessionMetaStore(),
    )
