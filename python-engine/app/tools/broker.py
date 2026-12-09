from __future__ import annotations

import logging
from typing import Any

logger = logging.getLogger(__name__)

AUTHORIZE_TIMEOUT_SECONDS = 5.0


async def authorize(
    tool_name: str,
    args: dict[str, Any] | None,
    *,
    tenant_id: int,
    user_id: str,
    session_id: str,
    tool_call_id: str,
    tools_mode: str,
    plan_phase: str = "",
    plan_epoch: int = 0,
) -> dict[str, Any]:
    from app.config import settings

    base = (settings.gateway_internal_url or "").rstrip("/")
    token = settings.internal_token or ""
    if not base or not token:
        raise RuntimeError("tool broker not configured (gateway_internal_url / internal_token)")

    import aiohttp

    payload = {
        "tenant_id": str(tenant_id),
        "user_id": user_id,
        "session_id": session_id,
        "tool_call_id": tool_call_id,
        "tool_name": tool_name,
        "arguments": args or {},
        "tools_mode": tools_mode,
        "plan_phase": plan_phase,
        "plan_epoch": plan_epoch,
    }
    async with aiohttp.ClientSession() as client:
        async with client.post(
            f"{base}/v1/internal/tool-authorize",
            json=payload,
            headers={"X-Internal-Token": token},
            timeout=aiohttp.ClientTimeout(total=AUTHORIZE_TIMEOUT_SECONDS),
        ) as resp:
            if resp.status != 200:
                detail = (await resp.text())[:500]
                raise RuntimeError(f"tool broker HTTP {resp.status}: {detail}".rstrip(": "))
            data = await resp.json()

    body = data.get("data") if isinstance(data, dict) and "data" in data else data
    if not isinstance(body, dict) or "allowed" not in body:
        raise RuntimeError("tool broker returned an unexpected payload")
    return body
