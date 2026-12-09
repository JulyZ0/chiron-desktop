from __future__ import annotations

import asyncio
import json
import logging
import os
import socket
from collections import deque
from pathlib import Path
from typing import Any

from app.audit_log import utc_timestamp

logger = logging.getLogger(__name__)

EXEC_AUDIT_ENABLED = True

COMMAND_MAX_CHARS = 500

EXEC_AUDIT_FILENAME = "exec_audit.jsonl"

AUDIT_DIR: Path | None = None

OUTCOME_OK = "ok"
OUTCOME_BLOCKED = "blocked"
OUTCOME_TIMEOUT = "timeout"
OUTCOME_ERROR = "error"
OUTCOME_CANCELLED = "cancelled"


def _audit_dir() -> Path:
    if AUDIT_DIR is not None:
        return AUDIT_DIR
    from app.config import settings
    from app.paths import log_dir

    return log_dir(
        getattr(settings, "log_dir", ""), getattr(settings, "data_dir", "")
    )


def _summarize_command(command: str) -> str:
    from app.subagent.redact import redact_text

    redacted, _hits = redact_text(command or "")
    if len(redacted) > COMMAND_MAX_CHARS:
        dropped = len(redacted) - COMMAND_MAX_CHARS
        return f"{redacted[:COMMAND_MAX_CHARS]}...(truncated {dropped} chars)"
    return redacted


def record_execution(
    *,
    tool: str,
    command: str,
    outcome: str,
    exit_code: int | None = None,
    reason: str | None = None,
    duration_ms: int | None = None,
    tenant: str | None = None,
    user: str | None = None,
    session: str | None = None,
) -> None:
    if not EXEC_AUDIT_ENABLED:
        return

    try:
        from app.tools.context import get_session_id, get_tenant_id, get_user_id

        entry: dict[str, Any] = {
            "ts": utc_timestamp(),
            "tool": tool,
            "tenant": get_tenant_id() if tenant is None else tenant,
            "user": get_user_id() if user is None else user,
            "session": get_session_id() if session is None else session,
            "command": _summarize_command(command),
            "outcome": outcome,
            "exit_code": exit_code,
        }
        if reason:
            entry["reason"] = reason
        if duration_ms is not None:
            entry["duration_ms"] = duration_ms
    except Exception:  # noqa: BLE001 — 审计失败不影响执行结果
        logger.warning("exec audit entry build failed", exc_info=True)
        return

    try:
        log_dir = _audit_dir()
        log_dir.mkdir(parents=True, exist_ok=True)
        with (log_dir / EXEC_AUDIT_FILENAME).open("a", encoding="utf-8") as handle:
            handle.write(json.dumps(entry, ensure_ascii=False) + "\n")
    except Exception:  # noqa: BLE001 — 审计失败不影响执行结果
        logger.warning("exec audit log write failed", exc_info=True)

    try:
        _enqueue_for_shipping(entry)
    except Exception:  # noqa: BLE001 — 审计失败不影响执行结果
        logger.warning("exec audit ship enqueue failed", exc_info=True)



SHIP_URL_ENV = "EXEC_AUDIT_SHIP_URL"
SHIP_BATCH_MAX = 100
SHIP_QUEUE_MAX = 1000
SHIP_MAX_ATTEMPTS = 3
SHIP_TIMEOUT_SECONDS = 5.0

_ship_queue: deque[dict[str, Any]] = deque(maxlen=SHIP_QUEUE_MAX)
_ship_task: asyncio.Task[None] | None = None
SHIP_STATS: dict[str, int] = {"enqueued": 0, "sent": 0, "dropped": 0, "failed_batches": 0}


def ship_enabled() -> bool:
    return EXEC_AUDIT_ENABLED and bool(os.getenv(SHIP_URL_ENV, "").strip())


def _ship_payload(entry: dict[str, Any]) -> dict[str, Any]:
    return {
        "tenant_id": entry.get("tenant", ""),
        "user_id": entry.get("user", ""),
        "session_id": entry.get("session", ""),
        "tool": entry.get("tool", ""),
        "command": entry.get("command", ""),
        "outcome": entry.get("outcome", ""),
        "exit_code": entry.get("exit_code"),
        "reason": entry.get("reason", ""),
        "duration_ms": entry.get("duration_ms") or 0,
        "ts": entry.get("ts", ""),
        "instance": socket.gethostname(),
    }


def _enqueue_for_shipping(entry: dict[str, Any]) -> None:
    global _ship_task
    if not ship_enabled():
        return
    if len(_ship_queue) == _ship_queue.maxlen:
        SHIP_STATS["dropped"] += 1
    _ship_queue.append(_ship_payload(entry))
    SHIP_STATS["enqueued"] += 1
    try:
        loop = asyncio.get_running_loop()
    except RuntimeError:
        logger.debug("exec audit ship: no running loop, record only on disk")
        return
    if _ship_task is None or _ship_task.done():
        _ship_task = loop.create_task(_ship_loop())


def _drain(limit: int) -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    while _ship_queue and len(out) < limit:
        out.append(_ship_queue.popleft())
    return out


async def _post_batch(batch: list[dict[str, Any]]) -> bool:
    url = os.getenv(SHIP_URL_ENV, "").strip()
    if not url:
        return False
    from app.config import settings

    token = getattr(settings, "internal_token", "") or os.getenv("INTERNAL_TOKEN", "")
    try:
        from app.http_client import shared_client

        async with shared_client(timeout=SHIP_TIMEOUT_SECONDS) as client:
            resp = await client.post(
                url, json={"records": batch}, headers={"X-Internal-Token": token}
            )
            if resp.is_success:
                return True
            logger.warning(
                "exec audit ship failed: status=%s body=%s", resp.status_code, resp.text[:200]
            )
            return False
    except Exception as exc:  # noqa: BLE001 — 发货失败不影响执行，也不影响落盘
        logger.warning("exec audit ship transport error: %s", exc)
        return False


async def _ship_loop() -> None:
    while True:
        batch = _drain(SHIP_BATCH_MAX)
        if not batch:
            return
        for attempt in range(1, SHIP_MAX_ATTEMPTS + 1):
            if await _post_batch(batch):
                SHIP_STATS["sent"] += len(batch)
                break
            if attempt < SHIP_MAX_ATTEMPTS:
                await asyncio.sleep(0.5 * attempt)
        else:
            SHIP_STATS["failed_batches"] += 1
            SHIP_STATS["dropped"] += len(batch)
            logger.warning(
                "exec audit ship dropped %d records after %d attempts",
                len(batch),
                SHIP_MAX_ATTEMPTS,
            )


async def flush_ship_queue() -> int:
    sent = 0
    while True:
        batch = _drain(SHIP_BATCH_MAX)
        if not batch:
            return sent
        if await _post_batch(batch):
            sent += len(batch)
            SHIP_STATS["sent"] += len(batch)
        else:
            SHIP_STATS["failed_batches"] += 1
            SHIP_STATS["dropped"] += len(batch)
