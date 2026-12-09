from __future__ import annotations

import json
import logging
from collections.abc import Mapping
from pathlib import Path
from typing import Any, cast

from fastapi import APIRouter, HTTPException, Request
from pydantic import BaseModel, Field

from app.agent import checkpoint_hooks
from app.agent import checkpoint_maintenance as cm
from app.agent import checkpoint_service as cs
from app.agent import git_checkpoint as gc
from app.api.internal_auth import _verify_gateway_key

logger = logging.getLogger(__name__)

router = APIRouter(prefix="/v1/checkpoints", tags=["checkpoints"])

MAX_RESTORE_PATHS = 2000

MAX_INDEX_PATCH_BYTES = 2 * 1024 * 1024


class IndexRequest(BaseModel):
    checkpoint_id: str = Field(..., min_length=1, max_length=64)
    root: str | None = Field(
        None,
        max_length=4096,
        description="可信网关为 client 项目传入的服务端镜像根；本地项目不要传",
    )
    mode: str = Field(..., description="stage = 同步到快照；reset = 丢弃暂存改动")
    paths: list[str] = Field(
        default_factory=list, description="要处理的路径（通常是回滚结果里的 index_stale）"
    )


class RestoreRequest(BaseModel):
    checkpoint_id: str = Field(..., min_length=1, max_length=64)
    root: str | None = Field(
        None,
        max_length=4096,
        description="可信网关为 client 项目传入的服务端镜像根；本地项目不要传",
    )
    allow_delete: bool = Field(
        False, description="是否删除快照之后新增的文件（默认否）"
    )
    paths: list[str] | None = Field(
        None, description="只回滚这些路径；None = 全部"
    )
    skip_backup: bool = Field(
        False,
        description="跳过回滚前自动备份；仅供网关撤回 client 镜像时使用",
    )


def _as_int(value: object) -> int:
    try:
        return int(cast(Any, value))
    except (TypeError, ValueError):
        return 0


def _git_config(raw: object) -> dict[str, str]:
    if isinstance(raw, Mapping):
        return {str(k): str(v) for k, v in raw.items() if str(k) and v is not None}
    if isinstance(raw, (str, bytes)):
        try:
            parsed = json.loads(raw)
        except (TypeError, ValueError):
            return {}
        if isinstance(parsed, Mapping):
            return {str(k): str(v) for k, v in parsed.items() if str(k) and v is not None}
    return {}


def _fs_metadata_of(rows: list[dict[str, Any]]) -> list[gc.FsMetadata]:
    out: list[gc.FsMetadata] = []
    for row in rows:
        path = str(row.get("path") or "")
        if not path:
            continue
        ads: list[tuple[str, str, int]] = []
        raw_ads = row.get("ads_manifest")
        if isinstance(raw_ads, str) and raw_ads:
            try:
                parsed = json.loads(raw_ads)
            except ValueError:
                parsed = []
            if isinstance(parsed, list):
                for item in parsed:
                    if isinstance(item, dict) and item.get("name") and item.get("sha256"):
                        ads.append((
                            str(item["name"]),
                            str(item["sha256"]),
                            _as_int(item.get("size")),
                        ))
        out.append(gc.FsMetadata(
            path=path,
            kind=str(row.get("kind") or "file"),
            mode=_as_int(row.get("mode")),
            size=_as_int(row.get("size")),
            mtime_ns=None if row.get("mtime_ns") is None else _as_int(row.get("mtime_ns")),
            link_group=str(row.get("link_group") or ""),
            acl_sha256=str(row.get("acl_sha256") or ""),
            ads=tuple(ads),
        ))
    return out


def _split_paths(paths: list[str] | None) -> list[str] | None:
    if paths is None:
        return None
    if len(paths) > MAX_RESTORE_PATHS:
        raise HTTPException(
            status_code=400,
            detail=f"too many paths (max {MAX_RESTORE_PATHS})",
        )
    out: list[str] = []
    for raw in paths:
        p = raw.replace("\\", "/").strip()
        if not p or p.startswith("/") or (len(p) > 1 and p[1] == ":"):
            raise HTTPException(status_code=400, detail=f"invalid path: {raw}")
        if ".." in p.split("/"):
            raise HTTPException(status_code=400, detail=f"invalid path: {raw}")
        out.append(p)
    return out


@router.post("/restore")
async def restore_checkpoint(request: Request, body: RestoreRequest) -> dict[str, Any]:
    _verify_gateway_key(request)

    from app.db_client import get_db_client

    db = get_db_client()
    row = await db.fetch_one(
        """SELECT c.ref_name, c.tree_sha, c.commit_sha, c.session_id, c.state,
                  COALESCE(c.file_count, 0) AS file_count,
                  COALESCE(c.backend,'') AS backend,
                  COALESCE(c.repo_key,'') AS repo_key,
                  c.git_config,
                  c.workspace_id, w.root_path AS root_path,
                  COALESCE(s.trust_filters, false) AS trust_filters
             FROM project_checkpoints c
             JOIN session_map_workspaces w ON w.id = c.workspace_id
             LEFT JOIN project_checkpoint_settings s ON s.workspace_id = c.workspace_id
            WHERE c.id = $1""",
        [body.checkpoint_id],
    )
    if not row:
        raise HTTPException(status_code=404, detail="checkpoint not found")
    if str(row.get("state") or "ok") != "ok":
        raise HTTPException(
            status_code=409,
            detail=f"checkpoint state is {row.get('state')!r}, not 'ok'",
        )
    root_raw = str(body.root or row.get("root_path") or "").strip()
    if not root_raw:
        raise HTTPException(status_code=409, detail="workspace has no root path")
    root = Path(root_raw)
    if body.root is not None and not root.is_absolute():
        raise HTTPException(status_code=400, detail="trusted root must be absolute")
    if not root.is_dir():
        raise HTTPException(status_code=409, detail="workspace root no longer exists")

    tree = str(row.get("tree_sha") or "")
    if not tree:
        raise HTTPException(status_code=409, detail="checkpoint has no tree")

    manifest = await db.fetch_all(
        "SELECT path, sha256 FROM checkpoint_untracked WHERE checkpoint_id = $1",
        [body.checkpoint_id],
    ) or []
    untracked = {
        str(r.get("path") or ""): str(r.get("sha256") or "") for r in manifest
    }
    untracked.pop("", None)

    raw_rows = await db.fetch_all(
        "SELECT path, sha256, mode FROM checkpoint_raw_files WHERE checkpoint_id = $1",
        [body.checkpoint_id],
    ) or []
    raw_files = {
        str(r.get("path") or ""): str(r.get("sha256") or "")
        for r in raw_rows
    }
    raw_files.pop("", None)
    raw_modes = {
        str(r.get("path") or ""): str(r.get("mode") or "100644")
        for r in raw_rows
        if str(r.get("path") or "")
    }

    try:
        fs_rows = await db.fetch_all(
            """SELECT path, kind, COALESCE(mode,0) AS mode, COALESCE(size,0) AS size,
                      mtime_ns, COALESCE(link_group,'') AS link_group,
                      COALESCE(acl_sha256,'') AS acl_sha256,
                      COALESCE(ads_manifest,'[]'::jsonb)::text AS ads_manifest
                 FROM checkpoint_fs_metadata
                WHERE checkpoint_id = $1""",
            [body.checkpoint_id],
        ) or []
    except Exception as exc:  # noqa: BLE001 — 元数据是增强项
        logger.warning("checkpoint fs metadata unavailable id=%s: %s", body.checkpoint_id, exc)
        fs_rows = []
    fs_metadata = _fs_metadata_of(fs_rows)

    state_dir = checkpoint_hooks.checkpoint_state_dir()
    session_id = str(row.get("session_id") or "")
    index_file = state_dir / f"snap-{session_id}.idx"
    backend = str(row.get("backend") or "")
    stored_repo_key = str(row.get("repo_key") or "")

    restore_paths = _split_paths(body.paths)
    shadow = cs.shadow_git_dir(root, state_dir)
    cs.begin_restore_intent(
        state_dir,
        checkpoint_id=str(body.checkpoint_id),
        root=root,
    )
    try:
        try:
            gc.resolve_layout(root)
            current_is_git = True
            plain = False
        except gc.GitError:
            current_is_git = False
            if not (shadow / "HEAD").exists():
                raise
            plain = True

        if backend == "plain":
            plain = True
        elif backend == "git":
            if not current_is_git:
                raise HTTPException(
                    status_code=409,
                    detail="checkpoint repository not found: checkpoint was created in a git repo "
                           "but this directory is no longer one",
                )
            plain = False
            cur_backend, cur_key = cs._repo_identity(
                root, plain=False, state_dir=state_dir, index_file=index_file
            )
            if stored_repo_key and cur_key and stored_repo_key != cur_key:
                raise HTTPException(
                    status_code=409,
                    detail="checkpoint belongs to a different repository (project was moved or re-initialized)",
                )
        else:
            plain = not current_is_git
            commit_sha = str(row.get("commit_sha") or "")
            if not plain and commit_sha:
                exists = gc._run_git(
                    root, "rev-parse", "--verify", "--quiet", f"{commit_sha}^{{commit}}"
                )
                if exists.returncode != 0 and (shadow / "HEAD").exists():
                    shadow_exists = gc._run_git(
                        shadow, "rev-parse", "--verify", "--quiet", f"{commit_sha}^{{commit}}"
                    )
                    if shadow_exists.returncode == 0:
                        plain = True

        pre_restore: dict[str, Any] | None = None
        if session_id and body.paths is None and not body.allow_delete and not body.skip_backup:
            try:
                pre_seq = checkpoint_hooks._next_seq(root, session_id)
                pre_rec = cs.attempt_checkpoint(
                    root,
                    session_id=session_id,
                    seq=pre_seq,
                    kind="pre_restore",
                    state_dir=state_dir,
                )
                if pre_rec is not None and pre_rec.succeeded:
                    reported = await checkpoint_hooks.report_checkpoint(
                        pre_rec, session_id=session_id
                    )
                    if reported:
                        pre_restore = {
                            "session_id": session_id,
                            "seq": pre_rec.seq,
                            "kind": pre_rec.kind,
                            "repo_key": pre_rec.repo_key,
                            "commit_sha": pre_rec.commit_sha,
                        }
            except Exception as exc:  # noqa: BLE001 — 备份失败不能阻断回滚
                logger.warning("pre-restore checkpoint failed id=%s: %s", body.checkpoint_id, exc)

        staged_before: set[str] = set()
        if not plain:
            try:
                staged_before = set(gc.staged_paths(root))
            except Exception:  # noqa: BLE001
                staged_before = set()

        if plain:
            expected = _as_int(row.get("file_count"))
            if expected > len(untracked):
                raise HTTPException(
                    status_code=409,
                    detail=(
                        f"checkpoint file manifest is incomplete: "
                        f"{len(untracked)} of {expected} files known; "
                        "refusing to restore a partial snapshot"
                    ),
                )
            result = cs.restore_plain_directory(
                root,
                manifest=untracked,
                store_root=state_dir / "untracked",
                paths=restore_paths,
                allow_delete=body.allow_delete,
                fs_metadata=fs_metadata,
                precheck=True,
            )
        else:
            tree_paths, non_regular = gc._tree_entries(root, tree)
            target = gc.Snapshot(
                tree=tree,
                untracked=untracked,
                tree_paths=frozenset(tree_paths),
                non_regular=frozenset(non_regular),
                raw=raw_files,
                raw_modes=raw_modes,
                git_config=_git_config(row.get("git_config")),
            )
            result = gc.restore(
                root,
                target=target,
                store_root=state_dir / "untracked",
                paths=restore_paths,
                allow_delete=body.allow_delete,
                trust_filters=bool(row.get("trust_filters")),
                index_file=index_file,
                fs_metadata=fs_metadata,
                precheck=True,
            )
    except gc.GitError as exc:
        logger.warning("checkpoint restore failed id=%s: %s", body.checkpoint_id, exc)
        raise HTTPException(status_code=409, detail=str(exc)) from exc
    except OSError as exc:
        logger.warning("checkpoint restore io failed id=%s: %s", body.checkpoint_id, exc)
        raise HTTPException(status_code=409, detail=str(exc)) from exc
    finally:
        cs.finish_restore_intent(state_dir)

    if result.ok:
        try:
            await db.execute(
                "UPDATE project_checkpoints SET applied_at = NOW() WHERE id = $1",
                [body.checkpoint_id],
            )
        except Exception as exc:  # noqa: BLE001 — 记账失败不该让回滚看起来失败
            logger.warning("checkpoint applied_at update failed id=%s: %s",
                           body.checkpoint_id, exc)

    affected = set(result.written) | set(result.added) | set(result.deleted)
    index_stale = sorted(staged_before & affected)

    shadow_stale: dict[str, Any] | None = None
    if result.ok and affected:
        try:
            from app.shadow import manager as shadow_manager

            workspace = str(row.get("workspace_id") or "")
            if workspace and shadow_manager.mark_stale(
                workspace, "checkpoint_restore", sorted(affected)
            ):
                shadow_stale = {
                    "project_id": workspace,
                    "reason": "checkpoint_restore",
                    "affected": len(affected),
                }
        except Exception as exc:  # noqa: BLE001 — 标记失败不该让回滚看起来失败
            logger.warning("shadow stale mark failed workspace=%s: %s",
                           row.get("workspace_id"), exc)

    return {
        "ok": result.ok,
        "written": list(result.written),
        "added": list(result.added),
        "deleted": list(result.deleted),
        "pruned_dirs": list(result.pruned_dirs),
        "failed": [{"path": p, "error": e} for p, e in result.failed],
        "skipped_removed": list(result.skipped_removed),
        "protected_removed": list(result.protected_removed),
        "sparse_skipped": list(result.sparse_skipped),
        "filters_neutralized": list(result.filters_neutralized),
        "metadata_dirs": list(result.metadata_dirs),
        "metadata_failed": [{"path": p, "error": e} for p, e in result.metadata_failed],
        "lfs_fetched": list(result.lfs_fetched),
        "unsupported": list(result.unsupported),
        "index_stale": index_stale,
        "pre_restore": pre_restore,
        "shadow_stale": shadow_stale,
        "conflicts": [
            {"path": v.path, "kind": v.kind, "risky": v.risky, "detail": v.detail}
            for v in result.verdicts
        ],
        "conflict_coverage": result.coverage,
        "has_conflicts": result.has_conflicts,
    }


@router.post("/index")
async def checkpoint_index(request: Request, body: IndexRequest) -> dict[str, Any]:
    _verify_gateway_key(request)

    mode = (body.mode or "").strip().lower()
    if mode not in ("stage", "reset"):
        raise HTTPException(status_code=400, detail="mode must be 'stage' or 'reset'")
    paths = _split_paths(body.paths)
    if not paths:
        raise HTTPException(status_code=400, detail="paths is required")

    from app.db_client import get_db_client

    row = await get_db_client().fetch_one(
        """SELECT COALESCE(c.backend,'') AS backend,
                  COALESCE(c.workspace_id,'') AS workspace_id,
                  w.root_path AS root_path
             FROM project_checkpoints c
             JOIN session_map_workspaces w ON w.id = c.workspace_id
            WHERE c.id = $1""",
        [body.checkpoint_id],
    )
    if not row:
        raise HTTPException(status_code=404, detail="checkpoint not found")
    if str(row.get("backend") or "") == "plain":
        raise HTTPException(
            status_code=409,
            detail="plain checkpoint: the project has no git index to update",
        )

    root_raw = str(body.root or row.get("root_path") or "").strip()
    if not root_raw:
        raise HTTPException(status_code=409, detail="workspace has no root path")
    root = Path(root_raw)
    if body.root is not None and not root.is_absolute():
        raise HTTPException(status_code=400, detail="trusted root must be absolute")
    if not root.is_dir():
        raise HTTPException(status_code=409, detail="workspace root no longer exists")

    try:
        gc.resolve_layout(root)
    except gc.GitError as exc:
        raise HTTPException(status_code=409, detail=str(exc)) from exc

    try:
        patch = gc.index_patch(root, paths)
        truncated = len(patch) > MAX_INDEX_PATCH_BYTES
        patch_sha = cm.put_patch(
            checkpoint_hooks.checkpoint_state_dir() / "patches",
            body.checkpoint_id,
            patch,
        )
        done, failed = gc.apply_index_action(root, mode=mode, paths=paths)
    except gc.GitError as exc:
        logger.warning("checkpoint index failed id=%s: %s", body.checkpoint_id, exc)
        raise HTTPException(status_code=409, detail=str(exc)) from exc

    return {
        "ok": not failed,
        "mode": mode,
        "done": done,
        "failed": [{"path": p, "error": e} for p, e in failed],
        "patch_bytes": len(patch),
        "patch_truncated": truncated,
        "patch_sha": patch_sha,
        "patch_text": "" if truncated else patch.decode("utf-8", errors="replace"),
    }


class PatchRequest(BaseModel):
    checkpoint_id: str = Field(..., min_length=1, max_length=64)
    sha: str = Field(..., min_length=64, max_length=64)


@router.post("/patch")
async def checkpoint_patch(request: Request, body: PatchRequest) -> dict[str, Any]:
    _verify_gateway_key(request)
    data = cm.get_patch(
        checkpoint_hooks.checkpoint_state_dir() / "patches",
        body.checkpoint_id,
        body.sha,
    )
    if data is None:
        raise HTTPException(status_code=404, detail="patch not found")
    return {
        "sha": body.sha.lower(),
        "bytes": len(data),
        "text": data.decode("utf-8", errors="replace"),
    }
