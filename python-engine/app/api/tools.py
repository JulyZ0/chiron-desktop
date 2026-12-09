from __future__ import annotations

from typing import Any

from fastapi import APIRouter

from app.tools.registry import registry

router = APIRouter(tags=["tools"])


@router.get("/v1/tools")
async def list_tools() -> dict[str, Any]:
    tools = registry.to_openai_tools()
    return {"tools": tools}
