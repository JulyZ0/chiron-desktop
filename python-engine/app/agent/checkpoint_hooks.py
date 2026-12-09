from __future__ import annotations

import logging
from pathlib import Path

from app.agent import checkpoint_service as cs
from app.agent import git_checkpoint as gc
from app.tools.sandbox import project_root

logger = logging.getLogger(__name__)


def _next_seq(root: Path, session_id: str) -> int:
    return gc.next_checkpoint_seq(root, session_id)


def turn_checkpoint_record(kind: str, *, state_dir: Path) -> cs.CheckpointRecord | None:
    try:
        from app.tools.context import get_tool_context

        if get_tool_context("shadow_root"):
            return None
        root = project_root()
        if root is None:
            return None
        session_id = _session_id()
        if not session_id:
            return None
        seq = _next_seq(root, session_id)
        return cs.attempt_checkpoint(
            root,
            session_id=session_id,
            seq=seq,
            kind=kind,
            state_dir=state_dir,
        )
    except Exception as exc:  # noqa: BLE001 — 见 docstring
        logger.warning("turn checkpoint hook failed kind=%s: %s", kind, exc)
        return None


def turn_checkpoint(kind: str, *, state_dir: Path) -> int | None:
    rec = turn_checkpoint_record(kind, state_dir=state_dir)
    if rec is None or not rec.succeeded:
        return None
    return rec.seq


def _session_id() -> str:
    from app.tools.context import get_session_id

    return get_session_id() or ""


def checkpoint_state_dir() -> Path:
    import os
    import tempfile

    env = os.environ.get("CHIRON_CHECKPOINT_STATE_DIR")
    if env:
        return Path(env)

    base: Path | None = None
    local = os.environ.get("LOCALAPPDATA")
    if local:
        base = Path(local) / "chiron" / "checkpoints"
    elif os.environ.get("XDG_STATE_HOME"):
        base = Path(os.environ["XDG_STATE_HOME"]) / "chiron" / "checkpoints"
    elif os.name != "nt" and os.environ.get("HOME"):
        base = Path(os.environ["HOME"]) / ".local" / "state" / "chiron" / "checkpoints"
    if base is None:
        base = Path(tempfile.gettempdir()) / "chiron-checkpoints"
    return base


INGEST_UNTRACKED_MAX = 5000


def _parse_ads(raw: str) -> list[dict[str, object]]:
    if not raw:
        return []
    import json

    try:
        parsed = json.loads(raw)
    except ValueError:
        return []
    if not isinstance(parsed, list):
        return []
    out: list[dict[str, object]] = []
    for item in parsed:
        if isinstance(item, dict) and item.get("name") and item.get("sha256"):
            out.append({
                "name": str(item["name"]),
                "sha256": str(item["sha256"]),
                "size": int(item.get("size") or 0),
            })
    return out


async def report_checkpoint(
    rec: cs.CheckpointRecord,
    *,
    session_id: str,
    turn_id: str = "",
    base_url: str | None = None,
    token: str | None = None,
    timeout: float = 5.0,
) -> bool:
    if not session_id or not rec.kind:
        return False
    if rec.succeeded and not rec.commit_sha:
        return False

    addr = (base_url or "").strip()
    tok = token
    if not addr or tok is None:
        try:
            from app.config import settings

            addr = addr or (settings.gateway_internal_url or "").strip()
            if tok is None:
                tok = settings.internal_token or ""
        except Exception as exc:  # noqa: BLE001 — 配置不可读就不上报
            logger.warning("checkpoint report: settings unavailable: %s", exc)
            return False
    if not addr:
        logger.debug("checkpoint report skipped: no gateway address configured")
        return False

    untracked = list(rec.untracked)
    truncated = 0
    if len(untracked) > INGEST_UNTRACKED_MAX:
        truncated = len(untracked) - INGEST_UNTRACKED_MAX
        logger.warning(
            "checkpoint report: untracked manifest truncated %d -> %d (session=%s seq=%s)",
            len(untracked), INGEST_UNTRACKED_MAX, session_id, rec.seq,
        )
        untracked = untracked[:INGEST_UNTRACKED_MAX]

    size_map = dict(rec.untracked_sizes)
    payload = {
        "session_id": session_id,
        "turn_id": turn_id,
        "seq": rec.seq,
        "kind": rec.kind,
        "commit_sha": rec.commit_sha,
        "tree_sha": rec.tree_sha,
        "parent_sha": rec.parent_sha or "",
        "head_sha": rec.head_sha or "",
        "ref_name": rec.ref_name,
        "branch_name": rec.branch_name,
        "backend": rec.backend,
        "repo_key": rec.repo_key,
        "trigger": rec.trigger or rec.kind,
        "head_before": rec.head_before,
        "head_after": rec.head_after,
        "branch_before": rec.branch_before,
        "branch_after": rec.branch_after,
        "branch_changed": rec.branch_changed,
        "exactness": rec.exactness,
        "git_config": dict(rec.git_config),
        "file_count": rec.file_count,
        "skipped_count": rec.skipped_count + truncated,
        "state": rec.state,
        "error": rec.error,
        "error_code": rec.error_code,
        "byte_size": rec.byte_size,
        "untracked": [
            {"path": path, "sha256": digest, "size": size_map.get(path, 0)}
            for path, digest in untracked
        ],
        "raw_files": [
            {"path": path, "sha256": digest, "mode": mode, "size": size}
            for path, digest, mode, size in rec.raw_files
        ],
        "fs_metadata": [
            {
                "path": path,
                "kind": kind,
                "mode": mode,
                "size": size,
                "mtime_ns": mtime_ns,
                "link_group": link_group,
                "acl_sha256": acl_sha256,
                "ads": _parse_ads(ads_json),
            }
            for path, kind, mode, size, mtime_ns, link_group, acl_sha256, ads_json
            in rec.fs_metadata
        ],
    }

    try:
        import httpx

        headers = {"X-Internal-Token": tok} if tok else {}
        async with httpx.AsyncClient(timeout=timeout) as client:
            resp = await client.post(
                addr.rstrip("/") + "/v1/internal/checkpoints",
                json=payload,
                headers=headers,
            )
        if resp.status_code >= 400:
            logger.warning(
                "checkpoint report rejected session=%s seq=%s: HTTP %s %s",
                session_id, rec.seq, resp.status_code, resp.text[:200],
            )
            return False
        try:
            root = project_root()
            if root is not None:
                await cs.cache_project_settings(
                    session_id, root, checkpoint_state_dir()
                )
        except Exception as exc:  # noqa: BLE001 — 缓存失败不影响上报结果
            logger.debug("checkpoint settings warm-up failed session=%s: %s", session_id, exc)
        return True
    except Exception as exc:  # noqa: BLE001 — 见 docstring
        logger.warning(
            "checkpoint report failed session=%s seq=%s: %s", session_id, rec.seq, exc
        )
        return False
