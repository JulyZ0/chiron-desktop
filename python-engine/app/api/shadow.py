"""影子工作区内部端点（Go 网关代理调用，X-Internal-Token 鉴权）。

Go 侧负责项目归属校验；这里只执行文件操作。请求体显式带 ``root`` / ``project_id``，
不依赖引擎的会话上下文，便于 apply/discard 在回合之外执行。
"""

from __future__ import annotations

import asyncio
from pathlib import Path
from typing import Any

from fastapi import APIRouter, HTTPException, Request

from app.api.internal_auth import verify_gateway_key
from app.isolation_policy import CredentialPolicy
from app.shadow import manager

router = APIRouter(prefix="/v1/internal/shadow", tags=["shadow"])


def _credential(value: Any) -> CredentialPolicy:
    try:
        return CredentialPolicy(str(value or "").strip().lower())
    except ValueError:
        return CredentialPolicy.STANDARD


def _root(value: Any) -> Path:
    raw = str(value or "").strip()
    if not raw:
        raise HTTPException(status_code=400, detail="root is required")
    path = Path(raw)
    if not path.is_absolute() or not path.is_dir():
        raise HTTPException(status_code=400, detail="root must be an existing absolute directory")
    return path


def _project(value: Any) -> str:
    raw = str(value or "").strip()
    if not raw:
        raise HTTPException(status_code=400, detail="project_id is required")
    return raw


async def _body(request: Request) -> dict[str, Any]:
    verify_gateway_key(request)
    try:
        payload = await request.json()
    except ValueError:
        raise HTTPException(status_code=400, detail="invalid JSON body") from None
    if not isinstance(payload, dict):
        raise HTTPException(status_code=400, detail="body must be an object")
    return payload


@router.post("/status")
async def shadow_status(request: Request) -> dict[str, Any]:
    body = await _body(request)
    root, project_id = _root(body.get("root")), _project(body.get("project_id"))
    return await manager.status(root, project_id)


@router.post("/apply")
async def shadow_apply(request: Request) -> dict[str, Any]:
    body = await _body(request)
    root, project_id = _root(body.get("root")), _project(body.get("project_id"))
    paths = body.get("paths")
    only_paths = [str(item) for item in paths] if isinstance(paths, list) else None
    return await manager.apply_shadow(
        root,
        project_id,
        credential_policy=_credential(body.get("credential_policy")),
        allow_delete=bool(body.get("allow_delete")),
        only_paths=only_paths,
        # 真实仓库分支/HEAD 漂移时默认中止；force 是用户显式接受该上下文的唯一入口。
        force=bool(body.get("force")),
    )


@router.post("/discard")
async def shadow_discard(request: Request) -> dict[str, Any]:
    body = await _body(request)
    root, project_id = _root(body.get("root")), _project(body.get("project_id"))
    return await manager.discard_shadow(root, project_id)


@router.post("/rebuild")
async def shadow_rebuild(request: Request) -> dict[str, Any]:
    body = await _body(request)
    root, project_id = _root(body.get("root")), _project(body.get("project_id"))
    try:
        worktree = await manager.rebuild_shadow(
            root,
            project_id,
            credential_policy=_credential(body.get("credential_policy")),
        )
    except Exception as exc:  # noqa: BLE001 — busy/创建失败都返回结构化 409
        raise HTTPException(status_code=409, detail=str(exc)) from exc
    return {"ok": True, "project_id": project_id, "shadow_root": str(worktree)}


@router.post("/active-root")
async def shadow_active_root(request: Request) -> dict[str, Any]:
    body = await _body(request)
    root, project_id = _root(body.get("root")), _project(body.get("project_id"))
    active = await manager.active_root(
        root, project_id, workspace_mode=str(body.get("workspace_mode") or "none")
    )
    return {"root": active}


@router.post("/diff")
async def shadow_diff(request: Request) -> dict[str, Any]:
    body = await _body(request)
    root, project_id = _root(body.get("root")), _project(body.get("project_id"))
    rel = str(body.get("path") or "").strip()
    if not rel:
        raise HTTPException(status_code=400, detail="path is required")
    return await asyncio.to_thread(manager.diff_file, root, project_id, rel)


@router.post("/migrate")
async def shadow_migrate(request: Request) -> dict[str, Any]:
    """把影子里未迁移的提交搬到真实仓库当前分支（可选动作，用户可以不做）。"""
    body = await _body(request)
    root, project_id = _root(body.get("root")), _project(body.get("project_id"))
    return await manager.migrate_commits(root, project_id, force=bool(body.get("force")))


@router.post("/migrate/abort")
async def shadow_migrate_abort(request: Request) -> dict[str, Any]:
    """放弃失败的迁移：中止 cherry-pick 状态并删临时分支（不动真实历史）。"""
    body = await _body(request)
    root, project_id = _root(body.get("root")), _project(body.get("project_id"))
    return await manager.abort_migration(root, project_id)


@router.post("/sweep")
async def shadow_sweep(request: Request) -> dict[str, Any]:
    """手动触发 GC（设置页「清理影子」用它）：TTL 过期项会被删，有待应用改动的不删。"""
    await _body(request)
    return await asyncio.to_thread(manager.sweep_shadows)
