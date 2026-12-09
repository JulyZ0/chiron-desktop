from __future__ import annotations

import logging
import time

logger = logging.getLogger(__name__)

MAX_SUFFIX_CHARS = 2000
CACHE_TTL_SECONDS = 60.0

_cache: dict[tuple[int, str, str], tuple[float, str]] = {}


def _clamp(text: str) -> str:
    text = text.strip()
    if len(text) <= MAX_SUFFIX_CHARS:
        return text
    logger.warning(
        "harness suffix truncated (%d -> %d chars): 租户配置超出上限",
        len(text),
        MAX_SUFFIX_CHARS,
    )
    return text[:MAX_SUFFIX_CHARS]


async def _query(tenant_id: int, user_id: str, model: str) -> str:
    try:
        from app.db import get_pool

        pool = get_pool()
        row = await pool.fetchrow(
            """
            SELECT enabled, system_prompt_suffix
            FROM harness_profiles
            WHERE tenant_id = $1
              AND (user_id = $2 OR user_id = '')
              AND ($3 = '' OR model_prefix = '' OR lower($3) LIKE model_prefix || '%')
            ORDER BY (user_id = $2) DESC, length(model_prefix) DESC
            LIMIT 1
            """,
            tenant_id,
            user_id,
            model,
        )
    except Exception as exc:  # noqa: BLE001 - 读不到配置 = 不生效，不该让对话失败
        logger.warning("harness profile lookup failed: %s", exc)
        return ""
    if not row:
        return ""
    if not row["enabled"]:
        return ""
    return _clamp(str(row["system_prompt_suffix"] or ""))


async def resolve_suffix(tenant_id: int, user_id: str, model: str) -> str:
    if not tenant_id:
        return ""
    key = (tenant_id, user_id or "", (model or "").lower())
    now = time.monotonic()
    cached = _cache.get(key)
    if cached is not None and cached[0] > now:
        return cached[1]
    value = await _query(tenant_id, user_id or "", (model or "").lower())
    _cache[key] = (now + CACHE_TTL_SECONDS, value)
    return value


def clear_cache() -> None:
    _cache.clear()


CHANGE_CHANNEL = "chiron:harness_profile_changed"

RECONNECT_DELAY_SECONDS = 5.0


async def listen_for_changes() -> None:
    import asyncio

    while True:
        pubsub = None
        try:
            from app.redis_client import aclose_pubsub, get_redis

            redis = await get_redis()
            if redis is None:
                await asyncio.sleep(RECONNECT_DELAY_SECONDS)
                continue
            pubsub = redis.pubsub()
            await pubsub.subscribe(CHANGE_CHANNEL)
            logger.info("harness profile listener subscribed: %s", CHANGE_CHANNEL)
            async for message in pubsub.listen():
                if message.get("type") == "message":
                    clear_cache()
        except asyncio.CancelledError:
            raise
        except Exception as exc:  # noqa: BLE001 - 订阅断了要能自己回来
            logger.warning("harness profile listener error, retrying: %s", exc)
            await asyncio.sleep(RECONNECT_DELAY_SECONDS)
        finally:
            if pubsub is not None:
                try:
                    await aclose_pubsub(pubsub)
                except Exception:  # noqa: BLE001 - 关连接失败不该盖住上面的异常
                    logger.debug("harness pubsub close failed", exc_info=True)
