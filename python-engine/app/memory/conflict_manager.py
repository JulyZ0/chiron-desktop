from __future__ import annotations

import json
import logging
import secrets
import time
from typing import Any

import redis.asyncio as aioredis

from app.memory.conflict_audit import (
    EVENT_DETECTED,
    EVENT_DISMISSED,
    EVENT_RESOLVED,
    ConflictAuditor,
    NullConflictAuditor,
)
from app.memory.layers import MemoryConflict, ProfileItem, SlotType, SourceType
from app.redis_keys import rkey

logger = logging.getLogger(__name__)


PENDING_CONFIRMATION_TTL = 604800
AUTO_WRITE_THRESHOLD = 2


class ConflictManager:

    def __init__(
        self,
        redis: aioredis.Redis | None = None,
        auditor: ConflictAuditor | None = None,
    ):
        self._redis = redis
        self._auditor: ConflictAuditor = auditor or NullConflictAuditor()

    def _require_redis(self) -> aioredis.Redis:
        redis = self._redis
        if redis is None:
            raise RuntimeError("ConflictManager: Redis unavailable")
        return redis

    async def _audit(
        self,
        event: str,
        conflict: dict[str, Any],
        *,
        actor_tenant_id: int | None = None,
        actor_user_id: str | None = None,
    ) -> None:
        owner_tenant_id = conflict.get("tenant_id")
        owner_user_id = conflict.get("user_id")
        audit_record = {
            **conflict,
            "tenant_id": owner_tenant_id if actor_tenant_id is None else actor_tenant_id,
            "user_id": owner_user_id if actor_user_id is None else actor_user_id,
            "actor_tenant_id": (
                owner_tenant_id if actor_tenant_id is None else actor_tenant_id
            ),
            "actor_user_id": owner_user_id if actor_user_id is None else actor_user_id,
            "owner_tenant_id": owner_tenant_id,
            "owner_user_id": owner_user_id,
        }
        try:
            await self._auditor.record(event, audit_record)
        except Exception as e:  # noqa: BLE001
            logger.warning("Conflict auditor failed (%s): %s", event, e)

    @staticmethod
    def _matches_scope(
        conflict: dict[str, Any], tenant_id: int, user_id: str
    ) -> bool:
        return (
            tenant_id is not None
            and bool(user_id)
            and conflict.get("tenant_id") == tenant_id
            and conflict.get("user_id") == user_id
        )

    async def _load_scoped_conflict(
        self, conflict_id: str, tenant_id: int, user_id: str
    ) -> dict[str, Any] | None:
        redis = self._require_redis()
        data = await redis.get(self._pending_key(conflict_id))
        if not data:
            return None
        try:
            conflict = json.loads(data)
        except (json.JSONDecodeError, UnicodeDecodeError):
            return None
        if (
            not isinstance(conflict, dict)
            or conflict.get("conflict_id") != conflict_id
            or not self._matches_scope(conflict, tenant_id, user_id)
        ):
            return None
        return conflict


    @staticmethod
    def _pending_key(conflict_id: str) -> str:
        return rkey(f"memory:conflict:pending:{conflict_id}")

    @staticmethod
    def _pending_list_key(tenant_id: int, user_id: str) -> str:
        return rkey(f"memory:conflict:pending_list:{tenant_id}:{user_id}")

    @staticmethod
    def _derived_count_key(
        tenant_id: int, user_id: str, slot: str, item_key: str
    ) -> str:
        return rkey(
            f"memory:conflict:derived_count:{tenant_id}:{user_id}:{slot}:{item_key}"
        )


    async def register_conflict(self, conflict: MemoryConflict) -> bool:
        if self._redis is None:
            return False
        await self._store_pending_confirmation(conflict)
        return True

    async def detect_and_handle_conflict(
        self,
        tenant_id: int,
        user_id: str,
        slot: SlotType,
        item_key: str,
        new_value: Any,
        new_source: SourceType,
        existing_item: ProfileItem | None,
    ) -> tuple[bool, MemoryConflict | None]:
        if not existing_item:
            return False, None

        if self._redis is None:
            logger.debug(
                "Conflict manager disabled (Redis unavailable), allowing write for %s:%s",
                slot,
                item_key,
            )
            return False, None

        if (
            existing_item.source == SourceType.USER_CONFIRMED
            and new_source != SourceType.USER_CONFIRMED
        ):
            if new_source == SourceType.DERIVED:
                count = await self._increment_derived_count(
                    tenant_id, user_id, slot.value, item_key
                )
                if count >= AUTO_WRITE_THRESHOLD:
                    logger.info(
                        "Derived auto-write triggered for %s:%s "
                        "(count=%d, tenant=%s, user=%s)",
                        slot,
                        item_key,
                        count,
                        tenant_id,
                        user_id,
                    )
                    return False, None

            conflict = self._create_conflict_event(
                tenant_id=tenant_id,
                user_id=user_id,
                slot=slot,
                item_key=item_key,
                old_value=existing_item.item_value,
                new_value=new_value,
                old_source=existing_item.source,
                new_source=new_source,
                old_confirmed_at=existing_item.confirmed_at,
            )
            await self._store_pending_confirmation(conflict)
            logger.info(
                "Conflict detected and stored: %s (slot=%s, key=%s)",
                conflict.conflict_id,
                slot,
                item_key,
            )
            return True, conflict

        return False, None

    def _create_conflict_event(
        self,
        tenant_id: int,
        user_id: str,
        slot: SlotType,
        item_key: str,
        old_value: Any,
        new_value: Any,
        old_source: SourceType,
        new_source: SourceType,
        old_confirmed_at: float | None,
    ) -> MemoryConflict:
        now = time.time()
        conflict_id = f"conf_{secrets.token_urlsafe(32)}"

        return MemoryConflict(
            conflict_id=conflict_id,
            slot=slot,
            item_key=item_key,
            old_value=old_value,
            new_value=new_value,
            source=new_source,
            tenant_id=tenant_id,
            user_id=user_id,
            created_at=now,
        )


    async def _store_pending_confirmation(self, conflict: MemoryConflict) -> None:
        conflict_data = {
            "conflict_id": conflict.conflict_id,
            "slot": conflict.slot.value,
            "item_key": conflict.item_key,
            "old_value": conflict.old_value,
            "new_value": conflict.new_value,
            "source": conflict.source.value,
            "tenant_id": conflict.tenant_id,
            "user_id": conflict.user_id,
            "created_at": conflict.created_at,
            "project": conflict.project,
        }
        redis = self._require_redis()
        key = self._pending_key(conflict.conflict_id)
        await redis.setex(key, PENDING_CONFIRMATION_TTL, json.dumps(conflict_data))

        list_key = self._pending_list_key(conflict.tenant_id, conflict.user_id)
        await redis.sadd(list_key, conflict.conflict_id)
        await redis.expire(list_key, PENDING_CONFIRMATION_TTL)

        await self._audit(EVENT_DETECTED, conflict_data)

    async def _increment_derived_count(
        self,
        tenant_id: int,
        user_id: str,
        slot: str,
        item_key: str,
    ) -> int:
        redis = self._require_redis()
        key = self._derived_count_key(tenant_id, user_id, slot, item_key)
        count = await redis.incr(key)
        await redis.expire(key, PENDING_CONFIRMATION_TTL)
        return count


    async def get_pending_conflicts(
        self,
        tenant_id: int,
        user_id: str,
    ) -> list[MemoryConflict]:
        redis = self._require_redis()
        list_key = self._pending_list_key(tenant_id, user_id)
        conflict_ids = await redis.smembers(list_key)

        conflicts = []
        for cid in conflict_ids:
            if isinstance(cid, bytes):
                cid = cid.decode("utf-8")
            key = self._pending_key(cid)
            data = await redis.get(key)
            if data:
                try:
                    item = json.loads(data)
                    if (
                        not isinstance(item, dict)
                        or item.get("conflict_id") != cid
                        or not self._matches_scope(item, tenant_id, user_id)
                    ):
                        continue
                    conflicts.append(
                        MemoryConflict(
                            conflict_id=item["conflict_id"],
                            slot=SlotType(item["slot"]),
                            item_key=item["item_key"],
                            old_value=item["old_value"],
                            new_value=item["new_value"],
                            source=SourceType(item["source"]),
                            tenant_id=item["tenant_id"],
                            user_id=item["user_id"],
                            created_at=item["created_at"],
                            project=str(item.get("project") or ""),
                        )
                    )
                except (json.JSONDecodeError, UnicodeDecodeError, KeyError, TypeError, ValueError) as e:
                    logger.warning("Failed to parse conflict %s: %s", cid, e)

        return conflicts

    async def resolve_conflict(
        self,
        conflict_id: str,
        tenant_id: int,
        user_id: str,
        resolution: str,
        manual_value: Any | None = None,
    ) -> tuple[bool, dict[str, Any] | None]:
        key = self._pending_key(conflict_id)
        conflict = await self._load_scoped_conflict(conflict_id, tenant_id, user_id)
        if conflict is None:
            logger.warning("Conflict %s not found", conflict_id)
            return False, None

        if resolution == "keep_old":
            final_value = conflict["old_value"]
        elif resolution == "use_new":
            final_value = conflict["new_value"]
        elif resolution == "manual":
            if manual_value is None:
                return False, {
                    "error": "manual_value is required for manual resolution"
                }
            final_value = manual_value
        else:
            return False, {"error": f"Unknown resolution: {resolution}"}

        redis = self._require_redis()
        await redis.delete(key)
        list_key = self._pending_list_key(conflict["tenant_id"], conflict["user_id"])
        await redis.srem(list_key, conflict_id)

        logger.info(
            "Conflict %s resolved: %s → %s",
            conflict_id,
            resolution,
            final_value,
        )
        await self._audit(
            EVENT_RESOLVED,
            {**conflict, "resolution": resolution, "final_value": final_value},
            actor_tenant_id=tenant_id,
            actor_user_id=user_id,
        )

        return True, {
            "conflict_id": conflict_id,
            "final_value": final_value,
            "resolution": resolution,
            "slot": conflict["slot"],
            "item_key": conflict["item_key"],
        }

    async def delete_conflict(
        self, conflict_id: str, tenant_id: int, user_id: str
    ) -> bool:
        key = self._pending_key(conflict_id)
        conflict = await self._load_scoped_conflict(conflict_id, tenant_id, user_id)
        if conflict is None:
            return False

        redis = self._require_redis()
        await redis.delete(key)
        list_key = self._pending_list_key(conflict["tenant_id"], conflict["user_id"])
        await redis.srem(list_key, conflict_id)

        logger.info("Conflict %s deleted (user denied)", conflict_id)
        await self._audit(
            EVENT_DISMISSED,
            conflict,
            actor_tenant_id=tenant_id,
            actor_user_id=user_id,
        )
        return True

    async def get_conflict(
        self, conflict_id: str, tenant_id: int, user_id: str
    ) -> MemoryConflict | None:
        item = await self._load_scoped_conflict(conflict_id, tenant_id, user_id)
        if item is None:
            return None

        try:
            return MemoryConflict(
                conflict_id=item["conflict_id"],
                slot=SlotType(item["slot"]),
                item_key=item["item_key"],
                old_value=item["old_value"],
                new_value=item["new_value"],
                source=SourceType(item["source"]),
                tenant_id=item["tenant_id"],
                user_id=item["user_id"],
                created_at=item["created_at"],
                project=str(item.get("project") or ""),
            )
        except (KeyError, TypeError, ValueError) as e:
            logger.warning("Failed to parse conflict %s: %s", conflict_id, e)
            return None
