from __future__ import annotations

import asyncio
import logging
import os
from collections import OrderedDict
from typing import Any

from fastapi import FastAPI, Header, HTTPException
from pydantic import BaseModel

logging.basicConfig(level=os.getenv("LOG_LEVEL", "INFO"))
logger = logging.getLogger("mcp-broker")

app = FastAPI(title="chiron-mcp-broker")

_clients: OrderedDict[str, Any] = OrderedDict()
_clients_lock = asyncio.Lock()
_connect_locks: dict[str, asyncio.Lock] = {}

_MAX_CLIENTS = max(int(os.getenv("MCP_BROKER_MAX_CLIENTS", "128")), 1)


class ToolListRequest(BaseModel):
    user_id: str
    server_name: str = ""


class ToolCallRequest(BaseModel):
    user_id: str
    tool_name: str
    arguments: dict[str, Any] = {}
    server_name: str = ""
    tenant_id: int = ""
    session_id: str = ""
    tool_call_id: str = ""
    tools_mode: str = "auto"


def _internal_token() -> str:
    from app.config import settings

    return settings.internal_token or ""


def _check_token(token: str | None) -> None:
    expected = _internal_token()
    if not expected:
        raise HTTPException(status_code=503, detail="broker misconfigured: INTERNAL_TOKEN not set")
    if token != expected:
        raise HTTPException(status_code=401, detail="invalid internal token")


def _broker_servers(user_id: str, store: Any = None) -> list[Any]:
    from app.plugins.pool import _server_to_def
    from app.plugins.store import PluginStore

    store = store if store is not None else PluginStore()
    return [
        _server_to_def(server)
        for server in store.active_servers(user_id)
        if not getattr(server, "read_only", False)
    ]


async def _client_for(user_id: str):
    async with _clients_lock:
        client = _clients.get(user_id)
        if client is not None:
            _clients.move_to_end(user_id)
            return client
        connect_lock = _connect_locks.setdefault(user_id, asyncio.Lock())

    async with connect_lock:
        async with _clients_lock:
            client = _clients.get(user_id)
            if client is not None:
                _clients.move_to_end(user_id)
                return client

        from app.mcp.client import MCPClient

        servers = _broker_servers(user_id)
        client = MCPClient(servers, role="broker", oauth_user_id=user_id)
        await client.start()

        evicted: list[Any] = []
        async with _clients_lock:
            _clients[user_id] = client
            _clients.move_to_end(user_id)
            while len(_clients) > _MAX_CLIENTS:
                evicted_uid, old = _clients.popitem(last=False)
                _connect_locks.pop(evicted_uid, None)
                evicted.append(old)
        logger.info("mcp broker connected %d server(s) for user %s", len(servers), user_id)
        for old in evicted:
            _schedule_close(old)
        return client


def _schedule_close(client: Any) -> None:

    async def _close() -> None:
        try:
            await client.close()
        except Exception as exc:  # noqa: BLE001 — 淘汰路径的错误不影响主流程
            logger.warning("close evicted mcp client failed: %s", exc)

    asyncio.get_running_loop().create_task(_close())


def _pick(client, server_name: str):
    tools = list(getattr(client, "tools", []) or [])
    if server_name:
        tools = [tool for tool in tools if getattr(tool, "server_name", "") == server_name]
    return tools


@app.get("/health")
async def health() -> dict[str, Any]:
    return {"status": "ok", "service": "mcp-broker", "users": len(_clients)}


@app.post("/v1/mcp/tools")
async def list_tools(
    body: ToolListRequest, x_internal_token: str | None = Header(default=None)
) -> dict[str, Any]:
    _check_token(x_internal_token)
    try:
        client = await _client_for(body.user_id)
    except Exception as exc:  # noqa: BLE001 - 连接失败要让引擎看得见原因
        logger.warning("mcp broker connect failed for %s: %s", body.user_id, exc)
        raise HTTPException(status_code=502, detail=f"mcp connect failed: {exc}") from exc

    return {
        "tools": [
            {
                "name": tool.name,
                "description": getattr(tool, "description", "") or "",
                "input_schema": getattr(tool, "input_schema", {}) or {},
                "server_name": getattr(tool, "server_name", "") or "",
                "local_name": getattr(tool, "local_name", "") or "",
            }
            for tool in _pick(client, body.server_name)
        ]
    }


@app.post("/v1/mcp/call")
async def call_tool(
    body: ToolCallRequest, x_internal_token: str | None = Header(default=None)
) -> dict[str, Any]:
    _check_token(x_internal_token)

    try:
        from app.tools.broker import authorize

        decision = await authorize(
            body.tool_name,
            body.arguments,
            tenant_id=body.tenant_id,
            user_id=body.user_id,
            session_id=body.session_id,
            tool_call_id=body.tool_call_id,
            tools_mode=body.tools_mode,
        )
    except Exception as exc:  # noqa: BLE001 - 拿不到授权就不执行（fail-closed）
        logger.error("tool broker unavailable, refusing %s: %s", body.tool_name, exc)
        raise HTTPException(
            status_code=503, detail=f"authorization service unavailable: {exc}"
        ) from exc

    if not decision.get("allowed", False):
        reason = decision.get("reason") or "not allowed by server policy"
        logger.warning("tool broker denied mcp call %s: %s", body.tool_name, reason)
        return {"success": False, "error": f"denied by server policy: {reason}"}

    try:
        client = await _client_for(body.user_id)
    except Exception as exc:  # noqa: BLE001
        raise HTTPException(status_code=502, detail=f"mcp connect failed: {exc}") from exc

    try:
        result = await client.call_tool(body.tool_name, body.arguments or {})
    except Exception as exc:  # noqa: BLE001 - 工具自身失败要如实回传，不是 broker 故障
        logger.warning("mcp tool %s failed: %s", body.tool_name, exc)
        return {"success": False, "error": str(exc)}

    return {
        "success": True,
        "result": result,
        "level": decision.get("level"),
        "rollback": decision.get("rollback"),
    }


def main() -> None:
    import uvicorn

    port = int(os.getenv("MCP_BROKER_PORT", "8001"))
    host = os.getenv("MCP_BROKER_HOST", "127.0.0.1")
    uvicorn.run(app, host=host, port=port, log_level=os.getenv("LOG_LEVEL", "info").lower())


if __name__ == "__main__":
    main()
