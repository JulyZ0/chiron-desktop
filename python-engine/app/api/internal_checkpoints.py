from __future__ import annotations

import logging
from pathlib import Path
from typing import Any

from fastapi import APIRouter, HTTPException, Request
from pydantic import BaseModel, Field

from app.agent import checkpoint_hooks
from app.agent import checkpoint_maintenance as cm
from app.agent import git_checkpoint as gc
from app.api.internal_auth import _verify_gateway_key

logger = logging.getLogger(__name__)

router = APIRouter(prefix="/v1/internal/checkpoints", tags=["internal"])

MAX_GC_ROOTS = 200


class DiffRequest(BaseModel):
    root: str = Field(..., min_length=1, max_length=4096)
    commit_sha: str = Field(..., min_length=1, max_length=64)
    session_id: str = Field("", max_length=128)
    checkpoint_id: str = Field("", max_length=64)
    backend: str = Field("", max_length=16)
    repo_key: str = Field("", max_length=64)
    raw_files: dict[str, str] = Field(default_factory=dict)


class GcRequest(BaseModel):
    root: str = Field("", max_length=4096)
    roots: list[str] = Field(default_factory=list)
    retention_days: int = Field(90, description="保留期（天）；0 = 未引用即删")
    dry_run: bool = Field(True, description="默认只预演，不删文件")
    prune_refs: bool = Field(False, description="删除数据库中已不存在的检查点 ref")


def _abs_dir(raw: str) -> Path:
    text = (raw or "").strip()
    if not text:
        raise HTTPException(status_code=400, detail="root is required")
    path = Path(text)
    if not path.is_absolute():
        raise HTTPException(status_code=400, detail="root must be an absolute path")
    if not path.is_dir():
        raise HTTPException(status_code=409, detail="workspace root no longer exists")
    return path


async def _load_untracked(
    *, checkpoint_id: str, commit_sha: str, session_id: str
) -> tuple[dict[str, str] | None, int | None]:
    try:
        from app.db_client import get_db_client

        db = get_db_client()
        cid = checkpoint_id.strip()
        if not cid and commit_sha:
            row = await db.fetch_one(
                """SELECT id FROM project_checkpoints
                    WHERE commit_sha = $1 AND ($2 = '' OR session_id = $2)
                    ORDER BY created_at DESC LIMIT 1""",
                [commit_sha, session_id],
            )
            if row:
                cid = str(row.get("id") or "")
        if not cid:
            return None, None
        expected: int | None = None
        head = await db.fetch_one(
            "SELECT COALESCE(file_count, 0) AS file_count FROM project_checkpoints WHERE id = $1",
            [cid],
        )
        if head:
            try:
                expected = int(head.get("file_count") or 0)
            except (TypeError, ValueError):
                expected = None
        rows = await db.fetch_all(
            "SELECT path, sha256 FROM checkpoint_untracked WHERE checkpoint_id = $1",
            [cid],
        ) or []
        manifest = {
            str(r.get("path") or ""): str(r.get("sha256") or "") for r in rows
        }
        manifest.pop("", None)
        return manifest, expected
    except Exception as exc:  # noqa: BLE001 — 读不到清单不影响跟踪文件的预览
        logger.warning("checkpoint diff: untracked manifest unavailable: %s", exc)
        return None, None


@router.post("/diff")
async def checkpoint_diff(body: DiffRequest, request: Request) -> dict[str, Any]:
    _verify_gateway_key(request)
    root = _abs_dir(body.root)

    untracked, expected_files = await _load_untracked(
        checkpoint_id=body.checkpoint_id,
        commit_sha=body.commit_sha,
        session_id=body.session_id,
    )

    try:
        result = cm.preview_diff(
            root,
            commit_sha=body.commit_sha,
            untracked=untracked,
            state_dir=checkpoint_hooks.checkpoint_state_dir(),
            session_id=body.session_id,
            expected_files=expected_files,
            backend=body.backend,
            repo_key=body.repo_key,
            raw_files=body.raw_files,
        )
    except gc.GitError as exc:
        logger.warning("checkpoint diff failed root=%s: %s", root, exc)
        raise HTTPException(status_code=409, detail=str(exc)) from exc
    except OSError as exc:
        logger.warning("checkpoint diff io failed root=%s: %s", root, exc)
        raise HTTPException(status_code=409, detail=str(exc)) from exc

    out = result.as_dict()
    out["untracked_known"] = untracked is not None
    return out


async def _reference_sets() -> tuple[set[str], set[str]]:
    from app.db_client import get_db_client

    db = get_db_client()
    live_rows = await db.fetch_all(
        """SELECT DISTINCT u.sha256 AS sha256
             FROM checkpoint_untracked u
             JOIN project_checkpoints c ON c.id = u.checkpoint_id
           UNION
           SELECT DISTINCT r.sha256 AS sha256
             FROM checkpoint_raw_files r
             JOIN project_checkpoints c ON c.id = r.checkpoint_id"""
    )
    all_rows = await db.fetch_all(
        """SELECT DISTINCT sha256 FROM checkpoint_untracked
           UNION
           SELECT DISTINCT sha256 FROM checkpoint_raw_files"""
    )
    live = {str(r.get("sha256") or "").strip() for r in live_rows}
    every = {str(r.get("sha256") or "").strip() for r in all_rows}
    live.discard("")
    every.discard("")
    return live, every


@router.post("/gc")
async def checkpoint_gc(body: GcRequest, request: Request) -> dict[str, Any]:
    _verify_gateway_key(request)

    raw_roots = [r for r in ([body.root] if body.root.strip() else []) + list(body.roots) if r.strip()]
    if len(raw_roots) > MAX_GC_ROOTS:
        raise HTTPException(status_code=400, detail=f"too many roots (max {MAX_GC_ROOTS})")
    roots: list[Path] = []
    for raw in raw_roots:
        try:
            roots.append(_abs_dir(raw))
        except HTTPException:
            continue

    try:
        live, every = await _reference_sets()
    except Exception as exc:  # noqa: BLE001 — 见模块头：读不到引用就不许删
        logger.error("checkpoint gc aborted: reference set unavailable: %s", exc)
        raise HTTPException(
            status_code=503,
            detail="database unavailable; gc aborted (refusing to delete without reference set)",
        ) from exc

    retention = cm.clamp_retention_days(body.retention_days)
    try:
        report = cm.gc_execute(
            checkpoint_hooks.checkpoint_state_dir() / "untracked",
            roots=roots,
            referenced=live,
            manifest_digests=every,
            retention_days=retention,
            dry_run=bool(body.dry_run),
        )
    except OSError as exc:
        logger.warning("checkpoint gc io failed: %s", exc)
        raise HTTPException(status_code=409, detail=str(exc)) from exc

    out = report.as_dict()
    out["retention_days"] = retention
    patch_report = cm.gc_patches(
        checkpoint_hooks.checkpoint_state_dir() / "patches",
        retention_days=retention,
        dry_run=bool(body.dry_run),
    )
    out["patches_scanned"] = patch_report["scanned"]
    out["patches_deleted"] = patch_report["deleted"]
    out["patches_freed_bytes"] = patch_report["freed_bytes"]
    if body.prune_refs:
        try:
            from app.db_client import get_db_client

            rows = await get_db_client().fetch_all(
                "SELECT session_id, seq, kind FROM project_checkpoints"
            ) or []
            live_keys = {
                (str(r.get("session_id") or ""), int(r.get("seq") or 0), str(r.get("kind") or ""))
                for r in rows
            }
            planned, deleted = cm.prune_orphan_refs(
                roots,
                live_keys=live_keys,
                older_than_days=7,
                dry_run=bool(body.dry_run),
            )
            shadow_root = checkpoint_hooks.checkpoint_state_dir() / "shadow"
            shadow_repos = [
                p for p in shadow_root.iterdir() if p.is_dir() and (p / "HEAD").exists()
            ] if shadow_root.is_dir() else []
            if shadow_repos:
                planned2, deleted2 = cm.prune_orphan_refs(
                    shadow_repos,
                    live_keys=live_keys,
                    older_than_days=7,
                    dry_run=bool(body.dry_run),
                    assume_repo=True,
                )
                planned += planned2
                deleted += deleted2
            out["refs_pruned_planned"] = planned
            out["refs_pruned"] = deleted
        except Exception as exc:  # noqa: BLE001 — 清理 ref 是附加项，失败不影响 CAS 结果
            logger.warning("checkpoint ref prune failed: %s", exc)
            out["refs_prune_error"] = "ref prune failed"
    return out
