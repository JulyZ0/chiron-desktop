from __future__ import annotations

import asyncio
import hashlib
import json
import logging
from dataclasses import dataclass, field
from typing import Any

from app.mcp.client import MCPClient
from app.observability.metrics import (
    MCP_POOL_CONNECTIONS,
    MCP_POOL_REJECTED,
    MCP_POOL_USERS,
)
from app.plugins.owner_lease import MCPBridge, MCPOwnerLease
from app.plugins.store import ActiveTracker, PluginStore, RedisActiveTracker, ServerConfig
from app.tools.context import to_tenant_int
from app.tools.registry import SOURCE_MCP, registry

logger = logging.getLogger(__name__)

POLL_INTERVAL = 25


def _fingerprint(server: ServerConfig) -> str:
    payload = {
        "transport": getattr(server, "transport", "stdio") or "stdio",
        "command": server.command,
        "args": server.args,
        "env": server.env,
        "url": getattr(server, "url", "") or "",
    }
    return json.dumps(payload, ensure_ascii=False, sort_keys=True)


@dataclass
class _SharedConnection:

    key: str
    client: MCPClient
    users: set[str] = field(default_factory=set)
    label: str = ""


def _log_label(server: ServerConfig) -> str:
    from app.mcp.credential_projection import safe_label

    digest = hashlib.sha256(_fingerprint(server).encode("utf-8")).hexdigest()[:8]
    return f"{safe_label(server)}#{digest}"


_SELF_INSTANCE_ID: str | None = None


def _self_instance_id() -> str:
    global _SELF_INSTANCE_ID
    if _SELF_INSTANCE_ID:
        return _SELF_INSTANCE_ID
    import uuid as _uuid

    from app.config import settings as _settings

    _SELF_INSTANCE_ID = _settings.instance_id or _settings.pod_name or f"mcp-{_uuid.uuid4().hex[:8]}"
    return _SELF_INSTANCE_ID


class MCPClientPool:
    def __init__(
        self,
        store: PluginStore | None = None,
        tracker: ActiveTracker | None = None,
        redis: Any = None,
    ) -> None:
        from app.config import settings as _settings

        self._store = store or PluginStore()
        self._redis = redis
        if tracker is not None:
            self._tracker = tracker
        elif redis is not None and _settings.mcp_owner_lease_enabled:
            self._tracker = RedisActiveTracker(redis)
        else:
            self._tracker = ActiveTracker()
        self._lease: MCPOwnerLease | None = None
        self._bridge: MCPBridge | None = None
        self._owned_users: set[str] = set()
        self._conns: dict[str, _SharedConnection] = {}
        self._user_sigs: dict[str, str] = {}
        self._user_conns: dict[str, set[str]] = {}
        self._user_tools: dict[str, set[str]] = {}
        self._lock = asyncio.Lock()
        self._poll_task: asyncio.Task[Any] | None = None
        self._builtin_clients: list[MCPClient] = []

    async def start(self) -> None:
        from app.config import settings as _settings

        if _settings.mcp_owner_lease_enabled and self._redis is not None:
            self._lease = MCPOwnerLease(
                self._redis, _self_instance_id(), _settings.mcp_owner_lease_ttl
            )
            self._bridge = MCPBridge(
                self._redis,
                _self_instance_id(),
                self._handle_remote_invocation,
                timeout=_settings.mcp_bridge_timeout,
            )
            await self._bridge.start()
            logger.info(
                "mcp owner lease enabled (instance=%s, ttl=%ds)",
                _self_instance_id(),
                _settings.mcp_owner_lease_ttl,
            )
        if self._poll_task is None:
            self._poll_task = asyncio.create_task(self._poll_loop())
        await self._start_builtin_plugins()

    async def _start_builtin_plugins(self) -> None:
        from app.plugins.builtin import available_builtin_plugins

        for plugin in available_builtin_plugins():
            command = plugin.resolve_command()
            if not command:
                continue
            server_def = _builtin_to_def(plugin, command)
            client = MCPClient([server_def])
            try:
                await client.start()
            except Exception as e:
                logger.warning("内置插件 %s 连接失败，已跳过：%s", plugin.name, e)
                try:
                    await client.close()
                except Exception:  # noqa: BLE001 — 关闭失败无补救手段
                    pass
                continue
            self._builtin_clients.append(client)
            for tool in client.tools:
                registry.register(
                    name=tool.name,
                    description=tool.description,
                    parameters=tool.input_schema,
                    handler=_make_tool_handler(client, tool.name),
                    source=SOURCE_MCP,
                    read_only=bool(plugin.read_only),
                )
            logger.info(
                "内置插件 %s 已装载：%d 个工具（只读检索）", plugin.name, len(client.tools)
            )

    async def _handle_remote_invocation(self, tool_name: str, args: dict[str, Any]) -> Any:
        tool = registry.get(tool_name)
        if tool is None:
            raise RuntimeError(f"MCP tool not available on this owner instance: {tool_name}")
        return await tool.handler(**(args or {}))

    def _require_lease(self) -> MCPOwnerLease:
        if self._lease is None:
            raise RuntimeError("MCP owner lease is not enabled")
        return self._lease

    def _require_bridge(self) -> MCPBridge:
        if self._bridge is None:
            raise RuntimeError("MCP bridge is not enabled")
        return self._bridge

    def _make_proxy_handler(self, uid: str, tool_name: str) -> Any:

        async def handler(**kwargs: Any) -> Any:
            owner = await self._require_lease().owner_of(uid)
            if not owner:
                raise RuntimeError(
                    f"MCP owner unavailable for user {uid} (lease expired); retry shortly"
                )
            return await self._require_bridge().invoke(owner, tool_name, kwargs)

        return handler

    async def _sync_proxy_tools_locked(self, uid: str) -> None:
        owner = await self._require_lease().owner_of(uid) or ""
        sig = f"proxy:{owner}"
        if sig == self._user_sigs.get(uid):
            return
        await self._release_user_locked(uid)
        self._user_tools[uid] = set()
        tools = await self._require_lease().read_tools(uid)
        for t in tools:
            name = t.get("name") or ""
            if not name:
                continue
            registry.register(
                name=name,
                description=t.get("description") or "",
                parameters=t.get("schema") or {},
                handler=self._make_proxy_handler(uid, name),
                owner=uid,
                source=SOURCE_MCP,
            )
            self._user_tools[uid].add(name)
        self._user_sigs[uid] = sig
        if self._user_tools[uid]:
            logger.info(
                "user %s mcp proxy tools: %d (owner=%s)",
                uid,
                len(self._user_tools[uid]),
                owner or "unknown",
            )

    async def stop(self) -> None:
        for client in self._builtin_clients:
            try:
                await client.close()
            except Exception as e:  # noqa: BLE001 — 关闭失败无补救手段，只能留痕
                logger.warning("内置插件关闭失败: %s", e)
        self._builtin_clients.clear()
        if self._bridge is not None:
            await self._bridge.stop()
            self._bridge = None
        if self._lease is not None:
            for uid in list(self._owned_users):
                await self._lease.release(uid)
            self._owned_users.clear()
        if self._poll_task:
            self._poll_task.cancel()
            try:
                await self._poll_task
            except asyncio.CancelledError:
                pass
            self._poll_task = None
        async with self._lock:
            for key in list(self._conns):
                await self._close_conn(key)
            self._conns.clear()

    async def _poll_loop(self) -> None:
        while True:
            await asyncio.sleep(POLL_INTERVAL)
            try:
                await self.reconcile()
            except Exception as e:
                logger.warning("mcp reconcile failed: %s", e, exc_info=True)

    async def reconcile(self) -> None:
        from app.config import settings as _settings

        max_users = _settings.mcp_max_users_per_instance
        await self._tracker.pull()
        active_list = self._tracker.active_users_sorted(limit=max_users)
        skipped = len(self._tracker.active_users()) - len(active_list)
        if skipped > 0:
            MCP_POOL_REJECTED.inc(skipped)
            logger.warning(
                "mcp pool user budget reached (%d): serving %d most-recent users, skipped %d",
                max_users,
                len(active_list),
                skipped,
            )
        if self._lease is not None:
            owned: set[str] = set()
            for uid in active_list:
                if await self._lease.acquire(uid):
                    owned.add(uid)
            for uid in list(self._owned_users):
                if uid in owned:
                    continue
                state = await self._lease.renew(uid)
                if state is False:
                    await self._lease.release(uid)
                else:
                    owned.add(uid)
            dropped = self._owned_users - owned
            if dropped:
                logger.info("mcp owner lease lost for %d user(s)", len(dropped))
            self._owned_users = owned
            if len(owned) < len(active_list):
                logger.debug(
                    "mcp owner: %d/%d active users owned by this instance",
                    len(owned),
                    len(active_list),
                )

        active = set(active_list)
        async with self._lock:
            for uid in active:
                await self._sync_user_locked(uid)
            for uid in list(self._user_sigs):
                if uid not in active:
                    await self._release_user_locked(uid)
            for key in [k for k, c in self._conns.items() if not c.users]:
                await self._close_conn(key)
            self._tracker.prune()
        MCP_POOL_CONNECTIONS.set(len(self._conns))
        MCP_POOL_USERS.set(len(self._user_sigs))

    async def _sync_user_locked(self, uid: str) -> None:
        if self._lease is not None and uid not in self._owned_users:
            await self._sync_proxy_tools_locked(uid)
            return
        sig = self._store.signature(uid)
        if sig == self._user_sigs.get(uid):
            if self._lease is not None and self._user_tools.get(uid):
                await self._publish_manifest_locked(uid)
            return
        await self._release_user_locked(uid)

        servers = self._store.active_servers(uid)
        from app.plugins.builtin import builtin_names

        _shadowed = builtin_names()
        if _shadowed:
            _kept = [s for s in servers if s.name not in _shadowed]
            if len(_kept) != len(servers):
                logger.info(
                    "用户 %s 的插件配置中有 %d 个与内置插件同名，已以内置为准",
                    uid,
                    len(servers) - len(_kept),
                )
            servers = _kept
        self._user_conns[uid] = set()
        self._user_tools[uid] = set()
        from app.config import settings as _settings

        max_conns = _settings.mcp_max_connections_per_instance
        for server in servers:
            key = _fingerprint(server)
            shared = self._conns.get(key)
            if shared is None:
                if max_conns > 0 and len(self._conns) >= max_conns:
                    MCP_POOL_REJECTED.inc()
                    logger.warning(
                        "mcp connection budget reached (%d), skip server %s for user %s",
                        max_conns,
                        server.name,
                        uid,
                    )
                    continue
                server_def = _server_to_def(server)
                if not server_def.read_only:
                    await _register_broker_tools(uid, server_def.name, self._user_tools[uid])
                    continue
                client = MCPClient([server_def], oauth_user_id=uid)
                try:
                    await client.start()
                except Exception as e:
                    logger.warning(
                        "mcp connect %s failed for user %s: %s", server.name, uid, e
                    )
                    continue
                shared = _SharedConnection(key=key, client=client, label=_log_label(server))
                self._conns[key] = shared
                logger.info("mcp shared connection created: %s", shared.label)
            shared.users.add(uid)
            self._user_conns[uid].add(key)
            for tool in shared.client.tools:
                registry.register(
                    name=tool.name,
                    description=tool.description,
                    parameters=tool.input_schema,
                    handler=_make_tool_handler(shared.client, tool.name),
                    owner=uid,
                    source=SOURCE_MCP,
                    read_only=bool(getattr(server, "read_only", False)),
                )
                self._user_tools[uid].add(tool.name)
        self._user_sigs[uid] = sig
        if self._user_tools[uid]:
            logger.info("user %s mcp tools: %d", uid, len(self._user_tools[uid]))
        await self._publish_manifest_locked(uid)

    async def _publish_manifest_locked(self, uid: str) -> None:
        if self._lease is None or not self._user_tools.get(uid):
            return
        manifest = []
        for name in self._user_tools[uid]:
            t = registry.get(name)
            if t is None:
                continue
            manifest.append(
                {
                    "name": name,
                    "description": getattr(t, "description", "") or "",
                    "schema": getattr(t, "parameters", None) or {},
                }
            )
        await self._lease.publish_tools(uid, manifest)

    async def _release_user_locked(self, uid: str) -> None:
        for tool_name in self._user_tools.pop(uid, set()):
            tool = registry.get(tool_name)
            if tool is None:
                continue
            tool.owners.discard(uid)
            if not tool.owners:
                registry.unregister(tool_name)
        for key in self._user_conns.pop(uid, set()):
            if shared := self._conns.get(key):
                shared.users.discard(uid)
        self._user_sigs.pop(uid, None)

    async def _close_conn(self, key: str) -> None:
        shared = self._conns.pop(key, None)
        if shared is not None:
            try:
                await shared.client.close()
            except Exception as e:  # noqa: BLE001
                logger.warning("mcp close %s failed: %s", key, e)

    def status(self) -> dict[str, Any]:
        from app.config import settings as _settings

        return {
            "active_users": len(self._tracker.active_users()),
            "active_marks_shared": bool(getattr(self._tracker, "shared", False)),
            "shared_connections": len(self._conns),
            "user_loaded": len(self._user_sigs),
            "max_users_per_instance": _settings.mcp_max_users_per_instance,
            "max_connections_per_instance": _settings.mcp_max_connections_per_instance,
            "owner_lease_enabled": self._lease is not None,
            "owned_users": len(self._owned_users),
        }


def _make_broker_handler(uid: str, tool_name: str) -> Any:

    async def handler(**kwargs: Any) -> dict[str, Any]:
        from app.plugins import broker_proxy
        from app.tools.context import get_session_id, get_tool_context

        try:
            return await broker_proxy.call_tool(
                uid,
                tool_name,
                kwargs,
                tenant_id=to_tenant_int(get_tool_context("tenant_id", 0)),
                session_id=get_session_id() or "",
                tool_call_id=str(get_tool_context("tool_call_id", "") or ""),
                tools_mode=str(get_tool_context("tools_mode", "auto") or "auto"),
            )
        except Exception as e:  # noqa: BLE001 - broker 不可用要如实回传给模型
            logger.warning("mcp broker call %s failed: %s", tool_name, e)
            return {"error": f"mcp broker call failed: {e}"}

    return handler


async def _register_broker_tools(uid: str, server_name: str, user_tools: set[str]) -> None:
    from app.plugins import broker_proxy

    try:
        tools = await broker_proxy.list_tools(uid, server_name)
    except Exception as e:  # noqa: BLE001
        logger.warning("mcp broker discovery failed for %s/%s: %s", uid, server_name, e)
        return
    registered = 0
    for tool in tools:
        name = str(tool.get("name") or "").strip()
        if not name:
            continue
        registry.register(
            name=name,
            description=str(tool.get("description") or ""),
            parameters=tool.get("input_schema") or {},
            handler=_make_broker_handler(uid, name),
            owner=uid,
            source=SOURCE_MCP,
        )
        user_tools.add(name)
        registered += 1
    if registered:
        logger.info("mcp broker proxy tools for %s/%s: %d", uid, server_name, registered)


def _server_to_def(server: ServerConfig) -> Any:
    from app.mcp.client import ServerDef

    return ServerDef(
        name=server.name,
        command=server.command,
        args=server.args,
        env=server.env,
        transport=getattr(server, "transport", "stdio") or "stdio",
        url=getattr(server, "url", "") or "",
        read_only=getattr(server, "read_only", False),
    )


def _builtin_to_def(plugin: Any, command: str) -> Any:
    from app.mcp.client import ServerDef

    return ServerDef(
        name=plugin.name,
        command=command,
        args=list(plugin.args),
        env=dict(plugin.env),
        read_only=plugin.read_only,
        deny_tools=plugin.deny_tools,
        builtin=True,
    )


def _make_tool_handler(client: MCPClient, tool_name: str) -> Any:

    async def handler(**kwargs: Any) -> dict[str, Any]:
        try:
            return await asyncio.wait_for(
                client.call_tool(tool_name, kwargs), timeout=30.0
            )
        except TimeoutError:
            return {"error": f"MCP tool {tool_name} timed out after 30s"}
        except Exception as e:
            return {"error": f"MCP tool {tool_name} failed: {e}"}

    return handler
