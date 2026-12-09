from __future__ import annotations

import asyncio
import logging
import os
import time
from typing import TYPE_CHECKING, Any, cast

if TYPE_CHECKING:  # pragma: no cover - 仅类型标注
    from collections.abc import Callable, Coroutine

logger = logging.getLogger(__name__)

DEFAULT_CONVERGENCE_SECONDS = 2.0

DEFAULT_POLL_INTERVAL_SECONDS = 0.1

_MIN_CONVERGENCE_SECONDS = 0.2
_MAX_CONVERGENCE_SECONDS = 30.0


def _env_float(name: str, default: float | None) -> float | None:
    raw = (os.getenv(name) or "").strip()
    if not raw:
        return default
    try:
        value = float(raw)
    except ValueError:
        logger.warning("%s=%r is not a number — falling back to %s", name, raw, default)
        return default
    return value if value > 0 else default


def convergence_seconds() -> float:
    value = _env_float("AGENT_CANCEL_CONVERGENCE_SECONDS", DEFAULT_CONVERGENCE_SECONDS)
    assert value is not None
    return min(max(float(value), _MIN_CONVERGENCE_SECONDS), _MAX_CONVERGENCE_SECONDS)


def poll_interval_seconds() -> float:
    ceiling = convergence_seconds() / 4.0
    value = _env_float(
        "AGENT_CANCEL_POLL_SECONDS", min(DEFAULT_POLL_INTERVAL_SECONDS, ceiling)
    )
    assert value is not None
    return max(min(float(value), ceiling), 0.01)


def terminate_grace_seconds() -> float:
    return max(convergence_seconds() - poll_interval_seconds(), 0.1)


async def poll_cancel(session_id: str, *, redis: Any = None) -> bool:
    from app.agent.interrupt import is_interrupted

    if not session_id:
        return False
    interval = poll_interval_seconds()
    while True:
        try:
            if await is_interrupted(session_id, redis=redis):
                return True
        except asyncio.CancelledError:  # pragma: no cover - 观察者自己被杀
            raise
        except Exception as exc:  # noqa: BLE001 - 读失败不是取消
            logger.debug("cancel poll failed (session=%s): %s", session_id, exc)
        await asyncio.sleep(interval)


async def terminate_process(proc: Any, *, grace: float | None = None) -> bool:
    if proc is None:
        return True
    if getattr(proc, "returncode", None) is not None:
        return True
    try:
        proc.kill()
    except ProcessLookupError:
        return True
    except Exception as exc:  # noqa: BLE001 - 进程已退出/句柄失效都按"已停"处理
        logger.debug("cancel: kill failed: %s", exc)
        return True
    limit = grace if grace is not None else terminate_grace_seconds()
    wait_task: asyncio.Future[Any] = asyncio.ensure_future(proc.wait())
    try:
        done, _ = await asyncio.wait({wait_task}, timeout=limit)
    except asyncio.CancelledError:
        wait_task.cancel()
        raise
    if not done:
        logger.warning(
            "cancel: process did not exit within %.2fs after kill (pid=%s)",
            limit,
            getattr(proc, "pid", "?"),
        )
        wait_task.cancel()
        return False
    return getattr(proc, "returncode", None) is not None


async def communicate_or_cancel(proc: Any, *, timeout: float) -> tuple[bytes, bytes]:
    try:
        return await asyncio.wait_for(proc.communicate(), timeout=timeout)
    except (asyncio.CancelledError, TimeoutError):
        await terminate_process(proc)
        raise


def _level_of(tool_call: dict[Any, Any]) -> str:
    from app.agent.tool_policy import tool_level

    name = str(tool_call.get("name", "") or "")
    raw = tool_call.get("arguments")
    try:
        import json

        args = json.loads(raw) if isinstance(raw, str) else raw
    except Exception:  # noqa: BLE001
        args = {}
    return tool_level(name, args if isinstance(args, dict) else {})


def cancelled_result(
    tool_name: str,
    *,
    level: str,
    stopped: bool,
    elapsed: float,
) -> dict[str, Any]:
    from app.agent.tool_policy import READ

    side_effects_possible = level != READ
    unknown = side_effects_possible or not stopped
    if unknown:
        note = (
            f"Tool '{tool_name}' was cancelled while it was already running"
            f"{'' if stopped else ' and did not stop within the convergence window'}. "
            "It may already have changed external state: **the result is unknown, not a "
            "success**. Do not report this step as done — re-check the target "
            "(file / job / remote resource) before doing anything else."
        )
        return {
            "cancelled": True,
            "outcome": "unknown",
            "result_unknown": True,
            "level": level,
            "attempted": True,
            "elapsed_seconds": round(elapsed, 3),
            "error": note,
            "note": note,
        }
    note = (
        f"Tool '{tool_name}' was cancelled before it finished; it was a read-only call, "
        "so no side effect was produced — but no result was collected either."
    )
    return {
        "cancelled": True,
        "outcome": "cancelled",
        "result_unknown": False,
        "level": level,
        "elapsed_seconds": round(elapsed, 3),
        "error": note,
        "note": note,
    }


async def run_tool_with_cancellation(
    runtime: Any,
    tool_call: dict[Any, Any],
    task: Any,
    *,
    dispatch: Callable[[], Coroutine[Any, Any, Any]] | None = None,
) -> tuple[Any, bool]:
    tool_name = str(tool_call.get("name", "") or "")
    session_id = str(getattr(task, "session_id", "") or "")
    run: Callable[[], Any] = (
        dispatch if dispatch is not None else (lambda: runtime._dispatch_tool(tool_call, task))
    )

    level = _level_of(tool_call)
    started = time.monotonic()
    work: asyncio.Task[Any] = asyncio.create_task(
        cast("Coroutine[Any, Any, Any]", run()), name=f"tool:{tool_name}"
    )
    watch: asyncio.Task[bool] = asyncio.create_task(
        poll_cancel(session_id), name=f"cancel-watch:{session_id or tool_name}"
    )
    try:
        done, _ = await asyncio.wait(
            {work, watch}, return_when=asyncio.FIRST_COMPLETED
        )
        if work in done:
            watch.cancel()
            return work.result(), False
        try:
            cancelled = bool(watch.result())
        except asyncio.CancelledError:  # pragma: no cover - 观察者被外部取消
            cancelled = False
        if not cancelled:
            return await work, False

        work.cancel()
        grace = terminate_grace_seconds()
        stopped = False
        try:
            await asyncio.wait({work}, timeout=grace)
            stopped = work.done() and work.cancelled()
        except asyncio.CancelledError:
            raise
        elapsed = time.monotonic() - started
        if work.done() and not work.cancelled():
            watch.cancel()
            exc = work.exception()
            if exc is None:
                return work.result(), False
            raise exc
        if not stopped:
            logger.warning(
                "cancel convergence exceeded for tool %s (session=%s): still running after %.2fs",
                tool_name,
                session_id,
                grace,
            )
        logger.info(
            "tool %s cancelled mid-flight (session=%s level=%s stopped=%s elapsed=%.2fs)",
            tool_name,
            session_id,
            level,
            stopped,
            elapsed,
        )
        return (
            cancelled_result(tool_name, level=level, stopped=stopped, elapsed=elapsed),
            True,
        )
    finally:
        for pending in (work, watch):
            if pending is not None and not pending.done():
                pending.cancel()
        for done_task in (work, watch):
            if done_task is not None and done_task.done() and not done_task.cancelled():
                try:
                    done_task.exception()
                except Exception:  # noqa: BLE001
                    pass
