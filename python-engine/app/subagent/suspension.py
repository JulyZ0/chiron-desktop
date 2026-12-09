from __future__ import annotations

import asyncio
import logging
import os
import uuid
from typing import Any

logger = logging.getLogger(__name__)

DEFAULT_SUSPEND_WAIT_SECONDS = 900.0
MIN_SUSPEND_WAIT_SECONDS = 60.0
MAX_SUSPEND_WAIT_SECONDS = 3600.0
MAX_SUSPEND_ROUNDS = 3
DEFAULT_POLL_SECONDS = 1.0

STATUS_EXPIRED = "expired"


def _pool() -> Any:
    from app.db import get_pool

    return get_pool()


def _rowcount(result: Any) -> int:
    parts = str(result or "").split()
    if len(parts) >= 2 and parts[0] in ("UPDATE", "DELETE"):
        try:
            return int(parts[1])
        except ValueError:
            return 0
    if len(parts) == 3 and parts[0] == "INSERT":
        try:
            return int(parts[2])
        except ValueError:
            return 0
    return 0




def clamp_wait_seconds(value: float | str) -> float:
    try:
        number = float(value)
    except (TypeError, ValueError):
        number = DEFAULT_SUSPEND_WAIT_SECONDS
    if number != number or number <= 0:
        number = DEFAULT_SUSPEND_WAIT_SECONDS
    return min(float(number), MAX_SUSPEND_WAIT_SECONDS)


def suspend_wait_seconds() -> float:
    raw = os.getenv("SUBAGENT_SUSPEND_WAIT_SECONDS", "")
    if not raw:
        try:
            from app.config import settings

            raw = str(getattr(settings, "subagent_suspend_wait_seconds", "") or "")
        except Exception:  # noqa: BLE001 - 配置读不出来就用默认值
            raw = ""
    return max(MIN_SUSPEND_WAIT_SECONDS, clamp_wait_seconds(raw or DEFAULT_SUSPEND_WAIT_SECONDS))


def new_run_token() -> str:
    return uuid.uuid4().hex




async def ensure_run_row(
    *,
    tenant_id: int,
    session_id: str,
    run_token: str,
    turn_id: str = "",
    generation: int = 1,
) -> bool:
    if not session_id or not run_token:
        return False
    try:
        from app import run_registry
        from app.tools.context import to_tenant_int

        run_registry.bind_run_fence(run_token, max(1, int(generation)))

        pool = _pool()
        if pool is None:
            return False
        tenant = to_tenant_int(tenant_id)
        updated = await pool.execute(
            """
            UPDATE agent_runs
               SET run_token = $2,
                   status = 'running',
                   turn_id = COALESCE(NULLIF($3, ''), turn_id),
                   checkpoint = jsonb_set(
                       COALESCE(checkpoint, '{}'::jsonb), '{generation}',
                       to_jsonb($4::int), true
                   ),
                   updated_at = now()
             WHERE id = (
                       SELECT id FROM agent_runs
                        WHERE session_id = $1 AND ($5 = 0 OR tenant_id = $5)
                        ORDER BY updated_at DESC
                        LIMIT 1
                   )
               AND status <> 'awaiting_input'
            """,
            session_id,
            run_token,
            turn_id or "",
            max(1, int(generation)),
            tenant,
        )
        if _rowcount(updated) > 0:
            return True
        exists = await pool.fetchrow(
            """
            SELECT status FROM agent_runs
             WHERE session_id = $1 AND ($2 = 0 OR tenant_id = $2)
             ORDER BY updated_at DESC
             LIMIT 1
            """,
            session_id,
            tenant,
        )
        if exists is not None:
            return True
        await pool.execute(
            """
            INSERT INTO agent_runs
                (id, tenant_id, session_id, turn_id, run_token, status, checkpoint,
                 checkpoint_at, instance_id, created_at, updated_at)
            VALUES ($1, $2, $3, $4, $5, 'running',
                    jsonb_build_object('generation', $6::int), now(), NULL, now(), now())
            """,
            uuid.uuid4().hex,
            tenant,
            session_id,
            turn_id or None,
            run_token,
            max(1, int(generation)),
        )
        return True
    except Exception as exc:  # noqa: BLE001 - 建行失败只是"不能挂起"，不该让委派失败
        logger.warning("subagent run row unavailable (session=%s): %s", session_id, exc)
        return False


async def finish_run_row(*, tenant_id: int, session_id: str, status: str) -> bool:
    if not session_id or not status:
        return False
    try:
        from app.tools.context import to_tenant_int

        pool = _pool()
        if pool is None:
            return False
        result = await pool.execute(
            """
            UPDATE agent_runs
               SET status = $3, updated_at = now()
             WHERE session_id = $1
               AND ($2 = 0 OR tenant_id = $2)
               AND status NOT IN ('completed', 'failed', 'cancelled', 'expired', 'abandoned')
            """,
            session_id,
            to_tenant_int(tenant_id),
            status,
        )
        return _rowcount(result) > 0
    except Exception as exc:  # noqa: BLE001 - 收口失败只告警（上层已经有明确的终态结论）
        logger.warning("subagent run row not finalised (session=%s): %s", session_id, exc)
        return False




def awaiting_info(runtime: Any) -> dict[str, Any] | None:
    accessor = getattr(runtime, "awaiting_input_info", None)
    if callable(accessor):
        info = accessor()
        return dict(info) if isinstance(info, dict) else None
    info = getattr(runtime, "_awaiting_input", None)
    if not isinstance(info, dict):
        return None
    return dict(info)


async def wait_for_answer(
    *,
    tenant_id: int,
    user_id: str,
    session_id: str,
    wait_seconds: float | None = None,
    poll_seconds: float = DEFAULT_POLL_SECONDS,
) -> bool:
    from app.agent import interactions

    limit = clamp_wait_seconds(wait_seconds if wait_seconds is not None else suspend_wait_seconds())
    interval = max(0.01, min(float(poll_seconds or DEFAULT_POLL_SECONDS), 5.0))
    loop = asyncio.get_running_loop()
    deadline = loop.time() + limit
    while True:
        try:
            rows = await interactions.list_open(
                tenant_id=tenant_id, user_id=user_id or "", session_id=session_id
            )
        except Exception as exc:  # noqa: BLE001 - 读不到就继续等（不要因为一次抖动就判失败）
            logger.warning("subagent suspension poll failed (session=%s): %s", session_id, exc)
            rows = []
        if any(str(row.get("status") or "") == "answered" for row in rows):
            return True
        remaining = deadline - loop.time()
        if remaining <= 0:
            return False
        await asyncio.sleep(min(interval, remaining))


async def expire_session(*, tenant_id: int, user_id: str, session_id: str) -> int:
    from app.agent import interactions

    try:
        return await interactions.expire_session(
            tenant_id=tenant_id, user_id=user_id or "", session_id=session_id
        )
    except Exception as exc:  # noqa: BLE001 - 收尾失败不得改变"明确失败"这个结论
        logger.warning("subagent suspension expiry failed (session=%s): %s", session_id, exc)
        return 0
