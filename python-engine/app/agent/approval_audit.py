from __future__ import annotations

import json
import logging
from pathlib import Path
from typing import Any

from app.audit_log import utc_timestamp

logger = logging.getLogger(__name__)

APPROVAL_AUDIT_ENABLED = True

ARGS_MAX_CHARS = 2000

APPROVAL_AUDIT_FILENAME = "approval_audit.jsonl"

AUDIT_DIR: Path | None = None


def _audit_dir() -> Path:
    if AUDIT_DIR is not None:
        return AUDIT_DIR
    from app.config import settings
    from app.paths import log_dir

    return log_dir(
        getattr(settings, "log_dir", ""), getattr(settings, "data_dir", "")
    )


def _summarize_args(args: dict[str, Any] | None) -> str:
    if not args:
        return ""
    from app.subagent.redact import redact_text

    try:
        text = json.dumps(args, ensure_ascii=False, sort_keys=True, default=str)
    except (TypeError, ValueError):
        text = str(args)
    redacted, _hits = redact_text(text)
    if len(redacted) > ARGS_MAX_CHARS:
        dropped = len(redacted) - ARGS_MAX_CHARS
        return f"{redacted[:ARGS_MAX_CHARS]}...(truncated {dropped} chars)"
    return redacted


EVENT_ASKED = "asked"
EVENT_DECIDED = "decided"


def _base_entry(*, tool_call_id: str, tool: str, event: str) -> dict[str, Any]:
    from app.tools.context import get_session_id, get_tenant_id, get_user_id

    return {
        "ts": utc_timestamp(),
        "event": event,
        "tool_call_id": tool_call_id,
        "tool": tool,
        "tenant": get_tenant_id() or "",
        "user": get_user_id() or "",
        "session": get_session_id() or "",
    }


def _write_entry(entry: dict[str, Any]) -> None:
    log_dir = _audit_dir()
    log_dir.mkdir(parents=True, exist_ok=True)
    with (log_dir / APPROVAL_AUDIT_FILENAME).open("a", encoding="utf-8") as handle:
        handle.write(json.dumps(entry, ensure_ascii=False) + "\n")


def record_approval_request(
    *,
    tool_call_id: str,
    tool: str,
    level: str = "",
    reason: str = "",
    arguments: dict[str, Any] | None = None,
) -> None:
    if not APPROVAL_AUDIT_ENABLED:
        return
    try:
        entry = _base_entry(tool_call_id=tool_call_id, tool=tool, event=EVENT_ASKED)
        entry["level"] = level
        if reason:
            entry["reason"] = reason
        if arguments is not None:
            entry["original_arguments"] = _summarize_args(arguments)
        _write_entry(entry)
    except Exception:  # noqa: BLE001 — 审计失败不影响审批流程
        logger.warning("approval audit log write failed", exc_info=True)


def record_approval_decision(
    *,
    tool_call_id: str,
    tool: str,
    decision: str,
    reason: str = "",
    level_before: str = "",
    level_after: str = "",
    original_arguments: dict[str, Any] | None = None,
    edited_arguments: dict[str, Any] | None = None,
) -> None:
    if not APPROVAL_AUDIT_ENABLED:
        return
    try:
        entry = _base_entry(tool_call_id=tool_call_id, tool=tool, event=EVENT_DECIDED)
        entry["decision"] = decision
        entry["level_before"] = level_before
        entry["level_after"] = level_after
        if reason:
            entry["reason"] = reason
        if original_arguments is not None:
            entry["original_arguments"] = _summarize_args(original_arguments)
        if edited_arguments is not None:
            entry["edited_arguments"] = _summarize_args(edited_arguments)
        _write_entry(entry)
    except Exception:  # noqa: BLE001 — 审计失败不影响审批结果
        logger.warning("approval audit log write failed", exc_info=True)
