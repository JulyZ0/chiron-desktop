from __future__ import annotations

import logging
from typing import Any, cast

logger = logging.getLogger(__name__)

CALL_TIMEOUT_SECONDS = 60.0
DISCOVER_TIMEOUT_SECONDS = 30.0


def _endpoint() -> tuple[str, str]:
    from app.config import settings

    base = (getattr(settings, "mcp_broker_url", "") or "http://127.0.0.1:8001").rstrip("/")
    return base, settings.internal_token or ""


async def _post(path: str, payload: dict[str, Any], timeout: float) -> dict[str, Any]:
    import aiohttp

    base, token = _endpoint()
    if not token:
        raise RuntimeError("mcp broker not configured (INTERNAL_TOKEN missing)")
    async with aiohttp.ClientSession() as client:
        async with client.post(
            f"{base}{path}",
            json=payload,
            headers={"X-Internal-Token": token},
            timeout=aiohttp.ClientTimeout(total=timeout),
        ) as resp:
            data = await resp.json(content_type=None)
            if resp.status != 200:
                detail = data.get("detail") if isinstance(data, dict) else data
                raise RuntimeError(f"mcp broker HTTP {resp.status}: {detail}")
            return cast("dict[str, Any]", data)


async def list_tools(user_id: str, server_name: str = "") -> list[dict[str, Any]]:
    data = await _post(
        "/v1/mcp/tools",
        {"user_id": user_id, "server_name": server_name},
        DISCOVER_TIMEOUT_SECONDS,
    )
    return list(data.get("tools") or [])


async def call_tool(
    user_id: str,
    tool_name: str,
    args: dict[str, Any] | None,
    *,
    server_name: str = "",
    tenant_id: int = 0,
    session_id: str = "",
    tool_call_id: str = "",
    tools_mode: str = "auto",
) -> dict[str, Any]:
    return await _post(
        "/v1/mcp/call",
        {
            "user_id": user_id,
            "tool_name": tool_name,
            "arguments": args or {},
            "server_name": server_name,
            "tenant_id": tenant_id,
            "session_id": session_id,
            "tool_call_id": tool_call_id,
            "tools_mode": tools_mode,
        },
        CALL_TIMEOUT_SECONDS,
    )
