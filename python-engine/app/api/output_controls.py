from __future__ import annotations

import logging
from typing import Any

from fastapi import APIRouter
from pydantic import BaseModel

logger = logging.getLogger(__name__)

router = APIRouter(prefix="/v1/agent", tags=["agent-output"])


class RefineRequest(BaseModel):

    content: str
    model: str = ""


@router.get("/output-controls")
async def get_output_controls() -> dict[str, Any]:
    from app.agent.output_controls import describe_controls

    return describe_controls()


@router.post("/refine")
async def refine_prompt_endpoint(body: RefineRequest) -> dict[str, Any]:
    from app.agent.prompt_refine import refine_prompt
    from app.config import settings

    content = (body.content or "").strip()
    if not content:
        return {"ok": False, "error": "content is required"}

    try:
        from app.main import get_gateway

        gateway = await get_gateway()
    except Exception as exc:  # noqa: BLE001 — 拿不到 gateway 时如实回报，不抛
        logger.warning("refine: gateway unavailable: %s", str(exc)[:160])
        return {"ok": False, "error": "gateway unavailable"}

    model = (body.model or "").strip() or settings.default_model
    result = await refine_prompt(gateway, raw=content, model=model)
    if not result.ok:
        return {"ok": False, "error": result.error}
    return {"ok": True, "refined": result.refined}
