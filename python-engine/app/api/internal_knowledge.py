from __future__ import annotations

import logging
from typing import Any

from fastapi import APIRouter, Query

logger = logging.getLogger(__name__)

router = APIRouter(tags=["internal"])


async def _probe(url: str) -> dict[str, Any]:
    import httpx

    try:
        async with httpx.AsyncClient(base_url=url, timeout=10.0) as client:
            resp = await client.get("/healthz")
        try:
            body = dict(resp.json() or {})
        except Exception:  # noqa: BLE001 - 非 JSON 也照样报状态码
            body = {}
        ok = resp.status_code < 400 and bool(body.get("ok", True))
        detail = str(body.get("detail") or "") if not ok else ""
        return {"ok": ok, "status_code": resp.status_code, "detail": detail}
    except Exception as exc:  # noqa: BLE001 - 不可达属于业务结果，不是 500
        return {"ok": False, "status_code": 0, "detail": f"服务不可达: {exc}"}


def _builtin_facts() -> dict[str, Any]:
    from app.knowledge import settings_store
    from app.knowledge.providers import registry

    try:
        health = registry.selfhosted_health()
        ready, status, detail = bool(health.ok), str(health.status), str(health.detail or "")
    except Exception as exc:  # noqa: BLE001
        ready, status, detail = False, "error", str(exc)
    try:
        builtin_url = settings_store.builtin_service_url()
        default_provider = settings_store.default_provider()
    except Exception as exc:  # noqa: BLE001
        builtin_url, default_provider = "", ""
        detail = detail or str(exc)
    return {
        "builtin_service_url": builtin_url,
        "default_provider": default_provider,
        "service_ready": ready,
        "service_status": status,
        "service_detail": detail,
    }


@router.get("/v1/internal/knowledge-runtime")
async def internal_knowledge_runtime(
    url: str = Query("", description="可选：只测这个地址（不改变生效状态）"),
    probe: bool = Query(True, description="是否联网探测；页面刷新这类高频读取传 false"),
) -> dict[str, Any]:
    from app.knowledge import runtime

    state = runtime.state()
    state.update(_builtin_facts())
    if not probe:
        return state

    target = (url or "").strip().rstrip("/") or state["service_url"]
    if target:
        state["probe"] = await _probe(target)
    else:
        state["probe"] = {
            "ok": False,
            "status_code": 0,
            "detail": "未配置索引服务地址",
        }
    return state
