from __future__ import annotations

import json
import logging
import time
from datetime import UTC
from typing import Any

import redis.asyncio as aioredis

from app.db import get_pool
from app.memory.conflict_manager import ConflictManager
from app.memory.layers import ConflictRef, ProfileItem, ProfileUpdateResult, SlotType, SourceType
from app.redis_keys import rkey

logger = logging.getLogger(__name__)


CACHE_TTL = 60
ARCHIVE_THRESHOLD_DAYS = 180
MAX_ITEMS_LIMIT = 200


class ProfileCard:

    def __init__(
        self,
        redis: aioredis.Redis | None = None,
        conflict_manager: ConflictManager | None = None,
    ):
        self._redis = redis
        self._pool = get_pool()
        self._conflict_manager = conflict_manager or ConflictManager(redis)


    @staticmethod
    def _cache_key(tenant_id: int, user_id: str) -> str:
        return rkey(f"memory:profile:{tenant_id}:{user_id}")


    async def get_profile(self, tenant_id: int, user_id: str) -> list[ProfileItem]:
        cache_key = self._cache_key(tenant_id, user_id)

        if self._redis is not None:
            try:
                cached = await self._redis.get(cache_key)
                if cached:
                    try:
                        data = json.loads(cached)
                        return [ProfileItem(**item) for item in data]
                    except (json.JSONDecodeError, TypeError) as e:
                        logger.warning(
                            "Failed to parse cached profile for user %s: %s", user_id, e
                        )
                        await self._redis.delete(cache_key)
            except Exception as e:
                logger.warning("Redis cache read failed for user %s: %s", user_id, e)

        items = await self._fetch_from_db(tenant_id, user_id)

        if items and self._redis is not None:
            try:
                await self._redis.setex(
                    cache_key,
                    CACHE_TTL,
                    json.dumps([self._item_to_dict(item) for item in items]),
                )
            except Exception as e:
                logger.warning("Failed to cache profile for user %s: %s", user_id, e)

        return items

    async def _fetch_from_db(self, tenant_id: int, user_id: str) -> list[ProfileItem]:
        query = """
            SELECT slot, item_key, item_value, confidence, source,
                   version, confirmed_at, last_referenced_at,
                   created_at, updated_at
            FROM user_memory_profile
            WHERE tenant_id = $1 AND user_id = $2
            ORDER BY slot, item_key
        """
        rows = await self._pool.fetch(query, tenant_id, user_id)
        return [
            ProfileItem(
                slot=SlotType(row["slot"]),
                item_key=row["item_key"],
                item_value=row["item_value"],
                confidence=row["confidence"],
                source=SourceType(row["source"]),
                version=row["version"],
                confirmed_at=(
                    row["confirmed_at"].timestamp() if row["confirmed_at"] else None
                ),
                last_referenced_at=(
                    row["last_referenced_at"].timestamp()
                    if row["last_referenced_at"]
                    else None
                ),
                created_at=row["created_at"].timestamp(),
                updated_at=row["updated_at"].timestamp(),
            )
            for row in rows
        ]


    async def upsert_item(
        self,
        tenant_id: int,
        user_id: str,
        slot: SlotType,
        item_key: str,
        item_value: Any,
        confidence: int = 50,
        source: SourceType = SourceType.DERIVED,
    ) -> ProfileUpdateResult:
        from app.memory.retention_guard import memory_writes_allowed

        if not memory_writes_allowed():
            return ProfileUpdateResult(success=False, item=None)
        now = time.time()

        existing = await self._get_item(tenant_id, user_id, slot, item_key)

        should_block, conflict_event = (
            await self._conflict_manager.detect_and_handle_conflict(
                tenant_id=tenant_id,
                user_id=user_id,
                slot=slot,
                item_key=item_key,
                new_value=item_value,
                new_source=source,
                existing_item=existing,
            )
        )

        if should_block and conflict_event:
            conflict = ConflictRef(
                conflict_id=conflict_event.conflict_id,
                slot=conflict_event.slot,
                item_key=conflict_event.item_key,
                old_value=conflict_event.old_value,
                new_value=conflict_event.new_value,
                old_source=SourceType(
                    SourceType.USER_CONFIRMED.value
                ),
                old_confirmed_at=existing.confirmed_at if existing else None,
            )
            return ProfileUpdateResult(
                success=False,
                item=existing,
                conflict=conflict,
            )

        if existing:
            new_version = existing.version + 1
            await self._update_item(
                tenant_id,
                user_id,
                slot,
                item_key,
                item_value,
                confidence,
                source,
                new_version,
                now,
            )
        else:
            await self._insert_item(
                tenant_id,
                user_id,
                slot,
                item_key,
                item_value,
                confidence,
                source,
                now,
            )

        await self._invalidate_cache(tenant_id, user_id)

        updated = await self._get_item(tenant_id, user_id, slot, item_key)
        return ProfileUpdateResult(success=True, item=updated)


    async def delete_item(
        self,
        tenant_id: int,
        user_id: str,
        slot: SlotType,
        item_key: str,
    ) -> bool:
        query = """
            DELETE FROM user_memory_profile
            WHERE tenant_id = $1 AND user_id = $2 AND slot = $3 AND item_key = $4
        """
        result = await self._pool.execute(
            query, tenant_id, user_id, slot.value, item_key
        )

        await self._invalidate_cache(tenant_id, user_id)
        return "DELETE 1" in result


    async def archive_low_confidence(self) -> int:
        threshold_timestamp = time.time() - (ARCHIVE_THRESHOLD_DAYS * 24 * 3600)

        query = """
            DELETE FROM user_memory_profile
            WHERE (last_referenced_at IS NULL OR last_referenced_at < $1)
              AND confidence < 50
              AND source != 'user_confirmed'
        """
        result = await self._pool.execute(query, threshold_timestamp)
        deleted_count = 0
        if "DELETE " in result:
            try:
                deleted_count = int(result.split(" ")[1])
            except (IndexError, ValueError):
                pass

        logger.info("Archived %d low-confidence profile entries", deleted_count)
        return deleted_count


    async def evict_over_limit(self, tenant_id: int | None = None) -> int:
        overloaded_query = """
            SELECT tenant_id, user_id, COUNT(*) as cnt
            FROM user_memory_profile
            WHERE ($1::text IS NULL OR tenant_id = $1)
            AND source != 'user_confirmed'
            GROUP BY tenant_id, user_id
            HAVING COUNT(*) > $2
        """
        overloaded_users = await self._pool.fetch(
            overloaded_query, tenant_id, MAX_ITEMS_LIMIT
        )

        total_evicted = 0

        for user in overloaded_users:
            tid = user["tenant_id"]
            uid = user["user_id"]
            excess = user["cnt"] - MAX_ITEMS_LIMIT

            evict_query = """
                DELETE FROM user_memory_profile
                WHERE tenant_id = $1 AND user_id = $2
                  AND source != 'user_confirmed'
                  AND ctid IN (
                    SELECT ctid FROM user_memory_profile
                    WHERE tenant_id = $1 AND user_id = $2
                      AND source != 'user_confirmed'
                    ORDER BY confidence *
                      CASE
                        WHEN last_referenced_at IS NULL THEN 0
                        ELSE EXTRACT(EPOCH FROM last_referenced_at)
                      END ASC
                    LIMIT $3
                  )
                RETURNING item_key
            """
            try:
                await self._pool.fetch(evict_query, tid, uid, excess)
                total_evicted += excess
                await self._invalidate_cache(tid, uid)
            except Exception as e:
                logger.error("Failed to evict entries for user %s: %s", uid, e)

        logger.info("Evicted %d profile entries over limit", total_evicted)
        return total_evicted


    async def _get_item(
        self,
        tenant_id: int,
        user_id: str,
        slot: SlotType,
        item_key: str,
    ) -> ProfileItem | None:
        slot_value = slot.value if isinstance(slot, SlotType) else slot
        query = """
            SELECT slot, item_key, item_value, confidence, source,
                   version, confirmed_at, last_referenced_at,
                   created_at, updated_at
            FROM user_memory_profile
            WHERE tenant_id = $1 AND user_id = $2
              AND slot = $3 AND item_key = $4
        """
        row = await self._pool.fetchrow(query, tenant_id, user_id, slot_value, item_key)
        if not row:
            return None
        return ProfileItem(
            slot=SlotType(row["slot"]),
            item_key=row["item_key"],
            item_value=row["item_value"],
            confidence=row["confidence"],
            source=SourceType(row["source"]),
            version=row["version"],
            confirmed_at=(
                row["confirmed_at"].timestamp() if row["confirmed_at"] else None
            ),
            last_referenced_at=(
                row["last_referenced_at"].timestamp()
                if row["last_referenced_at"]
                else None
            ),
            created_at=row["created_at"].timestamp(),
            updated_at=row["updated_at"].timestamp(),
        )

    async def _insert_item(
        self,
        tenant_id: int,
        user_id: str,
        slot: SlotType,
        item_key: str,
        item_value: Any,
        confidence: int,
        source: SourceType,
        now: float,
    ) -> None:
        from datetime import datetime

        now_ts = datetime.fromtimestamp(now, tz=UTC)

        query = """
            INSERT INTO user_memory_profile
                (tenant_id, user_id, slot, item_key, item_value,
                 confidence, source, version, confirmed_at,
                 last_referenced_at, created_at, updated_at)
            VALUES ($1, $2, $3, $4, $5, $6, $7, 1,
                    CASE WHEN $7 = 'user_confirmed' THEN $8 ELSE NULL END,
                    NULL, $8, $8)
        """
        await self._pool.execute(
            query,
            tenant_id,
            user_id,
            slot.value if isinstance(slot, SlotType) else slot,
            item_key,
            (
                json.dumps(item_value)
                if not isinstance(item_value, (str, int, float, bool))
                else item_value
            ),
            confidence,
            source.value if isinstance(source, SourceType) else source,
            now_ts,
        )

    async def _update_item(
        self,
        tenant_id: int,
        user_id: str,
        slot: SlotType,
        item_key: str,
        item_value: Any,
        confidence: int,
        source: SourceType,
        new_version: int,
        now: float,
    ) -> None:
        from datetime import datetime

        now_ts = datetime.fromtimestamp(now, tz=UTC)

        query = """
            UPDATE user_memory_profile
            SET item_value = $5,
                confidence = $6,
                source = $7,
                version = $8,
                confirmed_at = CASE
                    WHEN $7 = 'user_confirmed' THEN $9
                    ELSE confirmed_at
                END,
                updated_at = $9
            WHERE tenant_id = $1 AND user_id = $2
              AND slot = $3 AND item_key = $4
        """
        await self._pool.execute(
            query,
            tenant_id,
            user_id,
            slot.value if isinstance(slot, SlotType) else slot,
            item_key,
            (
                json.dumps(item_value)
                if not isinstance(item_value, (str, int, float, bool))
                else item_value
            ),
            confidence,
            source.value if isinstance(source, SourceType) else source,
            new_version,
            now_ts,
        )

    async def _invalidate_cache(self, tenant_id: int, user_id: str) -> None:
        if self._redis is not None:
            cache_key = self._cache_key(tenant_id, user_id)
            await self._redis.delete(cache_key)

    @staticmethod
    def _item_to_dict(item: ProfileItem) -> dict[str, Any]:
        slot_val = item.slot.value if isinstance(item.slot, SlotType) else item.slot
        source_val = (
            item.source.value if isinstance(item.source, SourceType) else item.source
        )
        return {
            "slot": slot_val,
            "item_key": item.item_key,
            "item_value": item.item_value,
            "confidence": item.confidence,
            "source": source_val,
            "version": item.version,
            "confirmed_at": item.confirmed_at,
            "last_referenced_at": item.last_referenced_at,
            "created_at": item.created_at,
            "updated_at": item.updated_at,
        }
