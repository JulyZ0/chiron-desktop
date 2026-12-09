from __future__ import annotations

import json
import logging
from pathlib import Path
from typing import Any

from app.audit_log import utc_timestamp

logger = logging.getLogger(__name__)

HOOK_AUDIT_ENABLED = True

HOOK_AUDIT_FILENAME = "hooks_audit.jsonl"

REASON_MAX_CHARS = 200

COMMAND_MAX_CHARS = 200

AUDIT_DIR: Path | None = None


def _audit_dir() -> Path:
    if AUDIT_DIR is not None:
        return AUDIT_DIR
    from app.config import settings
    from app.paths import log_dir

    return log_dir(
        getattr(settings, "log_dir", ""), getattr(settings, "data_dir", "")
    )


def _summarize_reason(reason: str) -> str:
    text = reason or ""
    try:
        from app.subagent.redact import redact_text

        text, _hits = redact_text(text)
    except Exception:  # noqa: BLE001 — 脱敏不可用不应阻断审计
        pass
    if len(text) > REASON_MAX_CHARS:
        return f"{text[:REASON_MAX_CHARS]}...(truncated)"
    return text


def _summarize_command(command: str) -> str:
    text = command or ""
    try:
        from app.subagent.redact import redact_text

        text, _hits = redact_text(text)
    except Exception:  # noqa: BLE001 — 脱敏不可用不应阻断审计
        pass
    if len(text) > COMMAND_MAX_CHARS:
        return f"{text[:COMMAND_MAX_CHARS]}...(truncated)"
    return text


def record_hook(
    *,
    event: str,
    hook: str,
    owner: str,
    tenant: str = "",
    user: str = "",
    session: str = "",
    duration_ms: int | None = None,
    exit_code: int | None = None,
    blocked: bool = False,
    outcome: str = "",
    reason: str | None = None,
    handler: str = "",
    command: str | None = None,
    truncated: bool = False,
) -> None:
    if not HOOK_AUDIT_ENABLED:
        return
    try:
        log_dir = _audit_dir()
        log_dir.mkdir(parents=True, exist_ok=True)
        entry: dict[str, Any] = {
            "ts": utc_timestamp(),
            "event": event,
            "hook": hook,
            "owner": owner,
            "tenant": tenant,
            "user": user,
            "session": session,
            "outcome": outcome,
            "blocked": blocked,
            "exit_code": exit_code,
        }
        if handler:
            entry["handler"] = handler
        if command:
            entry["command"] = _summarize_command(command)
        if truncated:
            entry["truncated"] = True
        if duration_ms is not None:
            entry["duration_ms"] = duration_ms
        if reason:
            entry["reason"] = _summarize_reason(reason)
        with (log_dir / HOOK_AUDIT_FILENAME).open("a", encoding="utf-8") as handle:
            handle.write(json.dumps(entry, ensure_ascii=False) + "\n")
    except Exception:  # noqa: BLE001 — 审计失败不影响 hook 执行结果
        logger.warning("hook audit log write failed", exc_info=True)
