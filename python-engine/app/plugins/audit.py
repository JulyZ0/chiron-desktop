from __future__ import annotations

import json
import logging
from pathlib import Path
from typing import Any

from app.audit_log import utc_timestamp

logger = logging.getLogger(__name__)

PLUGIN_AUDIT_ENABLED = True

PLUGIN_AUDIT_FILENAME = "plugin_audit.jsonl"

AUDIT_DIR: Path | None = None


def _audit_dir() -> Path:
    if AUDIT_DIR is not None:
        return AUDIT_DIR
    from app.config import settings
    from app.paths import log_dir

    return log_dir(
        getattr(settings, "log_dir", ""), getattr(settings, "data_dir", "")
    )


def record_plugin(
    *,
    plugin: str,
    action: str = "execute",
    user_id: str = "",
    duration_ms: int | None = None,
    success: bool = True,
    error: str | None = None,
    input_keys: list[str] | None = None,
) -> None:
    if not PLUGIN_AUDIT_ENABLED:
        return
    try:
        from app.tools.context import get_session_id, get_tenant_id, get_user_id

        log_dir = _audit_dir()
        log_dir.mkdir(parents=True, exist_ok=True)
        entry: dict[str, Any] = {
            "ts": utc_timestamp(),
            "plugin": plugin,
            "action": action,
            "tenant": get_tenant_id() or "",
            "user": user_id or get_user_id() or "",
            "session": get_session_id() or "",
            "success": bool(success),
        }
        if duration_ms is not None:
            entry["duration_ms"] = duration_ms
        if error:
            entry["error"] = error
        if input_keys is not None:
            entry["input_keys"] = sorted(input_keys)
        with (log_dir / PLUGIN_AUDIT_FILENAME).open("a", encoding="utf-8") as handle:
            handle.write(json.dumps(entry, ensure_ascii=False) + "\n")
    except Exception:  # noqa: BLE001 — 审计失败不影响插件执行结果
        logger.warning("plugin audit log write failed", exc_info=True)
