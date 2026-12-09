from __future__ import annotations

import logging
import time
from pathlib import Path
from typing import Any

logger = logging.getLogger(__name__)

KIND_PRE_APPLY = "pre_apply"
KIND_SHADOW_TURN = "shadow_turn"


def _state_dir() -> Path:
    from app.agent import checkpoint_hooks

    return checkpoint_hooks.checkpoint_state_dir()


def capture(
    root: Path,
    *,
    kind: str,
    session_id: str,
    state_dir: Path | None = None,
) -> dict[str, Any] | None:
    from app.agent import checkpoint_service as cs
    from app.agent import git_checkpoint as gc

    if not session_id:
        logger.warning("shadow checkpoint skipped: empty session id (kind=%s)", kind)
        return None
    state = state_dir or _state_dir()
    try:
        seq = gc.next_checkpoint_seq(root, session_id)
        record = cs.attempt_checkpoint(
            root,
            session_id=session_id,
            seq=seq,
            kind=kind,
            state_dir=state,
        )
    except Exception as exc:  # noqa: BLE001 — 建点失败不该让调用方崩
        logger.warning("shadow checkpoint failed kind=%s: %s", kind, exc)
        return None
    if record is None:
        return None
    return {
        "kind": kind,
        "seq": getattr(record, "seq", 0),
        "ref_name": getattr(record, "ref_name", ""),
        "commit_sha": getattr(record, "commit_sha", ""),
        "state": getattr(record, "state", ""),
        "succeeded": bool(getattr(record, "succeeded", False)),
        "file_count": int(getattr(record, "file_count", 0) or 0),
        "at": time.time(),
    }
