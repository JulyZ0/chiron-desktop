from __future__ import annotations

import asyncio
import logging
import os
from typing import Any

logger = logging.getLogger(__name__)

FOLLOWUP_TASK_TYPE = "agent_followup"
DEFAULT_MAX_PER_HOUR = 3
_IDEMPOTENCY_TTL = 24 * 3600
_RATE_WINDOW = 3600

_PENDING: set[asyncio.Task[Any]] = set()


def max_per_hour() -> int:
    raw = (os.getenv("SUBAGENT_FOLLOWUP_MAX_PER_HOUR") or "").strip()
    try:
        value = int(raw) if raw else DEFAULT_MAX_PER_HOUR
    except ValueError:
        value = DEFAULT_MAX_PER_HOUR
    return max(0, value)


async def enqueue_followup(
    *,
    run_id: str,
    session_id: str,
    tenant_id: int = 0,
    user_id: str = "",
    status: str = "",
    summary: str = "",
    profile: str = "",
    depth: int = 0,
    cascade: bool = False,
    kind: str = "subagent",
) -> bool:
    if not run_id or not session_id:
        return False
    if cascade:
        logger.info("subagent followup 跳过（级联保护）: run=%s", run_id)
        return False

    limit = max_per_hour()
    if limit <= 0:
        logger.info("subagent followup 已关闭（上限<=0）: run=%s", run_id)
        return False

    try:
        from app.redis_client import get_redis
        from app.redis_keys import rkey

        redis = await get_redis()
    except Exception as exc:  # noqa: BLE001 - 拿不到 Redis 就不投递
        logger.warning("subagent followup 跳过（Redis 不可用）: %s", str(exc)[:160])
        return False
    if redis is None:
        logger.warning("subagent followup 跳过（无 Redis 客户端）: run=%s", run_id)
        return False

    try:
        first = await redis.set(rkey(f"agent_followup:run:{run_id}"), "1",
                               nx=True, ex=_IDEMPOTENCY_TTL)
        if not first:
            logger.debug("subagent followup 已投递过: run=%s", run_id)
            return False

        rate_key = rkey(f"agent_followup:rate:{kind}:{session_id}")
        count = await redis.incr(rate_key)
        if count == 1:
            await redis.expire(rate_key, _RATE_WINDOW)
        if count > limit:
            try:
                await redis.delete(rkey(f"agent_followup:run:{run_id}"))
            except Exception:  # noqa: BLE001 - 释放失败不影响本次返回
                pass
            logger.warning(
                "subagent followup 超速率上限（%s/h）: session=%s run=%s "
                "— 已保留重试机会（结果仍可通过 read_subagent_result 取回）",
                limit, session_id, run_id,
            )
            return False
    except Exception as exc:  # noqa: BLE001
        logger.warning("subagent followup 前置检查失败: %s", str(exc)[:160])
        return False

    payload: dict[str, Any] = {
        "run_id": run_id,
        "session_id": session_id,
        "tenant_id": tenant_id,
        "user_id": user_id,
        "status": status,
        "profile": profile,
        "depth": int(depth or 0),
        "summary": (summary or "")[:2000],
        "kind": kind,
    }
    try:
        from app.queue.producer import QueueProducer
        from app.tools.context import to_tenant_int

        producer = QueueProducer(redis)
        task_id = await producer.enqueue(
            FOLLOWUP_TASK_TYPE,
            to_tenant_int(tenant_id),
            payload,
            priority=1,
            deadline_seconds=1800,
            idempotency_key=f"agent_followup:{run_id}",
        )
        logger.info("subagent followup 已投递: run=%s task=%s", run_id, task_id)
        return True
    except Exception as exc:  # noqa: BLE001 - 投递失败只记日志（run 本身已经收尾）
        try:
            from app.redis_client import get_redis
            from app.redis_keys import rkey as _rkey

            _r = await get_redis()
            if _r is not None:
                await _r.delete(_rkey(f"agent_followup:run:{run_id}"))
        except Exception:  # noqa: BLE001
            pass
        logger.error(
            "subagent followup 投递失败（已释放幂等位，可重试）: run=%s err=%s",
            run_id,
            str(exc)[:200],
        )
        return False


def fire_followup(**kwargs: Any) -> None:
    try:
        task = asyncio.create_task(enqueue_followup(**kwargs))
    except RuntimeError:
        logger.debug("subagent followup 无事件循环可用，跳过")
        return
    _PENDING.add(task)
    task.add_done_callback(_PENDING.discard)
