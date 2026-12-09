from __future__ import annotations

import asyncio
import json
import logging
import threading
import time
from collections import OrderedDict
from contextvars import ContextVar, Token
from dataclasses import dataclass
from typing import Any

logger = logging.getLogger(__name__)

RUN_TTL_SECONDS = 300
RUN_HEARTBEAT_SECONDS = 100


@dataclass(frozen=True, slots=True)
class RunFence:
    run_token: str
    generation: int


_CURRENT_FENCE: ContextVar[RunFence | None] = ContextVar("current_run_fence", default=None)
_FENCES: OrderedDict[str, RunFence] = OrderedDict()
_FENCE_LOCK = threading.Lock()
_MAX_FENCES = 4096


def bind_run_fence(run_token: str, generation: int, *, active: bool = False) -> RunFence | None:
    if not run_token or generation < 1:
        return None
    fence = RunFence(run_token, generation)
    with _FENCE_LOCK:
        _FENCES[run_token] = fence
        _FENCES.move_to_end(run_token)
        while len(_FENCES) > _MAX_FENCES:
            _FENCES.popitem(last=False)
    if active:
        activate_run_fence(fence)
    return fence


def current_run_fence() -> RunFence | None:
    return _CURRENT_FENCE.get()


def resolve_run_fence(run_token: str = "", generation: int = 0) -> RunFence | None:
    if generation < 0 or not run_token:
        return None
    with _FENCE_LOCK:
        fence = _FENCES.get(run_token)
    if generation > 0 and fence is not None and fence.generation != generation:
        return None
    return fence


def activate_run_fence(fence: RunFence | None) -> Token[RunFence | None] | None:
    if fence is None or fence.run_token == "" or fence.generation < 1:
        return None
    return _CURRENT_FENCE.set(fence)


def deactivate_run_fence(token: Token[RunFence | None] | None) -> None:
    if token is not None:
        _CURRENT_FENCE.reset(token)


def run_key(session_id: str) -> str:
    from app.redis_keys import rkey

    return rkey("engine:run:") + session_id


def _payload(
    instance_id: str,
    run_token: str,
    generation: int,
    owner_uid: str,
    url: str,
    started_at: str,
) -> str:
    return json.dumps(
        {
            "instance_id": instance_id,
            "run_token": run_token,
            "generation": generation,
            "owner_uid": owner_uid,
            "url": url,
            "started_at": started_at,
            "last_seen": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        }
    )


async def owner_of(redis: Any, session_id: str) -> dict[str, Any] | None:
    if redis is None or not session_id:
        return None
    try:
        raw = await redis.get(run_key(session_id))
    except Exception as exc:  # noqa: BLE001 - 归属查询失败不阻断审批
        logger.debug("run registry read failed: %s", exc)
        return None
    if not raw:
        return None
    try:
        data = json.loads(raw.decode() if isinstance(raw, bytes) else raw)
    except (ValueError, AttributeError):
        return None
    return data if isinstance(data, dict) else None


_ACTIVE_TOKENS: dict[str, str] = {}


def note_active_token(session_id: str, run_token: str) -> None:
    if session_id and run_token:
        _ACTIVE_TOKENS[session_id] = run_token


def clear_active_token(session_id: str, run_token: str = "") -> None:
    if not session_id:
        return
    current = _ACTIVE_TOKENS.get(session_id)
    if run_token and current != run_token:
        return
    _ACTIVE_TOKENS.pop(session_id, None)


def is_active_token(session_id: str, run_token: str) -> bool:
    return bool(session_id and run_token and _ACTIVE_TOKENS.get(session_id) == run_token)


class RunLease:

    def __init__(
        self,
        redis: Any,
        session_id: str,
        instance_id: str,
        run_token: str,
        owner_uid: str = "",
        url: str = "",
        generation: int = 1,
    ) -> None:
        self._redis = redis
        self._session_id = session_id
        self._instance_id = instance_id
        self._run_token = run_token
        self._generation = generation
        self._owner_uid = owner_uid
        self._url = url
        self._started_at = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
        self._task: asyncio.Task[Any] | None = None
        self._started = False
        self._owned = False
        self.fence = RunFence(run_token, generation)

    @property
    def enabled(self) -> bool:
        return bool(self._redis and self._session_id)

    @property
    def owned(self) -> bool:
        return self._owned

    async def start(self) -> bool:
        if not self._run_token or self._generation < 1:
            return False
        if not self.enabled:
            self._started = True
            self._owned = True
            bind_run_fence(self._run_token, self._generation)
            return True
        for attempt in range(10):
            self._owned = await self._publish(claim=True)
            if self._owned:
                break
            if attempt < 9:
                await asyncio.sleep(0.1)
        if not self._owned:
            self._owned = await self._steal_stale_same_instance()
        if not self._owned:
            return False
        self._started = True
        bind_run_fence(self._run_token, self._generation)
        self._task = asyncio.create_task(self._loop())
        note_active_token(self._session_id, self._run_token)
        return True

    async def _steal_stale_same_instance(self) -> bool:
        owner = await owner_of(self._redis, self._session_id)
        if not owner:
            return await self._publish(claim=True)
        if str(owner.get("instance_id") or "") != self._instance_id:
            return False
        if str(owner.get("url") or "") != self._url:
            return False
        old_token = str(owner.get("run_token") or "")
        if not old_token or is_active_token(self._session_id, old_token):
            return False
        try:
            released = await self._redis.eval(
                _RELEASE_LUA,
                1,
                run_key(self._session_id),
                old_token,
                owner.get("generation") or 1,
            )
        except Exception as exc:  # noqa: BLE001 - 抢不到就是抢不到，由调用方失败
            logger.debug("stale run lease release failed: %s", exc)
            return False
        if int(released) != 1:
            return False
        logger.warning(
            "reclaimed stale run lease for session %s (old token %s)",
            self._session_id,
            old_token[:8],
        )
        return await self._publish(claim=True)

    async def stop(self) -> None:
        if self._task is not None:
            self._task.cancel()
            try:
                await self._task
            except asyncio.CancelledError:
                pass
            self._task = None
        self._started = False
        if not self.enabled or not self._owned:
            self._owned = False
            return
        try:
            await self._redis.eval(
                _RELEASE_LUA,
                1,
                run_key(self._session_id),
                self._run_token,
                self._generation,
            )
        except Exception as exc:  # noqa: BLE001
            logger.debug("run registry release failed: %s", exc)
        finally:
            self._owned = False

    async def _loop(self) -> None:
        try:
            while True:
                await asyncio.sleep(RUN_HEARTBEAT_SECONDS)
                await self._publish()
        except asyncio.CancelledError:
            raise
        except Exception as exc:  # noqa: BLE001 - 续期失败不阻断 run
            logger.warning("run registry heartbeat failed: %s", exc)

    async def _publish(self, *, claim: bool = False) -> bool:
        if not self._started and not claim:
            return self._owned
        if not claim and not self._owned:
            return False
        payload = _payload(
            self._instance_id,
            self._run_token,
            self._generation,
            self._owner_uid,
            self._url,
            self._started_at,
        )
        try:
            if claim:
                result = await self._redis.eval(
                    _CLAIM_LUA,
                    1,
                    run_key(self._session_id),
                    payload,
                    RUN_TTL_SECONDS,
                    self._run_token,
                    self._generation,
                )
            else:
                result = await self._redis.eval(
                    _PUBLISH_LUA,
                    1,
                    run_key(self._session_id),
                    payload,
                    RUN_TTL_SECONDS,
                    self._run_token,
                    self._generation,
                )
        except Exception as exc:  # noqa: BLE001
            logger.debug("run registry publish failed: %s", exc)
            return self._owned
        self._owned = int(result) == 1
        return self._owned


_CLAIM_LUA = """
local cur = redis.call('GET', KEYS[1])
if cur then
  local ok, data = pcall(cjson.decode, cur)
  if not ok or type(data) ~= 'table' or data['run_token'] ~= ARGV[3]
     or data['generation'] ~= tonumber(ARGV[4]) then
    return 0
  end
end
redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[2])
return 1
"""

_PUBLISH_LUA = """
local cur = redis.call('GET', KEYS[1])
if not cur then
  return 0
end
local ok, data = pcall(cjson.decode, cur)
if not ok or type(data) ~= 'table' or data['run_token'] ~= ARGV[3]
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
if ok and type(data) == 'table' and data['run_token'] == ARGV[1]
   and data['generation'] == tonumber(ARGV[2]) then
  return redis.call('DEL', KEYS[1])
end
return 0
"""
