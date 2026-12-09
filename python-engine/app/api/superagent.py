from __future__ import annotations

import logging
import time
from typing import Any

from fastapi import APIRouter, HTTPException, Request
from pydantic import BaseModel, Field

from app.agent import takeover as l0
from app.api.internal_auth import _verify_gateway_key
from app.config import settings
from app.queue import takeover_job as job

logger = logging.getLogger(__name__)

router = APIRouter(prefix="/v1/superagent", tags=["superagent"])


async def _redis() -> Any:
    try:
        from app.redis_client import get_redis

        return await get_redis()
    except Exception as exc:  # noqa: BLE001
        logger.debug("superagent: redis unavailable (%s)", exc)
        return None


async def _pool() -> Any:
    try:
        from app.db import get_pool

        return get_pool()
    except Exception as exc:  # noqa: BLE001
        logger.debug("superagent: db unavailable (%s)", exc)
        return None


def _user_id(request: Request, body_value: str = "") -> str:
    return request.headers.get("X-User-Id", "") or body_value


def _tenant_id(request: Request) -> int:
    raw = request.headers.get("X-Tenant-Id", "")
    try:
        return int(raw or 0)
    except (TypeError, ValueError):
        return 0




class PresenceBody(BaseModel):
    user_id: str = Field("", max_length=36, description="缺省时取 X-User-Id")


@router.post("/presence")
async def post_presence(request: Request, body: PresenceBody | None = None) -> dict[str, Any]:
    _verify_gateway_key(request)
    redis = await _redis()
    user_id = _user_id(request, body.user_id if body else "")
    if not user_id:
        raise HTTPException(status_code=400, detail="user_id is required")

    ok = await job.mark_presence(redis, user_id=user_id)
    return {
        "ok": ok,
        "user_id": user_id,
        "ttl_seconds": job.PRESENCE_TTL_SECONDS if ok else 0,
    }




@router.get("/segment/{session_id}")
async def get_segment(request: Request, session_id: str) -> dict[str, Any]:
    _verify_gateway_key(request)
    redis = await _redis()
    snap = await job.segment_snapshot(redis, session_id=session_id)
    if snap is None:
        return {
            "active": False,
            "known": redis is not None,
            "session_id": session_id,
            "takeover_id": "",
            "started_at": None,
        }
    return {
        "active": True,
        "known": True,
        "session_id": session_id,
        "takeover_id": str(snap.get("takeover_id") or ""),
        "started_at": snap.get("started_at"),
    }




class InterruptBody(BaseModel):
    session_id: str = Field(..., max_length=64)
    takeover_id: str = Field("", max_length=36, description="空 = 打断当前这一段")
    reason: str = Field("", max_length=500)


@router.post("/interrupt")
async def post_interrupt(request: Request, body: InterruptBody) -> dict[str, Any]:
    _verify_gateway_key(request)
    session_id = body.session_id.strip()
    if not session_id:
        raise HTTPException(status_code=400, detail="session_id is required")

    redis = await _redis()
    now = time.time()

    stopped = False
    try:
        from app.agent import interrupt as interrupt_mod

        stopped = await interrupt_mod.request_interrupt(session_id, redis=redis)
    except Exception as exc:  # noqa: BLE001
        logger.warning("superagent: interrupt flag failed (%s): %s", session_id, exc)

    await job.end_segment(redis, session_id=session_id)

    cooldown_until, disabled = await _apply_cooldown(
        session_id=session_id, takeover_id=body.takeover_id, now=now
    )

    job._audit(  # noqa: SLF001 — 审计入口与 tick 共用同一份 jsonl
        {
            "action": "interrupt",
            "takeover_id": body.takeover_id,
            "session_id": session_id,
            "user_id": _user_id(request),
            "reason": body.reason,
            "stopped_run": stopped,
            "cooldown_until": cooldown_until,
            "disabled": disabled,
        }
    )

    return {
        "ok": True,
        "session_id": session_id,
        "stopped_run": stopped,
        "cooldown_until": cooldown_until,
        "disabled": disabled,
        "note": (
            "本次接管已取消（一次性任务不会再自动启动）"
            if disabled
            else "本次接管已取消，下个间隔到期后会重新评估"
        ),
    }


async def _apply_cooldown(
    *, session_id: str, takeover_id: str, now: float
) -> tuple[float | None, bool]:
    pool = await _pool()
    if pool is None:
        return None, False

    row = None
    try:
        row = await pool.fetchrow(
            """
            SELECT id::text AS id, schedule_kind, interval_seconds, enabled
              FROM superagent_takeovers
             WHERE session_id = $1 AND ($2 = '' OR id::text = $2)
             ORDER BY created_at DESC
             LIMIT 1
            """,
            session_id,
            takeover_id,
        )
    except Exception as exc:  # noqa: BLE001 - 表未建/DB 抖动都按"无法确定"
        logger.warning("superagent: cooldown lookup failed (%s): %s", session_id, exc)
        return None, False
    if row is None:
        return None, False

    signal = l0.Signal(
        now=now,
        schedule_kind=str(row["schedule_kind"] or l0.KIND_INTERVAL),
        interval_seconds=int(row["interval_seconds"] or 0),
    )
    until = l0.apply_interrupt(signal, cancelled_at=now)

    if until == float("inf"):
        try:
            await pool.execute(
                """
                UPDATE superagent_takeovers
                   SET enabled = false, cooldown_until = NULL,
                       last_verdict = 'interrupted', last_reason = 'user interrupted (once)',
                       updated_at = now()
                 WHERE id = $1
                """,
                row["id"],
            )
        except Exception as exc:  # noqa: BLE001
            logger.warning("superagent: disable after interrupt failed: %s", exc)
            return None, False
        return None, True

    from datetime import UTC, datetime

    try:
        await pool.execute(
            """
            UPDATE superagent_takeovers
               SET cooldown_until = $2, last_verdict = 'interrupted',
                   last_reason = 'user interrupted', updated_at = now()
             WHERE id = $1
            """,
            row["id"],
            datetime.fromtimestamp(until, UTC).replace(tzinfo=None),
        )
    except Exception as exc:  # noqa: BLE001
        logger.warning("superagent: cooldown write failed: %s", exc)
        return None, False
    return until, False




@router.get("/status")
async def get_status(request: Request) -> dict[str, Any]:
    _verify_gateway_key(request)
    enabled = bool(getattr(settings, "superagent_takeover_enabled", False))
    tick = int(getattr(settings, "superagent_takeover_tick_seconds", 60) or 60)
    return {
        "engine_enabled": enabled,
        "tick_seconds": max(30, tick),
        "max_sessions": l0.MAX_TAKEOVER_SESSIONS,
        "min_interval_seconds": l0.MIN_INTERVAL_SECONDS,
        "max_once_horizon_seconds": l0.MAX_ONCE_HORIZON_SECONDS,
        "presence_ttl_seconds": job.PRESENCE_TTL_SECONDS,
        "segment_ttl_seconds": job.SEGMENT_TTL_SECONDS,
        "unattended_tools_mode": l0.UNATTENDED_FALLBACK_MODE,
        "unsafe_tools_mode": l0.UNATTENDED_UNSAFE_MODE,
    }
