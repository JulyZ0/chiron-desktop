from __future__ import annotations

import asyncio
import json
import logging
import uuid
from collections.abc import Awaitable, Callable
from typing import Any

from app.redis_client import aclose_pubsub

logger = logging.getLogger(__name__)

_ACQUIRE_LUA = """
if redis.call('SET', KEYS[1], ARGV[1], 'NX', 'EX', ARGV[2]) then
  return 1
end
return 0
"""

_RENEW_LUA = """
if redis.call('GET', KEYS[1]) == ARGV[1] then
  redis.call('EXPIRE', KEYS[1], ARGV[2])
  return 1
end
return 0
"""

_RELEASE_LUA = """
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
"""


def _owner_key(user_id: str) -> str:
    from app.redis_keys import rkey

    return rkey("mcp:owner:") + user_id


def _tools_key(user_id: str) -> str:
    from app.redis_keys import rkey

    return rkey("mcp:tools:") + user_id


def _invoke_channel(instance_id: str) -> str:
    from app.redis_keys import rkey

    return rkey("mcp:invoke:") + instance_id


def _reply_channel(instance_id: str) -> str:
    from app.redis_keys import rkey

    return rkey("mcp:reply:") + instance_id


class MCPOwnerLease:

    def __init__(self, redis: Any, instance_id: str, ttl: int) -> None:
        self._redis = redis
        self._instance_id = instance_id
        self._ttl = max(30, int(ttl))

    @property
    def enabled(self) -> bool:
        return self._redis is not None

    async def acquire(self, user_id: str) -> bool:
        if not self.enabled or not user_id:
            return True
        try:
            res = await self._redis.eval(
                _ACQUIRE_LUA, 1, _owner_key(user_id), self._instance_id, self._ttl
            )
            return int(res) == 1
        except Exception as exc:  # noqa: BLE001 - Redis 抖动：本轮不接管
            logger.warning("mcp owner acquire deferred for %s: %s", user_id, exc)
            return False

    async def renew(self, user_id: str) -> bool | None:
        if not self.enabled or not user_id:
            return True
        try:
            res = await self._redis.eval(
                _RENEW_LUA, 1, _owner_key(user_id), self._instance_id, self._ttl
            )
            return int(res) == 1
        except Exception as exc:  # noqa: BLE001
            logger.debug("mcp owner renew errored for %s (keeping): %s", user_id, exc)
            return None

    async def release(self, user_id: str) -> None:
        if not self.enabled or not user_id:
            return
        try:
            await self._redis.eval(
                _RELEASE_LUA, 1, _owner_key(user_id), self._instance_id
            )
        except Exception as exc:  # noqa: BLE001
            logger.debug("mcp owner release failed for %s: %s", user_id, exc)

    async def owner_of(self, user_id: str) -> str | None:
        if not self.enabled or not user_id:
            return None
        try:
            raw = await self._redis.get(_owner_key(user_id))
        except Exception:  # noqa: BLE001
            return None
        if not raw:
            return None
        return raw.decode() if isinstance(raw, bytes) else str(raw)

    async def publish_tools(self, user_id: str, tools: list[dict[str, Any]]) -> None:
        if not self.enabled or not user_id:
            return
        try:
            await self._redis.set(
                _tools_key(user_id), json.dumps(tools, ensure_ascii=False), ex=self._ttl
            )
        except Exception as exc:  # noqa: BLE001
            logger.debug("mcp tools publish failed for %s: %s", user_id, exc)

    async def read_tools(self, user_id: str) -> list[dict[str, Any]]:
        if not self.enabled or not user_id:
            return []
        try:
            raw = await self._redis.get(_tools_key(user_id))
        except Exception:  # noqa: BLE001
            return []
        if not raw:
            return []
        try:
            data = json.loads(raw.decode() if isinstance(raw, bytes) else raw)
        except (ValueError, AttributeError):
            return []
        return data if isinstance(data, list) else []


class MCPBridge:

    def __init__(
        self,
        redis: Any,
        instance_id: str,
        handler: Callable[[str, dict[str, Any]], Awaitable[Any]],
        timeout: float = 30.0,
    ) -> None:
        self._redis = redis
        self._instance_id = instance_id
        self._handler = handler
        self._timeout = max(1.0, float(timeout))
        self._pending: dict[str, asyncio.Future[Any]] = {}
        self._tasks: list[asyncio.Task[Any]] = []

    async def start(self) -> None:
        if self._redis is None:
            return
        self._tasks = [
            asyncio.create_task(self._serve_requests()),
            asyncio.create_task(self._serve_replies()),
        ]
        logger.info("mcp bridge started (instance=%s)", self._instance_id)

    async def stop(self) -> None:
        for t in self._tasks:
            t.cancel()
        for t in self._tasks:
            try:
                await t
            except asyncio.CancelledError:
                pass
        self._tasks = []
        for fut in list(self._pending.values()):
            if not fut.done():
                fut.cancel()
        self._pending.clear()

    async def invoke(self, owner_instance_id: str, tool_name: str, args: dict[str, Any]) -> Any:
        if self._redis is None or not owner_instance_id:
            raise RuntimeError("MCP bridge unavailable (no Redis or missing owner)")
        req_id = uuid.uuid4().hex
        loop = asyncio.get_running_loop()
        fut: asyncio.Future[Any] = loop.create_future()
        self._pending[req_id] = fut
        payload = json.dumps(
            {
                "req_id": req_id,
                "reply_to": self._instance_id,
                "tool": tool_name,
                "args": args or {},
            },
            ensure_ascii=False,
        )
        try:
            await self._redis.publish(_invoke_channel(owner_instance_id), payload)
            return await asyncio.wait_for(fut, timeout=self._timeout)
        except TimeoutError as e:
            raise RuntimeError(
                f"MCP 跨实例调用超时（owner={owner_instance_id}, tool={tool_name}, "
                f"timeout={self._timeout}s）——owner 可能已下线"
            ) from e
        finally:
            self._pending.pop(req_id, None)

    async def _serve_requests(self) -> None:
        pubsub = self._redis.pubsub()
        await pubsub.subscribe(_invoke_channel(self._instance_id))
        try:
            async for msg in pubsub.listen():
                if msg.get("type") != "message":
                    continue
                try:
                    req = json.loads(msg["data"])
                except (ValueError, TypeError):
                    continue
                reply_to = req.get("reply_to") or ""
                req_id = req.get("req_id") or ""
                if not reply_to or not req_id:
                    continue
                try:
                    result = await self._handler(req.get("tool", ""), req.get("args") or {})
                    resp = {"req_id": req_id, "ok": True, "result": result}
                except Exception as e:  # noqa: BLE001 - 远端失败要如实回传
                    resp = {"req_id": req_id, "ok": False, "error": str(e)}
                try:
                    await self._redis.publish(
                        _reply_channel(reply_to), json.dumps(resp, ensure_ascii=False)
                    )
                except Exception as exc:  # noqa: BLE001
                    logger.warning("mcp bridge reply failed: %s", exc)
        except asyncio.CancelledError:
            raise
        finally:
            try:
                await pubsub.unsubscribe(_invoke_channel(self._instance_id))
                await aclose_pubsub(pubsub)
            except Exception:  # noqa: BLE001
                pass

    async def _serve_replies(self) -> None:
        pubsub = self._redis.pubsub()
        await pubsub.subscribe(_reply_channel(self._instance_id))
        try:
            async for msg in pubsub.listen():
                if msg.get("type") != "message":
                    continue
                try:
                    resp = json.loads(msg["data"])
                except (ValueError, TypeError):
                    continue
                fut = self._pending.get(resp.get("req_id") or "")
                if fut is None or fut.done():
                    continue
                if resp.get("ok"):
                    fut.set_result(resp.get("result"))
                else:
                    fut.set_exception(
                        RuntimeError(resp.get("error") or "remote MCP call failed")
                    )
        except asyncio.CancelledError:
            raise
        finally:
            try:
                await pubsub.unsubscribe(_reply_channel(self._instance_id))
                await aclose_pubsub(pubsub)
            except Exception:  # noqa: BLE001
                pass
