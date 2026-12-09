from __future__ import annotations

import logging

logger = logging.getLogger(__name__)


def memory_writes_allowed() -> bool:
    try:
        from app.middleware.privacy_middleware import is_no_retention
    except Exception:  # noqa: BLE001 - 中间件不可用时按正常模式（与 history_writer 一致）
        return True
    if is_no_retention():
        logger.debug("memory: skip persist under no_retention")
        return False
    return True
