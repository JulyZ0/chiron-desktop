from __future__ import annotations

import json
import logging
import time
from typing import Any

from app.redis_keys import rkey

logger = logging.getLogger(__name__)

EV_JOB_STARTED = "job.started"
EV_JOB_SETTLED = "job.settled"

ST_RUNNING = "running"
ST_COMPLETED = "completed"
ST_FAILED = "failed"
ST_DEFERRED = "deferred"
ST_DISCARDED = "discarded"

JOB_EVENTS_CHANNEL_NAME = "job:events"

MAX_ERROR_CHARS = 500


def job_events_channel() -> str:
    return rkey(JOB_EVENTS_CHANNEL_NAME)


def _redact_export(text: str) -> str:
    if not text:
        return text
    try:
        from app.subagent.redact import redact_text

        return redact_text(text)[0]
    except Exception:  # noqa: BLE001
        return text


def resolve_job_identity(payload_raw: str, task_id: str) -> tuple[str, str]:
    try:
        payload = json.loads(payload_raw or "{}")
    except (TypeError, ValueError):
        return task_id, ""
    if not isinstance(payload, dict):
        return task_id, ""
    job_id = str(payload.get("job_id") or task_id or "")
    session_id = str(payload.get("session_id") or "")
    return job_id, session_id


def job_event_payload(
    *,
    event: str,
    job_id: str,
    task_type: str,
    status: str,
    session_id: str = "",
    tenant_id: int = 0,
    error: str = "",
    ts: float | None = None,
) -> dict[str, Any]:
    return {
        "type": event,
        "job_id": job_id,
        "task_type": task_type,
        "status": status,
        "session_id": session_id,
        "error": _redact_export(error)[:MAX_ERROR_CHARS] if error else "",
        "ts": time.time() if ts is None else float(ts),
        "tenant_id": int(tenant_id or 0),
    }


def _count_failed(event: str) -> None:
    try:
        from app.observability.metrics import QUEUE_JOB_EVENT_FAILED

        QUEUE_JOB_EVENT_FAILED.labels(event=event).inc()
    except Exception:  # noqa: BLE001
        return


async def emit_job_event(
    redis: Any,
    *,
    event: str,
    job_id: str,
    task_type: str,
    status: str,
    session_id: str = "",
    tenant_id: int = 0,
    error: str = "",
    ts: float | None = None,
) -> dict[str, Any] | None:
    payload = job_event_payload(
        event=event,
        job_id=job_id,
        task_type=task_type,
        status=status,
        session_id=session_id,
        tenant_id=tenant_id,
        error=error,
        ts=ts,
    )
    try:
        await redis.publish(
            job_events_channel(), json.dumps(payload, ensure_ascii=False)
        )
    except Exception as exc:  # noqa: BLE001 - 旁路：投递失败只记日志
        _count_failed(event)
        logger.warning(
            "job event dropped (type=%s job=%s task=%s): %s",
            event,
            job_id,
            task_type,
            str(exc)[:160],
        )
        return None
    return payload
