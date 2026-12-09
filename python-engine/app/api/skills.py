from __future__ import annotations

import hashlib
import hmac
import json
from typing import Any

from fastapi import APIRouter, HTTPException, Request
from pydantic import BaseModel

from app.skill.store import ORIGIN_LOCAL, SkillDef, SkillStore, validate_skill_name

router = APIRouter(tags=["skills"])


def _valid_scope(scope: str = "") -> str:
    if scope in ("", "private"):
        return ""
    if scope == "tenant":
        return "tenant"
    raise HTTPException(
        status_code=400, detail="invalid scope: must be 'tenant' or 'private'"
    )


def _validate_skill_name(name: str) -> str:
    try:
        return validate_skill_name(name)
    except ValueError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc


def _save_skill(store: SkillStore, skill: SkillDef) -> None:
    try:
        store.save(skill)
    except ValueError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc


def _store_for(user_id: str = "", tenant_id: int = 0, scope: str = "") -> SkillStore:
    try:
        return SkillStore(tenant_id=tenant_id, user_id=user_id, scope=scope)
    except ValueError as e:
        raise HTTPException(status_code=400, detail=f"invalid identity: {e}") from e


def _skill_payload(s: SkillDef) -> dict[str, Any]:
    payload = s.to_dict()
    payload["source"] = s.scope
    return payload


@router.get("/v1/skills")
async def list_skills(user_id: str = "", tenant_id: int = 0) -> dict[str, Any]:
    store = _store_for(user_id, tenant_id)
    skills = store.list()
    return {
        "skills": [_skill_payload(s) for s in skills],
        "count": len(skills),
    }


class SkillInstallRequest(BaseModel):
    url: str = ""
    file: str = ""
    inline: str = ""
    origin: str = ""
    sha256: str = ""
    integrity_required: bool = False
    inert: bool = False
    source_url: str = ""


def _verify_inline_integrity(raw: bytes, req: SkillInstallRequest) -> None:
    declared = (req.sha256 or "").strip().lower()
    if not declared:
        if req.integrity_required:
            raise HTTPException(
                status_code=400,
                detail="skill install requires a sha256 integrity digest",
            )
        return
    if len(declared) != 64 or any(c not in "0123456789abcdef" for c in declared):
        raise HTTPException(
            status_code=400, detail="sha256 must be 64 hex characters"
        )
    actual = hashlib.sha256(raw).hexdigest()
    if not hmac.compare_digest(actual, declared):
        raise HTTPException(
            status_code=400,
            detail=(
                "skill install integrity check failed: sha256 mismatch "
                f"(declared {declared[:12]}…, got {actual[:12]}…)"
            ),
        )


@router.post("/v1/skills/{name}/register")
async def register_skill(
    name: str, user_id: str = "", tenant_id: int = 0, scope: str = ""
) -> dict[str, Any]:
    from app.core.capabilities import get_registry

    store = _store_for(user_id, tenant_id, _valid_scope(scope))
    name = _validate_skill_name(name)

    cap = await get_registry().get_by_id(name, tenant_id=tenant_id)
    if cap is None:
        raise HTTPException(status_code=404, detail=f"capability not found: {name}")

    existing = [s for s in store.list() if s.name == name]
    if existing:
        return {
            "success": True,
            "skill": name,
            "registered": True,
            "scope": store.write_scope,
        }

    skill = SkillDef(
        name=_validate_skill_name(cap.name or name),
        description=cap.description or f"Skill {name}",
        version="0.1.0",
        exec_type="prompt",
        source=f"Use the {name} capability. {cap.description or ''}".strip(),
    )
    _save_skill(store, skill)
    return {
        "success": True,
        "skill": skill.name,
        "registered": True,
        "description": skill.description,
        "scope": store.write_scope,
    }


@router.post("/v1/skills/install")
async def install_skill(
    body: SkillInstallRequest, user_id: str = "", tenant_id: int = 0, scope: str = ""
) -> dict[str, Any]:
    store = _store_for(user_id, tenant_id, _valid_scope(scope))

    if not body.url and not body.file and not body.inline:
        raise HTTPException(status_code=400, detail="provide url, file, or inline")

    try:
        if body.inline:
            raw_inline = body.inline.encode("utf-8")
            _verify_inline_integrity(raw_inline, body)
            data = json.loads(body.inline)
        elif body.file:
            from app.tools.core import _safe_path

            safe_file = _safe_path(body.file, str(store.root))
            data = json.loads(safe_file.read_text(encoding="utf-8"))
        else:
            from app.config import settings
            from app.http_client import shared_client

            async with shared_client(timeout=settings.http_timeout_default) as client:
                from app.tools.ssrf import fetch_url_safe

                resp = await fetch_url_safe(client, body.url)
                resp.raise_for_status()
                data = resp.json()
    except HTTPException:
        raise
    except Exception as e:
        raise HTTPException(
            status_code=500, detail=f"failed to load skill definition: {e}"
        ) from e

    exec_cfg = data.get("exec", {})
    skill_name = _validate_skill_name(data.get("name", ""))
    origin = (body.origin or str(data.get("origin") or "")).strip() or ORIGIN_LOCAL
    metadata = data.get("metadata") if isinstance(data.get("metadata"), dict) else {}
    recorded_source = (body.source_url or body.url or "").strip()
    if recorded_source:
        metadata = {**metadata, "source_url": recorded_source}
    skill = SkillDef(
        name=skill_name,
        description=data.get("description", ""),
        version=data.get("version", "0.1.0"),
        author=data.get("author", ""),
        tags=data.get("tags", []),
        exec_type=exec_cfg.get("type", "prompt"),
        source=exec_cfg.get("source", ""),
        parameters=data.get("parameters", []),
        metadata=metadata,
        origin=origin,
    )
    if isinstance(data.get("auto_inject"), bool):
        skill.auto_inject = bool(data["auto_inject"])
    if body.inert:
        skill.enabled = False
        skill.auto_inject = False
    _save_skill(store, skill)
    payload = skill.to_dict()
    payload["source"] = store.write_scope
    return {
        "skill": payload,
        "message": f"Skill '{skill.name}' installed",
        "scope": store.write_scope,
        "enabled": skill.enabled,
    }


class SkillGenerateRequest(BaseModel):
    description: str
    auto_install: bool = False


@router.post("/v1/skills/generate")
async def generate_skill(
    body: SkillGenerateRequest, user_id: str = "", tenant_id: int = 0, scope: str = ""
) -> dict[str, Any]:
    store = _store_for(user_id, tenant_id, _valid_scope(scope))

    from app.skill.generate import generate_skill_md

    outcome = await generate_skill_md(
        description=body.description,
        install=bool(body.auto_install),
        store=store if body.auto_install else None,
    )
    if not outcome.ok:
        raise HTTPException(status_code=400, detail=outcome.error)

    result: dict[str, Any] = {"skill": outcome.skill, "message": "Skill generated"}
    if body.auto_install:
        result["message"] = f"Skill '{outcome.name}' generated and installed"
        result["scope"] = store.write_scope
        result["path"] = outcome.path

    return result


@router.delete("/v1/skills/{name}")
async def delete_skill(
    name: str, user_id: str = "", tenant_id: int = 0, scope: str = ""
) -> dict[str, str]:
    if scope not in ("", "private", "tenant"):
        raise HTTPException(status_code=400, detail=f"invalid scope: {scope}")
    _validate_skill_name(name)
    store = _store_for(user_id, tenant_id, scope)

    found = store.get(name)
    if not found:
        raise HTTPException(status_code=404, detail=f"Skill '{name}' not found")
    if found.scope != store.write_scope:
        raise HTTPException(
            status_code=404,
            detail=(
                f"Skill '{name}' is not in scope '{store.write_scope}' "
                f"(it resolves from '{found.scope}')"
            ),
        )

    store.delete(name)
    return {"message": f"Skill '{name}' deleted", "scope": store.write_scope}


class SkillToggleRequest(BaseModel):
    enabled: bool = True
    auto_inject: bool | None = None


class SkillMetaRequest(BaseModel):

    auto_inject: bool | None = None


def _is_tenant_admin(request: Request) -> bool:
    role = request.headers.get("X-User-Role", "").strip().lower()
    return role in ("admin", "owner")


@router.patch("/v1/skills/{name}/meta")
async def patch_skill_meta(
    request: Request,
    name: str,
    body: SkillMetaRequest,
    user_id: str = "",
    tenant_id: int = 0,
) -> dict[str, Any]:
    store = _store_for(user_id, tenant_id)

    _validate_skill_name(name)
    if body.auto_inject is None:
        raise HTTPException(status_code=400, detail="nothing to update: provide auto_inject")

    current = store.get(name)
    if current is None:
        raise HTTPException(status_code=404, detail=f"Skill '{name}' not found")

    shared = store.is_shared_scope(current.scope)
    admin = _is_tenant_admin(request)
    if shared and not admin and current.scope == "shared":
        raise HTTPException(
            status_code=403,
            detail=(
                f"Skill '{name}' belongs to the global shared layer; "
                "only a platform admin can modify it"
            ),
        )

    if shared and not admin:
        updated = store.write_private_override(name, {"auto_inject": bool(body.auto_inject)})
        if updated is None:
            raise HTTPException(status_code=404, detail=f"Skill '{name}' not found")
        return {
            "skill": _skill_payload(updated),
            "override": True,
            "message": (
                f"Skill '{name}' was shared; saved a private override "
                + ("(auto-injected every turn)" if updated.auto_inject else "(not auto-injected)")
            ),
        }

    skill = store.update_meta(name, auto_inject=body.auto_inject)
    if skill is None:
        raise HTTPException(status_code=404, detail=f"Skill '{name}' not found")
    return {
        "skill": _skill_payload(skill),
        "override": False,
        "message": (
            f"Skill '{name}' will "
            + ("be injected into every turn" if skill.auto_inject else "not be auto-injected")
        ),
    }


class SkillUpgradeRequest(BaseModel):

    source_url: str = ""


@router.post("/v1/skills/{name}/upgrade")
async def upgrade_skill_endpoint(
    name: str, body: SkillUpgradeRequest | None = None, user_id: str = "", tenant_id: int = 0
) -> dict[str, Any]:
    store = _store_for(user_id, tenant_id)

    _validate_skill_name(name)
    if store.get(name) is None:
        raise HTTPException(status_code=404, detail=f"Skill '{name}' not found")

    from app.skill.upgrade import (
        REASON_ALREADY_LATEST,
        REASON_BUNDLED,
        REASON_FETCH_FAILED,
        REASON_NAME_MISMATCH,
        REASON_NO_SOURCE,
        REASON_NOT_MARKET,
        upgrade_skill,
    )

    outcome = await upgrade_skill(
        store, name, source_url=(body.source_url if body else "")
    )

    if not outcome.ok:
        status = 409 if outcome.reason in (REASON_NOT_MARKET, REASON_NO_SOURCE) else 400
        if outcome.reason == REASON_FETCH_FAILED:
            status = 502
        elif outcome.reason == REASON_NAME_MISMATCH:
            status = 400
        raise HTTPException(
            status_code=status,
            detail={"reason": outcome.reason, "error": outcome.error},
        )

    if outcome.reason == REASON_ALREADY_LATEST:
        return {
            "upgraded": False,
            "reason": REASON_ALREADY_LATEST,
            "current_version": outcome.current,
            "latest_version": outcome.latest,
            "message": f"Skill '{name}' is already at the latest version ({outcome.latest})",
        }

    if outcome.reason == REASON_BUNDLED:
        return {
            "upgraded": False,
            "reason": REASON_BUNDLED,
            "current_version": outcome.current,
            "latest_version": outcome.current,
            "message": (
                f"Skill '{name}' ships with the app; it updates with app upgrades"
            ),
        }

    return {
        "upgraded": True,
        "from_version": outcome.current,
        "to_version": outcome.latest,
        "skill": {**outcome.skill, "source": store.write_scope},
        "message": f"Skill '{name}' upgraded {outcome.current} → {outcome.latest}",
    }


@router.put("/v1/skills/{name}")
async def toggle_skill(
    name: str, body: SkillToggleRequest, user_id: str = "", tenant_id: int = 0
) -> dict[str, Any]:
    store = _store_for(user_id, tenant_id)

    _validate_skill_name(name)
    skill = store.get(name)
    if not skill:
        raise HTTPException(status_code=404, detail=f"Skill '{name}' not found")
    skill.enabled = body.enabled
    if body.auto_inject is not None:
        skill.auto_inject = bool(body.auto_inject)
    _save_skill(store, skill)
    return {
        "skill": _skill_payload(skill),
        "message": f"Skill '{name}' {'已启用' if body.enabled else '已停用'}",
    }


class SkillRunRequest(BaseModel):
    params: dict[str, Any] = {}


@router.post("/v1/skills/{name}/run")
async def run_skill(
    name: str, body: SkillRunRequest, user_id: str = "", tenant_id: int = 0
) -> dict[str, Any]:
    store = _store_for(user_id, tenant_id)

    _validate_skill_name(name)
    skill = store.get(name)
    if not skill:
        raise HTTPException(status_code=404, detail=f"Skill '{name}' not found")
    if not skill.enabled:
        raise HTTPException(status_code=400, detail=f"Skill '{name}' 已停用")

    import json as _json

    from app.tools.context import get_all, restore_context, set_tool_context
    from app.tools.skill import skill_run

    snapshot = get_all()
    set_tool_context(user_id=user_id, tenant_id=tenant_id)
    try:
        return await skill_run(name, _json.dumps(body.params))
    finally:
        restore_context(snapshot)


@router.get("/v1/skills/discover")
async def discover_skills(
    url: str = "", user_id: str = "", tenant_id: int = 0
) -> dict[str, Any]:
    store = _store_for(user_id, tenant_id)

    local: list[dict[str, Any]] = [
        {
            "name": s.name,
            "description": s.description,
            "version": s.version,
            "author": s.author,
            "source": s.source,
            "installed": True,
        }
        for s in store.list()
    ]

    if not url:
        return {"local": local, "remote": []}

    from app.tools.skill import _fetch_skill_json

    try:
        payload = await _fetch_skill_json(url)
    except ValueError as e:
        raise HTTPException(status_code=400, detail=f"discover remote rejected: {e}") from e
    except Exception as e:
        raise HTTPException(status_code=502, detail=f"discover remote failed: {e}") from e

    if not isinstance(payload, list):
        raise HTTPException(
            status_code=400, detail="remote skill catalog must be a JSON array"
        )

    installed_names = {s.name for s in store.list()}
    remote: list[dict[str, Any]] = []
    for item in payload:
        if not isinstance(item, dict):
            continue
        name = item.get("name", "")
        if not isinstance(name, str) or not name:
            continue
        skill_url = item.get("source", "")
        remote.append(
            {
                "name": name,
                "description": item.get("description", ""),
                "version": item.get("version", ""),
                "author": item.get("author", ""),
                "source": skill_url if isinstance(skill_url, str) else "",
                "catalog_url": url,
                "installed": name in installed_names,
            }
        )

    return {"local": local, "remote": remote}
