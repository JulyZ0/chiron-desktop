from __future__ import annotations

import asyncio
from pathlib import Path
from typing import Any

from fastapi import APIRouter, HTTPException, Request

from app.api.internal_auth import verify_gateway_key
from app.isolation_policy import CredentialPolicy
from app.shadow import manager
from app.shadow import paths as shadow_paths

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


def _scope(body: dict[str, Any]) -> str:
    return str(body.get("shadow_root") or "").strip()


@router.post("/status")
async def shadow_status(request: Request) -> dict[str, Any]:
    body = await _body(request)
    root, project_id = _root(body.get("root")), _project(body.get("project_id"))
    with shadow_paths.shadow_root_scope(_scope(body)):
        return await manager.status(root, project_id)


@router.post("/config")
async def shadow_config(request: Request) -> dict[str, Any]:
    body = await _body(request)
    raw = str(body.get("shadow_root") or "").strip()
    project = str(body.get("root") or "").strip() or None
    problem = shadow_paths.validate_shadow_root(raw, project_root=project) if raw else None
    from app.shadow import clone as clone_mod

    if problem:
        return {"ok": False, "error": problem}
    target = Path(raw).expanduser() if raw else shadow_paths.shadow_root()
    info = clone_mod.volume_info(target, Path(project) if project else None)
    return {"ok": True, "shadow_root": str(target), "volume": info.as_dict()}


@router.post("/apply")
async def shadow_apply(request: Request) -> dict[str, Any]:
    body = await _body(request)
    root, project_id = _root(body.get("root")), _project(body.get("project_id"))
    wanted = body.get("paths")
    only_paths = [str(item) for item in wanted] if isinstance(wanted, list) else None
    with shadow_paths.shadow_root_scope(_scope(body)):
        return await manager.apply_shadow(
            root,
            project_id,
            credential_policy=_credential(body.get("credential_policy")),
            allow_delete=bool(body.get("allow_delete")),
            only_paths=only_paths,
            force=bool(body.get("force")),
            skip_checkpoint=bool(body.get("skip_checkpoint")),
        )


@router.post("/sync")
async def shadow_sync(request: Request) -> dict[str, Any]:
    body = await _body(request)
    root, project_id = _root(body.get("root")), _project(body.get("project_id"))
    with shadow_paths.shadow_root_scope(_scope(body)):
        return await manager.sync_shadow(
            root,
            project_id,
            mode=str(body.get("mode") or "rebase"),
        )


@router.post("/discard")
async def shadow_discard(request: Request) -> dict[str, Any]:
    body = await _body(request)
    root, project_id = _root(body.get("root")), _project(body.get("project_id"))
    with shadow_paths.shadow_root_scope(_scope(body)):
        return await manager.discard_shadow(root, project_id)


@router.post("/rebuild")
async def shadow_rebuild(request: Request) -> dict[str, Any]:
    body = await _body(request)
    root, project_id = _root(body.get("root")), _project(body.get("project_id"))
    try:
        with shadow_paths.shadow_root_scope(_scope(body)):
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
    with shadow_paths.shadow_root_scope(_scope(body)):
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
    with shadow_paths.shadow_root_scope(_scope(body)):
        return await asyncio.to_thread(manager.diff_file, root, project_id, rel)


@router.post("/migrate")
async def shadow_migrate(request: Request) -> dict[str, Any]:
    body = await _body(request)
    root, project_id = _root(body.get("root")), _project(body.get("project_id"))
    with shadow_paths.shadow_root_scope(_scope(body)):
        return await manager.migrate_commits(root, project_id, force=bool(body.get("force")))


@router.post("/migrate/abort")
async def shadow_migrate_abort(request: Request) -> dict[str, Any]:
    body = await _body(request)
    root, project_id = _root(body.get("root")), _project(body.get("project_id"))
    with shadow_paths.shadow_root_scope(_scope(body)):
        return await manager.abort_migration(root, project_id)


@router.post("/sweep")
async def shadow_sweep(request: Request) -> dict[str, Any]:
    body = await _body(request)
    with shadow_paths.shadow_root_scope(_scope(body)):
        return await asyncio.to_thread(manager.sweep_shadows)


@router.post("/materialize")
async def shadow_materialize(request: Request) -> dict[str, Any]:
    body = await _body(request)
    root, project_id = _root(body.get("root")), _project(body.get("project_id"))
    with shadow_paths.shadow_root_scope(_scope(body)):
        return await asyncio.to_thread(manager.materialize_all, root, project_id)


@router.post("/list")
async def shadow_list(request: Request) -> dict[str, Any]:
    body = await _body(request)
    with shadow_paths.shadow_root_scope(_scope(body)):
        return await asyncio.to_thread(manager.list_shadows)
