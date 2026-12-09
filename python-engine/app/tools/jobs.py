from __future__ import annotations

import asyncio
import json
import logging
import time
import uuid
from typing import Any

from app.redis_keys import rkey
from app.tools.context import get_session_id
from app.tools.registry import registry

logger = logging.getLogger(__name__)

TASK_STREAM = rkey("engine:tasks")
_JOB_TTL_HOURS = 24

_jobs: dict[str, asyncio.Task[Any]] = {}
_job_created_at: dict[str, float] = {}
_job_sessions: dict[str, str] = {}
_job_commands: dict[str, str] = {}
_cleanup_started = False


def index_key(session_id: str) -> str:
    return rkey(f"job:index:{session_id or 'default'}")


async def _index_job(redis: Any, job_id: str, session_id: str, command: str) -> None:
    from app.tools.job_runner import JOB_RESULT_TTL, meta_key

    now = time.time()
    try:
        await redis.zadd(index_key(session_id), {job_id: now})
        await redis.expire(index_key(session_id), JOB_RESULT_TTL)
        await redis.hset(
            meta_key(job_id),
            mapping={
                "status": "running",
                "command": command,
                "session_id": session_id or "",
                "created_at": str(now),
                "updated_at": str(now),
            },
        )
        await redis.expire(meta_key(job_id), JOB_RESULT_TTL)
    except Exception as exc:  # noqa: BLE001
        logger.warning("tool_job index/meta write failed: %s", exc)


async def _get_redis() -> Any:
    from app.redis_client import get_redis

    return await get_redis()



def _job_id() -> str:
    return f"job_{uuid.uuid4().hex[:10]}"


async def _enqueue_tool_job(job_id: str, command: str, shell_key: str) -> bool:
    from app.tools.context import get_session_id, get_tenant_id, get_user_id

    identity = {
        "tenant_id": get_tenant_id() or "",
        "user_id": get_user_id() or "",
        "session_id": get_session_id() or "",
    }
    try:
        redis = await _get_redis()
    except Exception as exc:  # noqa: BLE001
        logger.info("tool_job redis unavailable, local fallback: %s", exc)
        redis = None
    if redis is None:
        return False
    msg = {
        "task_id": job_id,
        "task_type": "tool_job",
        "tenant_id": identity["tenant_id"],
        "payload": json.dumps(
            {"job_id": job_id, "command": command, "shell_key": shell_key, **identity},
            ensure_ascii=False,
        ),
        "created_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "retry_count": "0",
        "trace_id": "",
        "priority": "0",
        "idempotency_key": f"tool_job:{job_id}",
        "deadline": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() + 3600)),
    }
    try:
        await redis.xadd(TASK_STREAM, msg, maxlen=100000)
        await _index_job(redis, job_id, shell_key, command)
        return True
    except Exception as exc:  # noqa: BLE001
        logger.warning("tool_job enqueue failed, falling back to local: %s", exc)
        return False


async def _local_run(
    job_id: str, command: str, session_id: str = ""
) -> asyncio.Task[Any]:
    from app.tools.job_runner import execute_tool_job

    task = asyncio.create_task(execute_tool_job(None, job_id, command))
    _jobs[job_id] = task
    _job_created_at[job_id] = time.monotonic()
    _job_sessions[job_id] = session_id or "default"
    _job_commands[job_id] = command
    _ensure_cleanup_started()
    return task



async def run_in_background(command: str) -> dict[str, Any]:
    if not command.strip():
        return {"error": "command is required"}
    from app.middleware.privacy_middleware import is_no_retention

    if is_no_retention():
        return {
            "error": (
                "run_in_background is unavailable in no_retention privacy mode: "
                "its output would be retained in Redis and replayed into the session. "
                "Run the command in the foreground instead."
            )
        }
    job_id = _job_id()
    shell_key = get_session_id() or "default"

    ok = await _enqueue_tool_job(job_id, command, shell_key)
    if not ok:
        await _local_run(job_id, command, shell_key)

    return {
        "job_id": job_id,
        "status": "started",
        "note": "check with job_output(job_id)",
    }


async def job_output(job_id: str) -> dict[str, Any]:
    try:
        redis = await _get_redis()
    except Exception:  # noqa: BLE001
        redis = None
    if redis is not None:
        try:
            from app.tools.job_runner import meta_key, result_key

            rv = await redis.get(result_key(job_id))
            if rv:
                try:
                    data = json.loads(rv)
                except ValueError:
                    data = {}
                return {"job_id": job_id, "status": data.get("status", "completed"),
                        "output": data.get("output", ""), "exit_code": data.get("exit_code", 0)}
            mv = await redis.hget(meta_key(job_id), "status")
            if mv in (b"running", "running"):
                return {"job_id": job_id, "status": "running"}
        except Exception as exc:  # noqa: BLE001
            logger.warning("job_output redis query failed: %s", exc)

    task = _jobs.get(job_id)
    if task is None:
        return {"error": f"unknown job: {job_id}"}
    if task.done():
        try:
            result = task.result()
        except asyncio.CancelledError:
            return {"job_id": job_id, "status": "cancelled"}
        except Exception as e:  # noqa: BLE001
            return {"job_id": job_id, "status": "failed", "error": str(e)}
        status = result.get("status", "completed")
        if status in ("completed", "failed", "cancelled", "blocked"):
            return {"job_id": job_id, "status": status,
                    "output": result.get("output", ""), "exit_code": result.get("exit_code", 0)}
        return {"job_id": job_id, "status": status, **result}
    return {"job_id": job_id, "status": "running"}


async def job_kill(job_id: str) -> dict[str, Any]:
    task = _jobs.get(job_id)
    if task is not None:
        if task.done():
            return {"error": f"job already finished: {job_id}"}
        task.cancel()
        return {"job_id": job_id, "status": "cancelled"}

    try:
        redis = await _get_redis()
    except Exception:  # noqa: BLE001
        redis = None
    if redis is not None:
        from app.tools.job_runner import JOB_KILL_TTL, kill_key, meta_key, result_key

        try:
            if not await redis.exists(meta_key(job_id)):
                return {"error": f"unknown job: {job_id}"}
            if await redis.exists(result_key(job_id)):
                return {"error": f"job already finished: {job_id}"}
            meta_status = _decode(await redis.hget(meta_key(job_id), "status"))
            if meta_status in ("completed", "failed", "cancelled", "blocked", "discarded"):
                return {"error": f"job already finished: {job_id}"}
        except Exception as exc:  # noqa: BLE001 - 查不通存在性时不敢假装成功
            logger.warning("job_kill existence check failed: %s", exc)
            return {"error": f"kill failed: {exc}"}

        try:
            await redis.set(kill_key(job_id), "1", ex=JOB_KILL_TTL)
            return {"job_id": job_id, "status": "cancelled"}
        except Exception as exc:  # noqa: BLE001
            logger.warning("job_kill flag write failed: %s", exc)
            return {"error": f"kill failed: {exc}"}

    return {"error": f"unknown job: {job_id}"}


def _decode(value: Any) -> str:
    if isinstance(value, bytes):
        return value.decode("utf-8", "replace")
    return "" if value is None else str(value)


async def job_session_id(job_id: str) -> str:
    local = _job_sessions.get(job_id)
    if local:
        return local
    try:
        redis = await _get_redis()
    except Exception:  # noqa: BLE001
        return ""
    if redis is None:
        return ""
    try:
        from app.tools.job_runner import meta_key

        return _decode(await redis.hget(meta_key(job_id), "session_id"))
    except Exception:  # noqa: BLE001
        return ""


async def _list_jobs(session_id: str, limit: int = 20) -> dict[str, Any]:
    limit = max(1, min(int(limit or 20), 100))
    sid = session_id or "default"
    jobs: list[dict[str, Any]] = []

    redis = None
    try:
        redis = await _get_redis()
    except Exception:  # noqa: BLE001
        redis = None
    if redis is not None:
        try:
            from app.tools.job_runner import meta_key, result_key

            ids = await redis.zrevrange(index_key(sid), 0, limit - 1)
            for raw in ids:
                job_id = _decode(raw)
                if not job_id:
                    continue
                meta = await redis.hgetall(meta_key(job_id)) or {}
                meta = {_decode(k): _decode(v) for k, v in meta.items()}
                result: dict[str, Any] = {}
                raw_result = await redis.get(result_key(job_id))
                if raw_result:
                    try:
                        parsed = json.loads(_decode(raw_result))
                        result = parsed if isinstance(parsed, dict) else {}
                    except ValueError:
                        result = {}
                output = str(result.get("output") or "")
                status = str(result.get("status") or meta.get("status") or "running")
                jobs.append({
                    "job_id": job_id,
                    "command": meta.get("command", ""),
                    "status": status,
                    "exit_code": result.get("exit_code", meta.get("exit_code")),
                    "created_at": meta.get("created_at", ""),
                    "updated_at": meta.get("updated_at", meta.get("created_at", "")),
                    "output": output[:4096],
                    "output_truncated": len(output) > 4096,
                })
            if jobs:
                return {"jobs": jobs, "count": len(jobs), "session_id": sid}
        except Exception as exc:  # noqa: BLE001
            logger.warning("job_list redis query failed: %s", exc)

    for job_id, task in list(_jobs.items()):
        if _job_sessions.get(job_id) != sid:
            continue
        status = "running"
        output = ""
        exit_code = None
        if task.done():
            try:
                result = task.result()
                status = str(result.get("status") or "completed")
                output = str(result.get("output") or "")
                exit_code = result.get("exit_code")
            except asyncio.CancelledError:
                status = "cancelled"
            except Exception as exc:  # noqa: BLE001
                status = "failed"
                output = str(exc)
        jobs.append({
            "job_id": job_id,
            "command": _job_commands.get(job_id, ""),
            "status": status,
            "exit_code": exit_code,
            "created_at": "",
            "updated_at": "",
            "output": output[:4096],
            "output_truncated": len(output) > 4096,
        })
        if len(jobs) >= limit:
            break
    return {"jobs": jobs, "count": len(jobs), "session_id": sid}


async def job_list(limit: int = 20) -> dict[str, Any]:
    return await _list_jobs(get_session_id() or "default", limit)



async def _start_cleanup_loop() -> None:
    global _cleanup_started
    if _cleanup_started:
        return
    _cleanup_started = True
    while True:
        await asyncio.sleep(3600)
        now = time.monotonic()
        stale_ids = []
        for job_id, task in list(_jobs.items()):
            created = _job_created_at.get(job_id, now)
            age_hours = (now - created) / 3600
            if task.done() and age_hours > _JOB_TTL_HOURS:
                try:
                    task.result()
                except Exception:  # noqa: BLE001
                    pass
                stale_ids.append(job_id)
            elif not task.done() and age_hours > 48:
                task.cancel()
                stale_ids.append(job_id)
        for job_id in stale_ids:
            _jobs.pop(job_id, None)
            _job_created_at.pop(job_id, None)
            _job_sessions.pop(job_id, None)
            _job_commands.pop(job_id, None)
        if stale_ids:
            logger.info("cleaned up %d stale local background jobs", len(stale_ids))


def _ensure_cleanup_started() -> None:
    asyncio.create_task(_start_cleanup_loop())


registry.register(
    name="run_in_background",
    description="Run a command in the background and get a job id immediately. Poll with job_output, stop with job_kill.",
    parameters={
        "type": "object",
        "properties": {"command": {"type": "string"}},
        "required": ["command"],
    },
    handler=run_in_background,
)

registry.register(
    name="job_output",
    description="Fetch a background job's result (completed) or its status (running).",
    parameters={
        "type": "object",
        "properties": {"job_id": {"type": "string"}},
        "required": ["job_id"],
    },
    handler=job_output,
    concurrency_safe=True,
)

registry.register(
    name="job_kill",
    description="Cancel a running background job.",
    parameters={
        "type": "object",
        "properties": {"job_id": {"type": "string"}},
        "required": ["job_id"],
    },
    handler=job_kill,
)

registry.register(
    name="job_list",
    description=(
        "List background jobs started in this session (newest first), including status, "
        "exit code and an output preview. Use this to recover job ids after a long task "
        "or to check what is still running."
    ),
    parameters={
        "type": "object",
        "properties": {
            "limit": {
                "type": "integer",
                "description": "Max jobs to return (default 20, max 100)",
                "default": 20,
            }
        },
        "required": [],
    },
    handler=job_list,
    concurrency_safe=True,
)
