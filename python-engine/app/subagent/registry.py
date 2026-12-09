from __future__ import annotations

import asyncio
import json
import logging
import os
import time
from dataclasses import dataclass, field
from typing import Any

from app.redis_client import aclose_pubsub

logger = logging.getLogger(__name__)

DEFAULT_IDLE_TIMEOUT = 300
DEFAULT_MAX_RUNTIME = 1800
WATCHDOG_INTERVAL = 60

REASON_USER = "cancelled_by_user"
REASON_SESSION = "cancelled_by_session"
REASON_PARENT = "parent_cancelled"
REASON_IDLE = "idle_timeout"
REASON_MAX_RUNTIME = "max_runtime"

_EXTERNAL_REASONS = {
    "user": REASON_USER,
    "session": REASON_SESSION,
    "parent": REASON_PARENT,
    "idle": REASON_IDLE,
    "timeout": REASON_MAX_RUNTIME,
}


@dataclass
class RunHandle:

    task: asyncio.Task[Any]
    session_id: str = ""
    tenant_id: int = 0
    profile: str = ""
    started_at: float = field(default_factory=time.time)
    last_event_at: float = field(default_factory=time.time)
    reason: str = ""


_RUNS: dict[str, RunHandle] = {}
_BY_SESSION: dict[str, set[str]] = {}
_WATCHDOG: asyncio.Task[Any] | None = None
_SUBSCRIBER: asyncio.Task[Any] | None = None


def _env_int(name: str, default: int) -> int:
    raw = (os.getenv(name) or "").strip()
    try:
        value = int(raw) if raw else default
    except ValueError:
        value = default
    return max(0, value)




def register(
    run_id: str,
    task: asyncio.Task[Any],
    *,
    session_id: str = "",
    tenant_id: int = 0,
    profile: str = "",
) -> None:
    if not run_id:
        return
    _RUNS[run_id] = RunHandle(task=task, session_id=session_id,
                              tenant_id=tenant_id, profile=profile)
    if session_id:
        _BY_SESSION.setdefault(session_id, set()).add(run_id)


def unregister(run_id: str) -> None:
    handle = _RUNS.pop(run_id, None)
    if handle is None:
        return
    if handle.session_id:
        ids = _BY_SESSION.get(handle.session_id)
        if ids is not None:
            ids.discard(run_id)
            if not ids:
                _BY_SESSION.pop(handle.session_id, None)


def touch(run_id: str) -> None:
    handle = _RUNS.get(run_id)
    if handle is not None:
        handle.last_event_at = time.time()


def is_active(run_id: str) -> bool:
    if not run_id:
        return False
    handle = _RUNS.get(run_id)
    if handle is None:
        return False
    return not handle.task.done()


def cancel(run_id: str, reason: str) -> bool:
    handle = _RUNS.get(run_id)
    if handle is None:
        return False
    handle.reason = reason
    handle.task.cancel()
    logger.warning("subagent cancel requested: run=%s reason=%s", run_id, reason)
    return True


def cancel_session(session_id: str, reason: str) -> int:
    if not session_id:
        return 0
    run_ids = list(_BY_SESSION.get(session_id, ()))
    return sum(1 for run_id in run_ids if cancel(run_id, reason))


def reason_of(run_id: str) -> str:
    handle = _RUNS.get(run_id)
    return handle.reason if handle is not None else ""


def list_active(session_id: str = "") -> list[dict[str, Any]]:
    now = time.time()
    out = []
    for run_id, handle in _RUNS.items():
        if session_id and handle.session_id != session_id:
            continue
        out.append({
            "run_id": run_id,
            "session_id": handle.session_id,
            "profile": handle.profile,
            "elapsed_s": round(now - handle.started_at, 1),
            "idle_s": round(now - handle.last_event_at, 1),
        })
    return out




async def watchdog_tick(*, idle_timeout: int, max_runtime: int, now: float | None = None) -> list[str]:
    if idle_timeout <= 0 and max_runtime <= 0:
        return []
    ts = time.time() if now is None else now
    fired: list[str] = []
    for run_id, handle in list(_RUNS.items()):
        reason = ""
        if idle_timeout > 0 and ts - handle.last_event_at > idle_timeout:
            reason = REASON_IDLE
        elif max_runtime > 0 and ts - handle.started_at > max_runtime:
            reason = REASON_MAX_RUNTIME
        if not reason:
            continue
        logger.warning(
            "subagent watchdog fired: run=%s reason=%s idle=%.0fs elapsed=%.0fs",
            run_id, reason, ts - handle.last_event_at, ts - handle.started_at,
        )
        if cancel(run_id, reason):
            fired.append(run_id)
    return fired


_reap_failures = 0
_reap_next_attempt = 0.0
_REAP_BACKOFF_CAP = 3600.0


async def _reap_once(max_age_hours: int) -> bool:
    global _reap_failures, _reap_next_attempt

    now = time.time()
    if _reap_failures and now < _reap_next_attempt:
        return False

    try:
        from app.tools.subagent import _get_store

        store = _get_store()
        if store is None:
            return False
        count = await store.reap_stale_runs(max_age_hours=max_age_hours)
        if _reap_failures:
            logger.info("subagent reaper recovered after %d failure(s)", _reap_failures)
        _reap_failures = 0
        if count:
            logger.warning("subagent reaper: marked %d stale run(s) as lost", count)
        return True
    except Exception as exc:  # noqa: BLE001 - 收口失败不影响引擎
        _reap_failures += 1
        backoff = min(2 ** (_reap_failures - 1) * WATCHDOG_INTERVAL, _REAP_BACKOFF_CAP)
        _reap_next_attempt = now + backoff
        if _reap_failures >= 3:
            logger.error(
                "subagent reaper failing repeatedly (%d in a row, backing off %.0fs): %s"
                " — 失联的 run 不会被标为 lost，前端会永久显示'运行中'",
                _reap_failures,
                backoff,
                str(exc)[:200],
            )
        else:
            logger.warning(
                "subagent reaper failed (%d): %s", _reap_failures, str(exc)[:200]
            )
        return False


async def watchdog_loop() -> None:
    idle_timeout = _env_int("SUBAGENT_IDLE_TIMEOUT", DEFAULT_IDLE_TIMEOUT)
    max_runtime = _env_int("SUBAGENT_MAX_RUNTIME", DEFAULT_MAX_RUNTIME)
    reap_after_hours = _env_int("SUBAGENT_REAP_AFTER_HOURS", 2)
    reap_interval = _env_int("SUBAGENT_REAP_INTERVAL", 600)
    logger.info(
        "subagent watchdog started: idle_timeout=%ss max_runtime=%ss reap_after=%sh reap_interval=%ss",
        idle_timeout, max_runtime, reap_after_hours, reap_interval,
    )
    last_reap = time.time()
    if reap_after_hours > 0:
        await _reap_once(reap_after_hours)
    while True:
        await asyncio.sleep(WATCHDOG_INTERVAL)
        try:
            await watchdog_tick(idle_timeout=idle_timeout, max_runtime=max_runtime)
            if reap_after_hours > 0 and reap_interval > 0 and time.time() - last_reap >= reap_interval:
                last_reap = time.time()
                await _reap_once(reap_after_hours)
        except asyncio.CancelledError:
            raise
        except Exception as exc:  # noqa: BLE001 - 看门狗自己不能把循环搞死
            logger.warning("subagent watchdog tick failed: %s", str(exc)[:200])


def start_watchdog() -> None:
    global _WATCHDOG
    if _WATCHDOG is None or _WATCHDOG.done():
        _WATCHDOG = asyncio.create_task(watchdog_loop())




async def subscribe_cancel_channel() -> None:
    try:
        from app.redis_client import get_redis
        from app.redis_keys import rkey

        redis = await get_redis()
    except Exception as exc:  # noqa: BLE001
        logger.warning("subagent cancel subscriber disabled: %s", str(exc)[:160])
        return
    if redis is None:
        logger.warning("subagent cancel subscriber disabled: no redis client")
        return

    channel = rkey("subagent:cancel")
    pubsub = redis.pubsub()
    await pubsub.subscribe(channel)
    logger.info("subagent cancel subscriber started: %s", channel)
    try:
        async for message in pubsub.listen():
            if not isinstance(message, dict) or message.get("type") != "message":
                continue
            try:
                data = json.loads(message.get("data") or "{}")
            except Exception:  # noqa: BLE001 - 非法载荷直接忽略
                continue
            run_id = str(data.get("run_id") or "")
            session_id = str(data.get("session_id") or "")
            reason = _EXTERNAL_REASONS.get(str(data.get("reason") or ""), REASON_USER)
            if run_id and await _cancel_and_ack(redis, run_id, reason):
                continue
            if session_id and cancel_session(session_id, reason):
                continue
            logger.info("subagent cancel ignored (not held by this instance): run=%s session=%s",
                        run_id or "-", session_id or "-")
    except asyncio.CancelledError:
        raise
    except Exception as exc:  # noqa: BLE001 - 订阅断开不该影响引擎
        logger.warning("subagent cancel subscriber stopped: %s", str(exc)[:200])
    finally:
        try:
            await aclose_pubsub(pubsub)
        except Exception:  # noqa: BLE001
            pass


def start_cancel_subscriber() -> None:
    global _SUBSCRIBER
    if _SUBSCRIBER is None or _SUBSCRIBER.done():
        _SUBSCRIBER = asyncio.create_task(subscribe_cancel_channel())


async def _cancel_and_ack(redis: Any, run_id: str, reason: str) -> bool:
    if not cancel(run_id, reason):
        return False
    from app.subagent import affinity

    await affinity.ack_cancel(redis, run_id)
    return True


async def stop() -> None:
    for task in (_WATCHDOG, _SUBSCRIBER):
        if task is not None and not task.done():
            task.cancel()
    owned = list(_RUNS)
    if owned:
        from app.subagent import affinity

        try:
            await affinity.release_owners(owned)
        except Exception as exc:  # noqa: BLE001 - 注销失败不该阻断关机
            logger.warning("subagent affinity release on shutdown failed: %s", str(exc)[:160])
