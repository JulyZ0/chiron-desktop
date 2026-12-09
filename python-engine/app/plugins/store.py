from __future__ import annotations

import asyncio
import json
import logging
import os
import threading
import time
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

logger = logging.getLogger(__name__)




def plugin_data_dir() -> Path:
    env = os.environ.get("PLUGIN_DATA_DIR")
    if env:
        return Path(env).resolve()
    return Path(os.getcwd()).resolve().parent / "data" / "plugins"


@dataclass
class ServerConfig:

    name: str
    transport: str = "stdio"
    command: str = ""
    args: list[str] = field(default_factory=list)
    env: dict[str, str] = field(default_factory=dict)
    url: str = ""
    description: str = ""
    version: str = ""
    status: str = "active"
    approved: bool = False
    read_only: bool = False

    def __post_init__(self) -> None:
        if not self.transport or not str(self.transport).strip():
            self.transport = "stdio"
        else:
            self.transport = str(self.transport).strip()


class PluginStore:

    def __init__(self, data_dir: str | Path | None = None) -> None:
        self._root = Path(data_dir) if data_dir else plugin_data_dir()

    def _path(self, user_id: str) -> Path:
        return self._root / user_id / "plugins.json"

    def save(self, user_id: str, servers: list[ServerConfig]) -> None:
        p = self._path(user_id)
        p.parent.mkdir(parents=True, exist_ok=True)
        data = {"mcp_servers": [s.__dict__ for s in servers]}
        p.write_text(json.dumps(data, ensure_ascii=False, indent=2), encoding="utf-8")

    def load(self, user_id: str) -> list[ServerConfig]:
        p = self._path(user_id)
        try:
            data = json.loads(p.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError):
            return []
        servers = []
        for s in data.get("mcp_servers", []) or []:
            try:
                servers.append(
                    ServerConfig(
                        name=s["name"],
                        transport=s.get("transport", "") or "",
                        command=s.get("command", "") or "",
                        args=s.get("args", []) or [],
                        env=s.get("env", {}) or {},
                        url=s.get("url", "") or "",
                        description=s.get("description", ""),
                        version=s.get("version", ""),
                        status=s.get("status", "active"),
                        approved=bool(s.get("approved", False)),
                        read_only=bool(s.get("read_only", False)),
                    )
                )
            except (KeyError, TypeError):
                continue
        return servers

    def commands_enabled(self, user_id: str) -> bool:
        try:
            data = json.loads(self._path(user_id).read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError):
            return False
        return bool(data.get("commands_enabled", False))

    def set_commands_enabled(self, user_id: str, enabled: bool) -> None:
        path = self._path(user_id)
        try:
            data = json.loads(path.read_text(encoding="utf-8"))
            if not isinstance(data, dict):
                data = {}
        except (OSError, json.JSONDecodeError):
            data = {}
        data["commands_enabled"] = bool(enabled)
        data.setdefault("mcp_servers", [])
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(json.dumps(data, ensure_ascii=False, indent=2), encoding="utf-8")

    def active_servers(self, user_id: str) -> list[ServerConfig]:
        if not self.commands_enabled(user_id):
            skipped = [s.name for s in self.load(user_id) if s.status == "active"]
            if skipped:
                logger.info(
                    "user %s 未开启插件执行总开关，跳过 %d 个 active 配置",
                    user_id,
                    len(skipped),
                )
            return []
        servers = []
        rejected = []
        for s in self.load(user_id):
            if s.status != "active":
                continue
            if not s.approved:
                rejected.append(s.name)
                continue
            servers.append(s)
        if rejected:
            logger.info("user %s 有 %d 个 active 但未授权的插件，已跳过", user_id, len(rejected))
        return servers

    def signature(self, user_id: str) -> str:
        servers = sorted(self.load(user_id), key=lambda s: s.name)
        return json.dumps(
            [s.__dict__ for s in servers], ensure_ascii=False, sort_keys=True
        )




class ActiveTracker:

    DEFAULT_WINDOW = 30 * 60

    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._last: dict[str, float] = {}

    def touch(self, user_id: str) -> None:
        if not user_id:
            return
        with self._lock:
            self._last[user_id] = time.time()

    def _window(self, window: int | None) -> int:
        return self.DEFAULT_WINDOW if window is None else window

    def is_active(self, user_id: str, window: int | None = None) -> bool:
        if not user_id:
            return False
        with self._lock:
            ts = self._last.get(user_id, 0)
        return (time.time() - ts) <= self._window(window)

    def active_users(self, window: int | None = None) -> list[str]:
        cutoff = time.time() - self._window(window)
        with self._lock:
            return [uid for uid, ts in self._last.items() if ts > cutoff]

    def active_users_sorted(self, window: int | None = None, limit: int = 0) -> list[str]:
        cutoff = time.time() - self._window(window)
        with self._lock:
            items = sorted(
                ((uid, ts) for uid, ts in self._last.items() if ts > cutoff),
                key=lambda kv: kv[1],
                reverse=True,
            )
        users = [uid for uid, _ in items]
        return users[:limit] if limit > 0 else users

    def prune(self, window: int | None = None) -> int:
        cutoff = time.time() - self._window(window)
        with self._lock:
            stale = [uid for uid, ts in self._last.items() if ts <= cutoff]
            for uid in stale:
                del self._last[uid]
        return len(stale)

    shared = False

    async def pull(self) -> None:
        return None


def active_users_key() -> str:
    from app.redis_keys import rkey

    return rkey("mcp:active_users")


class RedisActiveTracker(ActiveTracker):

    shared = True

    def __init__(self, redis: Any, *, window: int | None = None) -> None:
        super().__init__()
        self._redis = redis
        self._window_override = window
        self._pending: dict[str, float] = {}
        self._flush_tasks: set[Any] = set()
        self._key = active_users_key()

    def touch(self, user_id: str) -> None:
        if not user_id:
            return
        ts = time.time()
        with self._lock:
            self._last[user_id] = ts
            self._pending[user_id] = ts
        self._schedule_flush()

    def _schedule_flush(self) -> None:
        try:
            loop = asyncio.get_running_loop()
        except RuntimeError:
            return
        task = loop.create_task(self.flush_pending())
        self._flush_tasks.add(task)
        task.add_done_callback(self._flush_tasks.discard)

    async def flush_pending(self) -> None:
        with self._lock:
            if not self._pending:
                return
            items = dict(self._pending)
            self._pending.clear()
        try:
            await self._redis.zadd(self._key, items)
            await self._redis.expire(self._key, self._window(None) + 60)
        except Exception as e:  # noqa: BLE001 — 降级为进程内，不影响轮询
            logger.warning("MCP 活跃标记写入失败（降级为进程内）: %s", e)
            with self._lock:
                for uid, ts in items.items():
                    if ts > self._pending.get(uid, 0):
                        self._pending[uid] = ts

    async def pull(self) -> None:
        await self.flush_pending()
        cutoff = time.time() - self._window(None)
        try:
            remote = await self._redis.zrangebyscore(
                self._key, min=cutoff, max="+inf", withscores=True
            )
            await self._redis.zremrangebyscore(self._key, min="-inf", max=cutoff)
        except Exception as e:  # noqa: BLE001
            logger.warning("MCP 活跃标记同步失败（沿用本实例视角）: %s", e)
            return
        with self._lock:
            for uid, ts in remote:
                ts_f = float(ts)
                if ts_f > self._last.get(str(uid), 0):
                    self._last[str(uid)] = ts_f

    def _window(self, window: int | None) -> int:
        if window is not None:
            return window
        if self._window_override is not None:
            return self._window_override
        return self.DEFAULT_WINDOW
