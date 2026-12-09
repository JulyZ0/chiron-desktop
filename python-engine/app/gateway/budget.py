from __future__ import annotations

import json
import logging
import time
from typing import Any

import redis.asyncio as aioredis

from app.redis_keys import rkey

logger = logging.getLogger(__name__)



def _field(data: dict[bytes | str, Any], name: str, default: int = 0) -> int:
    value = data.get(name)
    if value is None:
        value = data.get(name.encode())
    try:
        return int(value or 0)
    except (TypeError, ValueError):
        return default


class TokenBudget:

    BUDGET_WARN_RATIO = 0.8

    def __init__(self, redis: aioredis.Redis):
        self._redis = redis

    @staticmethod
    def _key(tenant_id: int) -> str:
        month = time.strftime("%Y-%m")
        return rkey(f"budget:{tenant_id}:{month}")

    async def check(self, tenant_id: int, estimated_tokens: int) -> bool:
        if not tenant_id:
            return True

        key = self._key(tenant_id)
        data = await self._redis.hgetall(key)

        if not data:
            return True

        limit = _field(data, "limit")
        if limit <= 0:
            return True

        used = _field(data, "used")
        reserved = _field(data, "reserved")
        return (used + reserved + estimated_tokens) <= limit

    async def deduct(self, tenant_id: int, actual_tokens: int) -> None:
        if not tenant_id or actual_tokens <= 0:
            return

        try:
            key = self._key(tenant_id)
            new_used = await self._redis.hincrby(key, "used", actual_tokens)

            limit_raw = await self._redis.hget(key, "limit")
            if limit_raw:
                limit = int(limit_raw)
                if limit > 0 and new_used / limit >= self.BUDGET_WARN_RATIO:
                    await self._redis.publish(
                        rkey("budget:alerts"),
                        json.dumps(
                            {"tenant_id": tenant_id, "used": new_used, "limit": limit}
                        ),
                    )
                    logger.warning(
                        "Budget alert: tenant=%s used=%d limit=%d (%.0f%%)",
                        tenant_id,
                        new_used,
                        limit,
                        new_used / limit * 100,
                    )
        except Exception as e:
            logger.exception("Budget deduct failed for tenant=%s: %s", tenant_id, e)

    async def get_usage(self, tenant_id: int) -> tuple[int, int]:
        key = self._key(tenant_id)
        data = await self._redis.hgetall(key)
        if not data:
            return (0, 0)
        return (_field(data, "used"), _field(data, "limit"))

    async def set_limit(self, tenant_id: int, limit: int) -> None:
        key = self._key(tenant_id)
        await self._redis.hset(key, "limit", str(limit))

    async def reset(self, tenant_id: int) -> None:
        key = self._key(tenant_id)
        await self._redis.hset(key, "used", "0")
