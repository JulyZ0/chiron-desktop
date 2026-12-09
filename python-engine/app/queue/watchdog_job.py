from __future__ import annotations

import logging
import uuid
from dataclasses import dataclass, field
from datetime import UTC, datetime
from typing import TYPE_CHECKING, Any

from app.agent.watchdog import Assessment, Sample, Verdict, assess, nudge_text

if TYPE_CHECKING:
    from app.queue.watchdog_probe import TurnSample

logger = logging.getLogger(__name__)

LEASE_NAME = "engine:watchdog:lease"
LEASE_TTL_SECONDS = 120

HISTORY_LIMIT = 8

AUDIT_RESOURCE = "agent_watchdog"
AUDIT_NUDGE = "superagent.watchdog.nudge"
AUDIT_SUGGEST_STOP = "superagent.watchdog.suggest_stop"

_HISTORY: dict[str, list[Sample]] = {}


@dataclass
class TickResult:

    observed: int = 0
    verdicts: list[tuple[str, Assessment]] = field(default_factory=list)
    acted: int = 0
    skipped: str = ""


def lease_key() -> str:
    from app.redis_keys import rkey

    return rkey(LEASE_NAME)


def reset_history() -> None:
    _HISTORY.clear()


async def _acquire_lease(redis: Any, *, ttl: int = LEASE_TTL_SECONDS) -> bool:
    if redis is None:
        return False
    try:
        return bool(await redis.set(lease_key(), uuid.uuid4().hex, nx=True, ex=ttl))
    except Exception as exc:  # noqa: BLE001 - 抢不到/出故障都按"本拍不跑"
        logger.debug("watchdog: lease acquire failed (%s)", exc)
        return False


async def _release_lease(redis: Any) -> None:
    if redis is None:
        return
    try:
        await redis.delete(lease_key())
    except Exception as exc:  # noqa: BLE001 - 释放失败最多让它多占一个 TTL
        logger.debug("watchdog: lease release failed (%s)", exc)


def _remember(turn_id: str, sample: Sample) -> list[Sample]:
    history = _HISTORY.setdefault(turn_id, [])
    history.append(sample)
    if len(history) > HISTORY_LIMIT:
        del history[: len(history) - HISTORY_LIMIT]
    return list(history)


def _prune(active_turn_ids: set[str]) -> None:
    for turn_id in list(_HISTORY):
        if turn_id not in active_turn_ids:
            del _HISTORY[turn_id]


async def _audit(
    pool: Any,
    *,
    action: str,
    turn: TurnSample,
    assessment: Assessment,
    acted: bool,
) -> None:
    if pool is None:
        return
    details = {
        "turn_id": turn.sample.turn_id,
        "session_id": turn.session_id,
        "verdict": str(assessment.verdict),
        "stalled_samples": assessment.stalled,
        "reason": assessment.reason,
        "acted": acted,
    }
    import json

    try:
        await pool.execute(
            """
            INSERT INTO audit_logs
                (id, tenant_id, user_id, action, resource_type, resource_id, details, created_at)
            VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
            """,
            str(uuid.uuid4()),
            turn.tenant_id,
            turn.user_id,
            action,
            AUDIT_RESOURCE,
            turn.sample.turn_id,
            json.dumps(details, ensure_ascii=False),
            datetime.now(UTC).replace(tzinfo=None),
        )
    except Exception as exc:  # noqa: BLE001 - 审计是旁路
        logger.warning(
            "watchdog: audit failed (turn=%s action=%s): %s",
            turn.sample.turn_id,
            action,
            str(exc)[:160],
        )


async def _apply(
    pool: Any,
    *,
    turn: TurnSample,
    assessment: Assessment,
    act: bool,
    redis: Any,
) -> bool:
    if assessment.verdict is Verdict.NUDGE:
        if not act:
            await _audit(pool, action=AUDIT_NUDGE, turn=turn, assessment=assessment, acted=False)
            return False
        text = nudge_text(assessment)
        from app.agent.steer import push_steer

        ok, reason = await push_steer(turn.session_id, text, source="watchdog", redis=redis)
        await _audit(pool, action=AUDIT_NUDGE, turn=turn, assessment=assessment, acted=ok)
        if not ok:
            logger.info("watchdog: nudge not delivered (turn=%s): %s", turn.sample.turn_id, reason)
        return ok

    if assessment.verdict is Verdict.SUGGEST_STOP:
        await _audit(
            pool, action=AUDIT_SUGGEST_STOP, turn=turn, assessment=assessment, acted=False
        )
        logger.warning(
            "watchdog: turn looks stuck (turn=%s session=%s stalled=%d) — 建议人工确认是否终止",
            turn.sample.turn_id,
            turn.session_id,
            assessment.stalled,
        )
        return False

    return False


async def tick(
    *,
    redis: Any,
    enabled: bool = False,
    act: bool = False,
    nudge_after: int = 2,
    stop_after: int = 4,
    collect_fn: Any = None,
    pool: Any = None,
) -> TickResult:
    if not enabled:
        return TickResult(skipped="disabled")

    if not await _acquire_lease(redis):
        return TickResult(skipped="lease_busy")

    try:
        if collect_fn is None:
            from app.queue import watchdog_probe as _probe

            collect_fn = _probe.collect

        turns = await collect_fn()
        result = TickResult(observed=len(turns or []))
        _prune({t.sample.turn_id for t in (turns or [])})

        if pool is None:
            try:
                from app.db import get_pool

                pool = get_pool()
            except Exception as exc:  # noqa: BLE001 - 只影响审计与采集，不影响判断
                logger.debug("watchdog: db unavailable for audit (%s)", exc)

        for turn in turns or []:
            history = _remember(turn.sample.turn_id, turn.sample)
            judgement = assess(history, nudge_after=nudge_after, stop_after=stop_after)
            if judgement.verdict is Verdict.CONTINUE:
                continue
            result.verdicts.append((turn.sample.turn_id, judgement))
            if await _apply(pool, turn=turn, assessment=judgement, act=act, redis=redis):
                result.acted += 1
        return result
    finally:
        await _release_lease(redis)


def _setting(name: str, default: Any) -> Any:
    try:
        from app.config import settings

        return getattr(settings, name, default)
    except Exception:  # noqa: BLE001
        return default


async def watchdog_loop(redis: Any, *, should_stop: Any = None) -> None:
    interval = int(_setting("superagent_watchdog_interval", 300) or 300)
    interval = max(60, interval)
    logger.info("superagent watchdog loop started (every %ss)", interval)
    while True:
        try:
            await _wait(interval)
            if should_stop is not None and should_stop():
                return
            await tick(
                redis=redis,
                enabled=bool(_setting("superagent_watchdog_enabled", False)),
                act=bool(_setting("superagent_watchdog_act", False)),
                nudge_after=int(_setting("superagent_watchdog_nudge_after", 2)),
                stop_after=int(_setting("superagent_watchdog_stop_after", 4)),
            )
        except Exception as exc:  # noqa: BLE001 - 看门狗自己不能把循环搞死
            logger.warning("superagent watchdog tick failed: %s", str(exc)[:200])


async def _wait(seconds: float) -> None:
    import asyncio

    await asyncio.sleep(max(1.0, float(seconds)))
