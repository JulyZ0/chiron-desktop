from __future__ import annotations

import logging

logger = logging.getLogger(__name__)

RESULT_TTL_SECONDS = 2 * 60 * 60


def _key(session_id: str, ref: str) -> str:
    from app.redis_keys import rkey

    return rkey(f"tool_result:{session_id or 'nosession'}:{ref}")


async def store(session_id: str, ref: str, text: str) -> bool:
    try:
        from app.redis_client import get_redis

        redis = await get_redis()
        if redis is None:
            return False
        await redis.set(_key(session_id, ref), text, ex=RESULT_TTL_SECONDS)
        return True
    except Exception as e:  # noqa: BLE001 - 落盘失败不该影响工具结果回灌
        logger.warning("tool result store failed (ref=%s): %s", ref, e)
        return False


async def load(session_id: str, ref: str, *, offset: int = 0, limit: int = 0) -> str | None:
    try:
        from app.redis_client import get_redis

        redis = await get_redis()
        if redis is None:
            return None
        raw = await redis.get(_key(session_id, ref))
    except Exception as e:  # noqa: BLE001
        logger.warning("tool result load failed (ref=%s): %s", ref, e)
        return None
    if raw is None:
        return None
    text = raw.decode() if isinstance(raw, (bytes, bytearray)) else str(raw)
    if offset or limit:
        end = offset + limit if limit else len(text)
        return text[offset:end]
    return text
