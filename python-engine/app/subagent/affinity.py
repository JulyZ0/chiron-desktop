from __future__ import annotations

import asyncio
import json
import logging
import os
import socket
import threading
import time
import uuid
from typing import Any

logger = logging.getLogger(__name__)

OWNER_KEY_PREFIX = "subagent:run:"
ACK_KEY_PREFIX = "subagent:cancel:ack:"

DEFAULT_OWNER_TTL = 6 * 3600
OWNER_HEARTBEAT_SECONDS = 600
ACK_TTL_SECONDS = 120

_OWNED: dict[str, tuple[str, int]] = {}
_OWNED_LOCK = threading.Lock()

_CLAIM_LUA = """
local cur = redis.call('GET', KEYS[1])
if cur then
  local ok, data = pcall(cjson.decode, cur)
  if not ok or type(data) ~= 'table' or data['token'] ~= ARGV[3]
     or data['generation'] ~= tonumber(ARGV[4]) then
    return 0
  end
end
redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[2])
return 1
"""

_PUBLISH_LUA = """
local cur = redis.call('GET', KEYS[1])
if not cur then return 0 end
local ok, data = pcall(cjson.decode, cur)
if not ok or type(data) ~= 'table' or data['token'] ~= ARGV[3]
   or data['generation'] ~= tonumber(ARGV[4]) then
  return 0
end
redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[2])
return 1
"""

_RELEASE_LUA = """
local cur = redis.call('GET', KEYS[1])
if not cur then
  return 0
end
local ok, data = pcall(cjson.decode, cur)
if ok and type(data) == 'table' and data['token'] == ARGV[1]
   and data['generation'] == tonumber(ARGV[2]) then
  return redis.call('DEL', KEYS[1])
end
return 0
"""

_ACK_LUA = """
local cur = redis.call('GET', KEYS[1])
if not cur then return 0 end
local ok, data = pcall(cjson.decode, cur)
if not ok or type(data) ~= 'table' or data['token'] ~= ARGV[1]
   or data['generation'] ~= tonumber(ARGV[2]) then
  return 0
end
redis.call('LPUSH', KEYS[2], '1')
redis.call('EXPIRE', KEYS[2], ARGV[3])
return 1
"""


def instance_id() -> str:
    from app.config import settings

    if settings.instance_id:
        return settings.instance_id
    if settings.pod_name:
        return settings.pod_name
    return f"{socket.gethostname()}-{uuid.uuid4().hex[:8]}"


_INSTANCE_CACHE = ""


def cached_instance_id() -> str:
    global _INSTANCE_CACHE
    if not _INSTANCE_CACHE:
        _INSTANCE_CACHE = instance_id()
    return _INSTANCE_CACHE


def owner_key(run_id: str) -> str:
    from app.redis_keys import rkey

    return rkey(OWNER_KEY_PREFIX) + run_id


def ack_key(run_id: str) -> str:
    from app.redis_keys import rkey

    return rkey(ACK_KEY_PREFIX) + run_id


def owner_ttl() -> int:
    raw = (os.getenv("SUBAGENT_OWNER_TTL_SECONDS") or "").strip()
    try:
        value = int(raw) if raw else DEFAULT_OWNER_TTL
    except ValueError:
        value = DEFAULT_OWNER_TTL
    return value if value > 0 else DEFAULT_OWNER_TTL


def _payload(
    *, run_id: str, token: str, generation: int, session_id: str, tenant_id: int
) -> str:
    from app.config import settings

    return json.dumps({
        "instance_id": cached_instance_id(),
        "url": getattr(settings, "engine_advertise_url", "") or "",
        "token": token,
        "generation": generation,
        "run_id": run_id,
        "session_id": session_id,
        "tenant_id": tenant_id,
        "started_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "last_seen": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
    })


async def get_owner_redis() -> Any:
    try:
        from app.redis_client import get_redis

        return await get_redis()
    except Exception as exc:  # noqa: BLE001
        logger.debug("subagent affinity: redis unavailable: %s", str(exc)[:160])
        return None


async def claim_owner(
    redis: Any,
    run_id: str,
    *,
    token: str,
    generation: int,
    session_id: str = "",
    tenant_id: int = 0,
) -> bool:
    if redis is None or not run_id or not token or generation < 1:
        return False
    try:
        result = await redis.eval(
            _CLAIM_LUA,
            1,
            owner_key(run_id),
            _payload(
                run_id=run_id,
                token=token,
                generation=generation,
                session_id=session_id,
                tenant_id=tenant_id,
            ),
            owner_ttl(),
            token,
            generation,
        )
        if int(result) != 1:
            return False
        with _OWNED_LOCK:
            _OWNED[run_id] = (token, generation)
        return True
    except Exception as exc:  # noqa: BLE001
        logger.warning("subagent affinity claim failed: run=%s err=%s", run_id, str(exc)[:160])
        return False


async def publish_owner(
    redis: Any,
    run_id: str,
    *,
    token: str,
    generation: int = 1,
    session_id: str = "",
    tenant_id: int = 0,
) -> bool:
    if redis is None or not run_id or not token or generation < 1:
        return False
    try:
        result = await redis.eval(
            _PUBLISH_LUA,
            1,
            owner_key(run_id),
            _payload(
                run_id=run_id,
                token=token,
                generation=generation,
                session_id=session_id,
                tenant_id=tenant_id,
            ),
            owner_ttl(),
            token,
            generation,
        )
        if int(result) != 1:
            with _OWNED_LOCK:
                if _OWNED.get(run_id) == (token, generation):
                    _OWNED.pop(run_id, None)
            return False
        with _OWNED_LOCK:
            _OWNED[run_id] = (token, generation)
        return True
    except Exception as exc:  # noqa: BLE001 - 归属写入失败不该影响子 Agent
        logger.warning("subagent affinity publish failed: run=%s err=%s", run_id, str(exc)[:160])
        return False


async def release_owner(
    redis: Any, run_id: str, token: str = "", generation: int = 0
) -> bool:
    if redis is None or not run_id or not token or generation < 1:
        return False
    try:
        result = await redis.eval(
            _RELEASE_LUA, 1, owner_key(run_id), token, generation
        )
        if int(result) == 1:
            with _OWNED_LOCK:
                if _OWNED.get(run_id) == (token, generation):
                    _OWNED.pop(run_id, None)
        return int(result) == 1
    except Exception as exc:  # noqa: BLE001
        logger.debug("subagent affinity release failed: run=%s err=%s", run_id, str(exc)[:160])
        return False


async def owner_of(redis: Any, run_id: str) -> dict[str, Any] | None:
    if redis is None or not run_id:
        return None
    try:
        raw = await redis.get(owner_key(run_id))
    except Exception as exc:  # noqa: BLE001
        logger.debug("subagent affinity read failed: %s", str(exc)[:160])
        return None
    if not raw:
        return None
    try:
        data = json.loads(raw.decode() if isinstance(raw, bytes) else raw)
    except (ValueError, AttributeError):
        return None
    return data if isinstance(data, dict) else None


async def ack_cancel(
    redis: Any, run_id: str, token: str = "", generation: int = 0
) -> bool:
    if redis is None or not run_id:
        return False
    if not token or generation < 1:
        with _OWNED_LOCK:
            fence = _OWNED.get(run_id)
        if fence is None:
            return False
        token, generation = fence
    try:
        result = await redis.eval(
            _ACK_LUA,
            2,
            owner_key(run_id),
            ack_key(run_id),
            token,
            generation,
            ACK_TTL_SECONDS,
        )
        return int(result) == 1
    except Exception as exc:  # noqa: BLE001 - 回执失败只影响网关的判定精度
        logger.warning("subagent cancel ack failed: run=%s err=%s", run_id, str(exc)[:160])
        return False


class OwnerLease:

    def __init__(
        self,
        run_id: str,
        *,
        session_id: str = "",
        tenant_id: int = 0,
        redis: Any = None,
        ttl_seconds: int | None = None,
        generation: int = 1,
    ) -> None:
        self._run_id = run_id
        self._session_id = session_id
        self._tenant_id = tenant_id
        self._redis = redis
        self._token = uuid.uuid4().hex
        self._generation = generation
        self._ttl = ttl_seconds
        self._task: asyncio.Task[Any] | None = None
        self._owned = False

    @property
    def enabled(self) -> bool:
        return bool(self._run_id)

    async def start(self) -> bool:
        if not self.enabled:
            return False
        if self._redis is None:
            self._redis = await get_owner_redis()
        ok = await claim_owner(
            self._redis,
            self._run_id,
            token=self._token,
            generation=self._generation,
            session_id=self._session_id,
            tenant_id=self._tenant_id,
        )
        self._owned = ok
        if ok and self._task is None:
            self._task = asyncio.create_task(self._loop())
        return ok

    async def stop(self) -> None:
        if self._task is not None:
            self._task.cancel()
            try:
                await self._task
            except asyncio.CancelledError:
                pass
            except Exception:  # noqa: BLE001 - 续期循环的异常不该影响收尾
                pass
            self._task = None
        if self._owned:
            await release_owner(
                self._redis, self._run_id, self._token, self._generation
            )
            self._owned = False

    async def _loop(self) -> None:
        try:
            while True:
                await asyncio.sleep(OWNER_HEARTBEAT_SECONDS)
                if self._redis is None:
                    self._redis = await get_owner_redis()
                if not await publish_owner(
                    self._redis,
                    self._run_id,
                    token=self._token,
                    generation=self._generation,
                    session_id=self._session_id,
                    tenant_id=self._tenant_id,
                ):
                    self._owned = False
                    return
        except asyncio.CancelledError:
            raise
        except Exception as exc:  # noqa: BLE001 - 续期失败不阻断 run
            logger.warning("subagent affinity heartbeat failed: run=%s err=%s",
                           self._run_id, str(exc)[:160])


async def release_owners(run_ids: list[str]) -> int:
    if not run_ids:
        return 0
    redis = await get_owner_redis()
    if redis is None:
        return 0
    released = 0
    for run_id in run_ids:
        with _OWNED_LOCK:
            fence = _OWNED.get(run_id)
        if fence is None:
            continue
        try:
            if await release_owner(redis, run_id, fence[0], fence[1]):
                released += 1
        except Exception as exc:  # noqa: BLE001
            logger.debug("subagent affinity release-all failed: run=%s err=%s",
                         run_id, str(exc)[:160])
    if released:
        logger.info("subagent affinity: released %d owned run(s) on shutdown", released)
    return released
