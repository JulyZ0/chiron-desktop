from __future__ import annotations

import asyncio
import json
import logging
import os
import sys
import time
from typing import Any

from app.redis_keys import rkey

logger = logging.getLogger(__name__)

JOB_RESULT_TTL = 24 * 3600
JOB_KILL_TTL = 120
KILL_POLL_INTERVAL = 0.5
JOB_TIMEOUT = 3600
JOB_MAX_OUTPUT_BYTES = int(os.getenv("JOB_MAX_OUTPUT_BYTES", str(8 << 20)))


def meta_key(job_id: str) -> str:
    return rkey(f"job:meta:{job_id}")


def result_key(job_id: str) -> str:
    return rkey(f"job:result:{job_id}")


def kill_key(job_id: str) -> str:
    return rkey(f"job:kill:{job_id}")


def _shell_cmd() -> list[str]:
    if sys.platform == "win32":
        return [os.environ.get("COMSPEC", "cmd.exe"), "/c"]
    return [os.environ.get("SHELL", "/bin/bash"), "-c"]


async def _kill_proc(proc: asyncio.subprocess.Process) -> None:
    if proc.returncode is None:
        try:
            proc.kill()
            await asyncio.wait_for(proc.wait(), timeout=5)
        except Exception:  # noqa: BLE001
            pass


async def _communicate_capped(
    proc: asyncio.subprocess.Process, limit: int
) -> tuple[bytes, bool]:
    stream = proc.stdout
    if stream is None:
        await proc.wait()
        return b"", False
    chunks: list[bytes] = []
    total = 0
    overflowed = False
    while True:
        chunk = await stream.read(64 * 1024)
        if not chunk:
            break
        remain = limit - total
        if remain <= 0:
            overflowed = True
            break
        if len(chunk) > remain:
            chunks.append(chunk[:remain])
            total += remain
            overflowed = True
            break
        chunks.append(chunk)
        total += len(chunk)
    if overflowed:
        await _kill_proc(proc)
    try:
        await proc.wait()
    except Exception:  # noqa: BLE001
        pass
    return b"".join(chunks), overflowed


async def _kill_watcher(redis: Any, job_id: str, proc: asyncio.subprocess.Process) -> None:
    while True:
        await asyncio.sleep(KILL_POLL_INTERVAL)
        try:
            v = await redis.get(kill_key(job_id))
        except Exception:  # noqa: BLE001
            return
        if v in (b"1", "1", 1):
            logger.info("tool_job kill flag observed, killing process", extra={"job_id": job_id})
            await _kill_proc(proc)
            return


async def _write_meta(
    redis: Any, job_id: str, status: str, command: str = "", session_id: str = ""
) -> None:
    if redis is None:
        return
    try:
        mapping: dict[str, str] = {
            "status": status,
            "updated_at": str(time.time()),
        }
        if command:
            mapping["command"] = command
        if session_id:
            mapping["session_id"] = session_id
        await redis.hset(meta_key(job_id), mapping=mapping)
        await redis.hsetnx(meta_key(job_id), "created_at", str(time.time()))
        await redis.expire(meta_key(job_id), JOB_RESULT_TTL)
    except Exception as exc:  # noqa: BLE001
        logger.warning("tool_job meta write failed: %s", exc)


async def _write_result(redis: Any, job_id: str, status: str, output: str = "", exit_code: int = 0) -> None:
    if redis is None:
        return
    try:
        await redis.set(
            result_key(job_id),
            json.dumps({"job_id": job_id, "status": status, "output": output, "exit_code": exit_code}, ensure_ascii=False),
            ex=JOB_RESULT_TTL,
        )
        await redis.hset(
            meta_key(job_id),
            mapping={
                "status": status,
                "exit_code": str(exit_code),
                "updated_at": str(time.time()),
            },
        )
        await redis.delete(kill_key(job_id))
    except Exception as exc:  # noqa: BLE001
        logger.warning("tool_job result write failed: %s", exc)


def restore_job_context(payload: dict[str, Any]) -> None:
    identity = {
        key: payload.get(key)
        for key in ("tenant_id", "user_id", "session_id")
        if payload.get(key)
    }
    if identity:
        from app.tools.context import set_tool_context

        set_tool_context(**identity)


def _audit_job(
    command: str,
    outcome: str,
    *,
    started: float,
    exit_code: int | None = None,
    reason: str | None = None,
) -> None:
    from app.tools.exec_audit import record_execution

    record_execution(
        tool="tool_job",
        command=command,
        outcome=outcome,
        exit_code=exit_code,
        reason=reason,
        duration_ms=int((time.monotonic() - started) * 1000),
    )


async def execute_tool_job(
    redis: Any,
    job_id: str,
    command: str,
    timeout: float = JOB_TIMEOUT,
) -> dict[str, Any]:
    from app.tools.exec_audit import (
        OUTCOME_BLOCKED,
        OUTCOME_CANCELLED,
        OUTCOME_ERROR,
        OUTCOME_OK,
        OUTCOME_TIMEOUT,
    )
    from app.tools.sandbox import (
        _rlimit_kwargs,
        check_shell_command,
        isolation_exec_argv,
        sandboxed_env,
        workspace_dir,
    )

    started = time.monotonic()
    from app.tools.context import get_session_id

    session_id = get_session_id() or ""

    blocked_reason = await check_shell_command(command)
    if blocked_reason:
        msg = f"[blocked: {blocked_reason}] command not allowed in sandbox"
        await _write_meta(redis, job_id, "completed", command, session_id)
        await _write_result(redis, job_id, "blocked", msg, -1)
        _audit_job(command, OUTCOME_BLOCKED, started=started, reason=msg)
        return {"job_id": job_id, "status": "blocked", "output": msg, "exit_code": -1}

    await _write_meta(redis, job_id, "running", command, session_id)
    try:
        exec_argv = isolation_exec_argv([*_shell_cmd(), command])
    except Exception as exc:  # noqa: BLE001
        msg = f"[blocked: isolation unavailable] {exc}"
        await _write_meta(redis, job_id, "completed", command, session_id)
        await _write_result(redis, job_id, "blocked", msg, -1)
        _audit_job(command, OUTCOME_BLOCKED, started=started, reason=msg)
        return {"job_id": job_id, "status": "blocked", "output": msg, "exit_code": -1}

    proc = await asyncio.create_subprocess_exec(
        *exec_argv,
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.STDOUT,
        cwd=str(workspace_dir()),
        env=sandboxed_env(),
        **_rlimit_kwargs(),
    )
    from app.isolation import COMMAND_LIMITS, attach_job

    _job = attach_job(proc, COMMAND_LIMITS, label="job_runner")
    watcher: asyncio.Task[Any] | None = None
    if redis is not None:
        watcher = asyncio.create_task(_kill_watcher(redis, job_id, proc))

    status = "completed"
    exit_code = 0
    output = ""
    timed_out = False
    try:
        out_b, overflowed = await asyncio.wait_for(
            _communicate_capped(proc, JOB_MAX_OUTPUT_BYTES), timeout=timeout
        )
        output = out_b.decode("utf-8", errors="replace")
        if overflowed:
            status = "failed"
            output += (
                f"\n[output exceeded {JOB_MAX_OUTPUT_BYTES} bytes; process killed]"
            )
        exit_code = proc.returncode or 0
        killed = False
        if exit_code < 0 and redis is not None:
            try:
                killed = await redis.get(kill_key(job_id)) in (b"1", "1", 1)
            except Exception:  # noqa: BLE001
                killed = False
        if killed:
            status = "cancelled"
        elif exit_code != 0:
            status = "failed"
    except TimeoutError:
        status = "failed"
        timed_out = True
        await _kill_proc(proc)
        output = f"[timed out after {timeout}s]"
        exit_code = -1
    except asyncio.CancelledError:
        status = "cancelled"
        await _kill_proc(proc)
        _audit_job(
            command, OUTCOME_CANCELLED, started=started, exit_code=-1, reason="job cancelled"
        )
        raise
    finally:
        if watcher is not None:
            watcher.cancel()

    if status == "cancelled":
        await _write_meta(redis, job_id, "cancelled", command, session_id)
        await _write_result(redis, job_id, "cancelled", output or "", exit_code)
    else:
        await _write_meta(redis, job_id, status, command, session_id)
        await _write_result(redis, job_id, status, output, exit_code)

    if timed_out:
        outcome = OUTCOME_TIMEOUT
    elif status == "cancelled":
        outcome = OUTCOME_CANCELLED
    elif status == "completed":
        outcome = OUTCOME_OK
    else:
        outcome = OUTCOME_ERROR
    _audit_job(
        command,
        outcome,
        started=started,
        exit_code=exit_code if isinstance(exit_code, int) else None,
        reason=(output[:200] if outcome in (OUTCOME_ERROR, OUTCOME_TIMEOUT) else None),
    )
    return {"job_id": job_id, "status": status, "output": output, "exit_code": exit_code}
