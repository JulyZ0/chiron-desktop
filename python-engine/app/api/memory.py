from __future__ import annotations

import logging
from datetime import UTC, datetime, timedelta
from typing import Any

from fastapi import APIRouter, Depends, Request
from fastapi.responses import JSONResponse

from app.api.deps import require_internal_token
from app.config import settings
from app.memory.layers import SLOT_LABELS, SLOTS
from app.memory.service import get_memory_init_error, get_service

logger = logging.getLogger(__name__)

router = APIRouter(tags=["memory"])


def _scope(request: Request) -> tuple[int, str]:
    raw_tenant = getattr(request.state, "tenant_id", None)
    if raw_tenant in (None, ""):
        raw_tenant = request.query_params.get("tenant_id")
    try:
        tenant_id = int(raw_tenant) if raw_tenant not in (None, "") else 0
    except (TypeError, ValueError):
        tenant_id = 0
    user_id = str(
        getattr(request.state, "user_id", None)
        or request.query_params.get("user_id")
        or ""
    ).strip()
    return tenant_id, user_id


def _conflict_scope(request: Request) -> tuple[int, str]:
    tenant_id, user_id = _scope(request)
    if not user_id:
        raise ValueError("user_id is required")
    if tenant_id <= 0:
        raise ValueError("tenant_id is required")
    return tenant_id, user_id


def _project(request: Request) -> str:
    return (request.query_params.get("project") or "").strip()


def _unavailable() -> JSONResponse:
    return JSONResponse(
        {"success": False, "error": "memory service unavailable (PostgreSQL required)"},
        status_code=503,
    )


def _bad_request(msg: str) -> JSONResponse:
    return JSONResponse({"success": False, "error": msg}, status_code=400)


@router.get("/v1/memory/status")
async def memory_status() -> Any:
    svc = get_service()
    return {
        "success": True,
        "available": svc is not None,
        "init_error": get_memory_init_error(),
    }


@router.get("/v1/memory/profile")
async def list_profile(request: Request) -> Any:
    svc = get_service()
    if svc is None:
        return _unavailable()
    tenant_id, user_id = _scope(request)
    if not user_id:
        return _bad_request("user_id is required")
    include_archived = request.query_params.get("archived") == "true"
    project = _project(request)
    data = await svc.list_entries(
        tenant_id, user_id, include_archived=include_archived, project=project
    )
    return {
        "success": True,
        **data,
        "slots": [{"slot": s, "label": SLOT_LABELS[s]} for s in SLOTS],
        "organize": svc.organize_status(tenant_id, user_id, project),
    }


@router.post("/v1/memory/profile")
async def upsert_profile(request: Request) -> Any:
    svc = get_service()
    if svc is None:
        return _unavailable()
    tenant_id, user_id = _scope(request)
    if not user_id:
        return _bad_request("user_id is required")
    body = await request.json()
    try:
        confidence = int(body.get("confidence", 50))
        confidence = max(0, min(100, confidence))
        result = await svc.upsert(
            tenant_id=tenant_id,
            user_id=user_id,
            slot=str(body.get("slot") or "fact"),
            key=str(body.get("key") or ""),
            value=str(body.get("value") or ""),
            confidence=confidence,
            source=str(body.get("source") or "user_confirmed"),
            project=_project(request),
        )
    except ValueError as e:
        return _bad_request(str(e))
    return {"success": True, **result}


@router.put("/v1/memory/profile")
async def update_profile(request: Request) -> Any:
    svc = get_service()
    if svc is None:
        return _unavailable()
    tenant_id, user_id = _scope(request)
    if not user_id:
        return _bad_request("user_id is required")
    body = await request.json()
    entry_id = str(body.get("id") or "")
    if not entry_id:
        return _bad_request("id is required")
    try:
        confidence = body.get("confidence")
        if confidence is not None:
            confidence = max(0, min(100, int(confidence)))
        entry = await svc.update_entry(
            tenant_id,
            user_id,
            entry_id,
            key=str(body["key"]) if body.get("key") is not None else None,
            value=str(body["value"]) if body.get("value") is not None else None,
            confidence=int(confidence) if confidence is not None else None,
            source=str(body["source"]) if body.get("source") else None,
            project=_project(request),
        )
    except ValueError as e:
        return _bad_request(str(e))
    if entry is None:
        return JSONResponse(
            {"success": False, "error": "entry not found"}, status_code=404
        )
    return {"success": True, "entry": entry.to_dict()}


@router.delete("/v1/memory/profile/{entry_id}")
async def delete_profile(entry_id: str, request: Request) -> Any:
    svc = get_service()
    if svc is None:
        return _unavailable()
    tenant_id, user_id = _scope(request)
    if not user_id:
        return _bad_request("user_id is required")
    result = await svc.soft_delete_entry(
        tenant_id, user_id, entry_id, project=_project(request)
    )
    if result is None:
        return JSONResponse(
            {"success": False, "error": "entry not found"}, status_code=404
        )
    return {"success": True, "deleted": 1, "soft_deleted": True, **result}


@router.post("/v1/memory/profile/{entry_id}/purge")
async def purge_profile(entry_id: str, request: Request) -> Any:
    svc = get_service()
    if svc is None:
        return _unavailable()
    tenant_id, user_id = _scope(request)
    if not user_id:
        return _bad_request("user_id is required")
    body = await request.json()
    if not body.get("confirm"):
        return _bad_request("confirm=true is required to purge a memory")
    result = await svc.purge_entry(
        tenant_id, user_id, entry_id, project=_project(request)
    )
    return {"success": True, **result}


@router.post("/v1/memory/purge")
async def purge_expired_memories(request: Request) -> Any:
    svc = get_service()
    if svc is None:
        return _unavailable()
    tenant_id, user_id = _scope(request)
    if not user_id:
        return _bad_request("user_id is required")
    body = await request.json()
    if not body.get("confirm"):
        return _bad_request("confirm=true is required to purge memories")
    result = await svc.purge_expired(
        tenant_id, user_id, project=_project(request)
    )
    return {"success": True, **result}


@router.post("/v1/memory/profile/{entry_id}/scope")
async def move_profile_scope(entry_id: str, request: Request) -> Any:
    svc = get_service()
    if svc is None:
        return _unavailable()
    tenant_id, user_id = _scope(request)
    if not user_id:
        return _bad_request("user_id is required")
    body = await request.json()
    try:
        entry = await svc.move_entry_scope(
            tenant_id,
            user_id,
            entry_id,
            from_project=_project(request),
            to_project=str(body.get("to_project") or ""),
        )
    except ValueError as e:
        return JSONResponse(
            {"success": False, "error": str(e)}, status_code=409
        )
    if entry is None:
        return JSONResponse(
            {"success": False, "error": "entry not found in this scope"},
            status_code=404,
        )
    return {"success": True, "entry": svc._entry_dict(entry)}


@router.post("/v1/memory/profile/clear")
async def clear_profile(request: Request) -> Any:
    svc = get_service()
    if svc is None:
        return _unavailable()
    tenant_id, user_id = _scope(request)
    if not user_id:
        return _bad_request("user_id is required")
    body = await request.json()
    if not body.get("confirm"):
        return _bad_request("confirm=true is required to clear all memories")
    count = await svc.clear_all(tenant_id, user_id, project=_project(request))
    purge_after = datetime.now(UTC) + timedelta(days=settings.memory_tombstone_days)
    return {
        "success": True,
        "deleted": count,
        "soft_deleted": True,
        "purge_after": purge_after.isoformat(),
    }


@router.post("/v1/memory/search")
async def search_memory(request: Request) -> Any:
    svc = get_service()
    if svc is None:
        return _unavailable()
    tenant_id, user_id = _scope(request)
    if not user_id:
        return _bad_request("user_id is required")
    body = await request.json()
    try:
        data = await svc.search(
            tenant_id,
            user_id,
            query=str(body.get("query") or ""),
            top_k=int(body.get("top_k", 10)),
            slot=str(body["slot"]) if body.get("slot") else None,
            project=_project(request),
        )
    except ValueError as e:
        return _bad_request(str(e))
    return {"success": True, **data}


@router.post("/v1/memory/organize")
async def organize_memory(request: Request) -> Any:
    svc = get_service()
    if svc is None:
        return _unavailable()
    tenant_id, user_id = _scope(request)
    if not user_id:
        return _bad_request("user_id is required")
    project = _project(request)
    result = await svc.start_organize(tenant_id, user_id, project)
    return {
        "success": True,
        **result,
        "status": svc.organize_status(tenant_id, user_id, project),
    }


@router.get("/v1/memory/organize/status")
async def organize_status(request: Request) -> Any:
    svc = get_service()
    if svc is None:
        return _unavailable()
    tenant_id, user_id = _scope(request)
    if not user_id:
        return _bad_request("user_id is required")
    return {
        "success": True,
        "status": svc.organize_status(tenant_id, user_id, _project(request)),
    }




@router.get("/v1/memory/summaries")
async def list_summaries(request: Request) -> Any:
    svc = get_service()
    if svc is None:
        return _unavailable()
    tenant_id, user_id = _scope(request)
    if not user_id:
        return _bad_request("user_id is required")
    limit = int(request.query_params.get("limit", "50") or 50)
    limit = min(max(limit, 1), 200)
    data = await svc.list_summaries(tenant_id, user_id, limit)
    return {"success": True, **data}




@router.get("/v1/memory/conflicts", dependencies=[Depends(require_internal_token)])
async def list_conflicts(request: Request) -> Any:
    svc = get_service()
    if svc is None:
        return _unavailable()
    try:
        tenant_id, user_id = _conflict_scope(request)
    except ValueError as e:
        return _bad_request(str(e))
    conflicts = await svc.list_conflicts_shared(tenant_id, user_id)
    return {"success": True, "conflicts": conflicts, "count": len(conflicts)}


@router.post(
    "/v1/memory/conflicts/{conflict_id}/resolve",
    dependencies=[Depends(require_internal_token)],
)
async def resolve_conflict(conflict_id: str, request: Request) -> Any:
    svc = get_service()
    if svc is None:
        return _unavailable()
    try:
        tenant_id, user_id = _conflict_scope(request)
    except ValueError as e:
        return _bad_request(str(e))
    body = await request.json()
    resolution = str(body.get("resolution") or "")
    manual_value = body.get("manual_value")
    try:
        result = await svc.resolve_conflict(
            conflict_id, tenant_id, user_id, resolution, manual_value
        )
    except ValueError as e:
        msg = str(e)
        status = 404 if "not found" in msg else 400
        error = "conflict not found" if status == 404 else msg
        return JSONResponse(
            status_code=status, content={"success": False, "error": error}
        )
    return {"success": True, "conflict": result}


@router.delete(
    "/v1/memory/conflicts/{conflict_id}",
    dependencies=[Depends(require_internal_token)],
)
async def delete_conflict(conflict_id: str, request: Request) -> Any:
    svc = get_service()
    if svc is None:
        return _unavailable()
    try:
        tenant_id, user_id = _conflict_scope(request)
    except ValueError as e:
        return _bad_request(str(e))
    deleted = await svc.delete_conflict(conflict_id, tenant_id, user_id)
    if not deleted:
        return JSONResponse(
            {"success": False, "error": "conflict not found"}, status_code=404
        )
    return {"success": True, "deleted": conflict_id}
