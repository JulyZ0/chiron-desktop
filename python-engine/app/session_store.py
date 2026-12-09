from __future__ import annotations

import json
import logging
import time
from collections import OrderedDict
from typing import Any

from app.middleware.privacy_middleware import is_no_retention
from app.redis_keys import rkey

logger = logging.getLogger(__name__)

REDIS_KEY_PREFIX = rkey("session_cache:")
REDIS_TTL_SECONDS = 7200
REDIS_RETRY_AFTER_SECS = 5.0


class SessionStore:

    def __init__(self, redis_client: Any = None, max_sessions: int = 200) -> None:
        self._redis = redis_client
        self._redis_enabled = redis_client is not None
        self._redis_retry_at = 0.0
        self._max_sessions = max_sessions
        self._local: OrderedDict[str, list[dict[str, Any]]] = OrderedDict()

    def _redis_usable(self) -> bool:
        if self._redis_enabled:
            return True
        if time.monotonic() >= self._redis_retry_at:
            self._redis_enabled = True
            logger.info("SessionStore re-probing Redis after degraded window")
        return self._redis_enabled

    def _disable_redis(self) -> None:
        self._redis_enabled = False
        self._redis_retry_at = time.monotonic() + REDIS_RETRY_AFTER_SECS


    async def get_or_init(
        self, session_id: str, history: list[dict[str, Any]]
    ) -> list[dict[str, Any]]:
        if not session_id:
            return list(history)

        if is_no_retention():
            logger.debug(
                "Privacy no_retention: skip Redis session persistence for %s",
                session_id,
            )
            return self._local_get_or_init(session_id, history)

        if self._redis_usable():
            try:
                return await self._redis_get_or_init(session_id, history)
            except Exception as e:
                logger.warning("Redis session get failed, fallback to local: %s", e)
                self._disable_redis()

        return self._local_get_or_init(session_id, history)

    async def append(self, session_id: str, messages: list[dict[str, Any]]) -> None:
        if not session_id:
            return

        if is_no_retention():
            logger.debug(
                "Privacy no_retention: skip Redis session persistence for %s",
                session_id,
            )
            self._local_set(session_id, messages)
            return

        if self._redis_usable():
            try:
                await self._redis_set(session_id, messages)
                return
            except Exception:
                self._disable_redis()

        self._local_set(session_id, messages)

    async def get(self, session_id: str) -> list[dict[str, Any]] | None:
        if self._redis_usable():
            try:
                return await self._redis_get(session_id)
            except Exception:
                self._disable_redis()
        return self._local.get(session_id)

    async def remove(self, session_id: str) -> None:
        if self._redis_usable():
            try:
                await self._redis.delete(REDIS_KEY_PREFIX + session_id)
            except Exception:
                pass
        self._local.pop(session_id, None)

    async def clear(self) -> None:
        self._local.clear()
        if self._redis_usable():
            try:
                cursor = 0
                while True:
                    cursor, keys = await self._redis.scan(
                        cursor, match=REDIS_KEY_PREFIX + "*", count=100
                    )
                    if keys:
                        await self._redis.delete(*keys)
                    if cursor == 0:
                        break
            except Exception:
                pass

    @property
    def size(self) -> int:
        return len(self._local)


    async def _redis_get_or_init(
        self, session_id: str, history: list[dict[str, Any]]
    ) -> list[dict[str, Any]]:
        data = await self._redis.get(REDIS_KEY_PREFIX + session_id)
        if data:
            await self._redis.expire(REDIS_KEY_PREFIX + session_id, REDIS_TTL_SECONDS)
            result: list[dict[str, Any]] = json.loads(data)
            logger.debug("Redis cache HIT: %s (%d messages)", session_id, len(result))
            return result

        logger.info(
            "Redis cache MISS: %s (init from history: %d msgs)",
            session_id,
            len(history),
        )
        messages = list(history)
        await self._redis_set(session_id, messages)
        return messages

    async def _redis_get(self, session_id: str) -> list[dict[str, Any]] | None:
        data = await self._redis.get(REDIS_KEY_PREFIX + session_id)
        if data:
            cached: list[dict[str, Any]] = json.loads(data)
            return cached
        return None

    async def _redis_set(
        self, session_id: str, messages: list[dict[str, Any]]
    ) -> None:
        await self._redis.setex(
            REDIS_KEY_PREFIX + session_id,
            REDIS_TTL_SECONDS,
            json.dumps(messages, ensure_ascii=False, default=str),
        )


    def _local_get_or_init(
        self, session_id: str, history: list[dict[str, Any]]
    ) -> list[dict[str, Any]]:
        if session_id in self._local:
            self._local.move_to_end(session_id)
            cached = self._local[session_id]
            logger.debug("Local cache HIT: %s (%d messages)", session_id, len(cached))
            return list(cached)

        logger.info(
            "Local cache MISS: %s (init from history: %d msgs)",
            session_id,
            len(history),
        )
        messages = list(history)
        self._local[session_id] = messages
        self._evict_if_needed()
        return list(messages)

    def _local_set(self, session_id: str, messages: list[dict[str, Any]]) -> None:
        self._local[session_id] = messages
        self._local.move_to_end(session_id)
        self._evict_if_needed()

    def _evict_if_needed(self) -> None:
        while len(self._local) > self._max_sessions:
            evicted_id, evicted = self._local.popitem(last=False)
            logger.info("Local cache EVICT: %s (%d messages)", evicted_id, len(evicted))
