from __future__ import annotations

import asyncio
import logging
from typing import Any

import redis.asyncio as aioredis

from app.config import settings

logger = logging.getLogger(__name__)


async def aclose_pubsub(pubsub: Any) -> None:
    await pubsub.aclose()

_redis_instance: aioredis.Redis | None = None
_redis_lock = asyncio.Lock()


async def get_redis() -> aioredis.Redis:
    global _redis_instance

    if _redis_instance is None:
        async with _redis_lock:
            if _redis_instance is None:
                if not settings.redis_url:
                    raise RuntimeError("Redis URL not configured")

                redis_url_with_timeout = settings.redis_url
                if "?" not in redis_url_with_timeout:
                    redis_url_with_timeout += "?socket_timeout=5&socket_connect_timeout=3&retry_on_timeout=true"
                else:
                    if "socket_timeout" not in redis_url_with_timeout:
                        redis_url_with_timeout += "&socket_timeout=5"
                    if "socket_connect_timeout" not in redis_url_with_timeout:
                        redis_url_with_timeout += "&socket_connect_timeout=3"

                _redis_instance = aioredis.from_url(
                    redis_url_with_timeout,
                    decode_responses=True,
                    max_connections=settings.redis_max_connections,
                    socket_keepalive=True,
                )
                logger.info(
                    "Redis connected with timeouts: %s (pool=%d)",
                    settings.redis_url,
                    settings.redis_max_connections,
                )

    return _redis_instance
