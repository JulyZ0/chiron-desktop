from __future__ import annotations

import asyncio
import logging
from typing import TYPE_CHECKING, Any

if TYPE_CHECKING:
    from app.agent.runtime_types import ApprovalDecision

logger = logging.getLogger(__name__)

REMOTE_WAIT_POLL_INTERVAL_SECONDS = 1.5

_TAKE_KEY_LUA = """
local value = redis.call('GET', KEYS[1])
if value then
  redis.call('DEL', KEYS[1])
end
return value
"""


def _take_key_script() -> str:
    return _TAKE_KEY_LUA


async def _take_once(redis: Any, key: str) -> Any | None:
    getdel = getattr(redis, "getdel", None)
    if callable(getdel):
        try:
            return await getdel(key)
        except Exception as e:  # noqa: BLE001 - 老服务端不认识 GETDEL ⇒ 用 Lua 兜底
            logger.debug("remote wait: GETDEL unavailable (%s), falling back to Lua", e)

    evaluate = getattr(redis, "eval", None)
    if callable(evaluate):
        try:
            return await evaluate(_TAKE_KEY_LUA, 1, key)
        except Exception as e:  # noqa: BLE001
            logger.warning("remote wait: atomic take via Lua failed (%s), degrading", e)

    logger.warning(
        "remote wait: client has neither GETDEL nor EVAL for %s — single-consumption is NOT "
        "guaranteed on this path (upgrade the Redis client)",
        key,
    )
    raw = await redis.get(key)
    if raw is not None:
        await redis.delete(key)
    return raw


def approval_scope(user_id: str) -> str:
    return (user_id or "").strip()


def approval_key(tc_id: str, user_id: str = "") -> str:
    from app.redis_keys import rkey

    scope = approval_scope(user_id)
    if scope:
        return rkey(f"approval:{scope}:{tc_id}")
    return rkey(f"approval:{tc_id}")


def approval_wake_channel(tc_id: str, user_id: str = "") -> str:
    from app.redis_keys import rkey

    scope = approval_scope(user_id)
    if scope:
        return rkey(f"approval:wake:{scope}:{tc_id}")
    return rkey(f"approval:wake:{tc_id}")


async def take_key_with_wake(
    key: str, channel: str, timeout: float, interval: float
) -> Any | None:
    try:
        from app.redis_client import aclose_pubsub, get_redis

        redis = await get_redis()
    except Exception as e:  # noqa: BLE001
        logger.warning("remote wait: redis unavailable (%s)", e)
        return None
    if redis is None:
        return None

    loop = asyncio.get_running_loop()
    deadline = loop.time() + timeout
    pubsub = None
    try:
        pubsub = redis.pubsub()
        await pubsub.subscribe(channel)
    except Exception as e:  # noqa: BLE001 - 订阅失败降级为纯轮询（仍正确，只是慢）
        logger.debug("remote wait: subscribe failed, poll-only fallback: %s", e)
        if pubsub is not None:
            try:
                await aclose_pubsub(pubsub)
            except Exception:  # noqa: BLE001
                logger.debug("remote wait: failed-subscribe pubsub close", exc_info=True)
        pubsub = None

    try:
        while True:
            try:
                raw = await _take_once(redis, key)
                if raw is not None:
                    return raw
            except Exception as e:  # noqa: BLE001 - 取键失败不致命，继续等待
                logger.debug("remote wait poll error: %s", e)
            remain = deadline - loop.time()
            if remain <= 0:
                return None
            wait = min(interval, remain)
            if pubsub is None:
                await asyncio.sleep(wait)
                continue
            try:
                await pubsub.get_message(ignore_subscribe_messages=True, timeout=wait)
            except Exception as e:  # noqa: BLE001 - 唤醒通道异常退回 sleep，不丢正确性
                logger.debug("remote wait wake error: %s", e)
                await asyncio.sleep(wait)
    finally:
        if pubsub is not None:
            try:
                await aclose_pubsub(pubsub)
            except Exception:  # noqa: BLE001 - 关连接失败不该盖住上面的返回
                logger.debug("remote wait pubsub close failed", exc_info=True)


async def poll_remote_decision(
    tc_id: str,
    timeout: float,
    user_id: str = "",
    interval: float = REMOTE_WAIT_POLL_INTERVAL_SECONDS,
) -> ApprovalDecision | None:
    from app.agent.runtime_types import ApprovalDecision

    loop = asyncio.get_running_loop()
    deadline = loop.time() + timeout
    while True:
        remain = deadline - loop.time()
        if remain <= 0:
            return None
        try:
            raw = await take_key_with_wake(
                approval_key(tc_id, user_id),
                approval_wake_channel(tc_id, user_id),
                remain,
                interval,
            )
        except Exception as e:  # noqa: BLE001 - 轮询异常不该把审批直接判失败
            logger.debug("remote approval poll failed: %s", e)
            return None
        if raw is None:
            return None
        decision = ApprovalDecision.from_raw(raw)
        if decision is None:
            return None
        if user_id and decision.user_id != user_id:
            logger.warning(
                "remote approval decision ownership mismatch (tc=%s expected=%s got=%s) — dropped",
                tc_id,
                user_id,
                decision.user_id,
            )
            continue
        return decision
