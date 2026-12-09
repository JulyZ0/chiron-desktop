from __future__ import annotations

import json
import logging
import time
from typing import Any

logger = logging.getLogger(__name__)

INTERRUPT_TTL_SECONDS = 300

_LOCAL: dict[str, tuple[str, int, float]] = {}


def _fence_for(session_id: str, run_token: str, generation: int) -> tuple[str, int]:
    from app import run_registry

    current = run_registry.current_run_fence()
    if current is not None and (not run_token or current.run_token == run_token):
        if generation in (0, current.generation):
            return current.run_token, current.generation
        return "", 0
    if run_token:
        if generation < 1:
            fence = run_registry.resolve_run_fence(run_token)
            generation = fence.generation if fence is not None else 0
        return run_token, generation
    return "", 0


def _matches(value: Any, run_token: str, generation: int) -> bool:
    if isinstance(value, tuple) and len(value) == 3:
        value = value[:2]
    if isinstance(value, tuple) and len(value) == 2:
        return value == (run_token, generation)
    if isinstance(value, bytes):
        value = value.decode(errors="replace")
    if value == "1":
        return not run_token and generation == 0
    if value in (None, ""):
        return False
    try:
        data = json.loads(value)
    except (TypeError, ValueError):
        return False
    if not isinstance(data, dict):
        return False
    return bool(
        run_token
        and generation > 0
        and data.get("run_token") == run_token
        and data.get("generation") == generation
    )


def _is_legacy_local(value: tuple[str, int, float] | None) -> bool:
    return value is not None and value[0] == "" and value[1] == 0


def interrupt_key(session_id: str) -> str:
    from app.redis_keys import rkey

    return rkey("engine:interrupt:") + session_id


async def _resolve_redis(redis: Any = None) -> Any:
    if redis is not None:
        return redis
    try:
        from app.redis_client import get_redis

        return await get_redis()
    except Exception as exc:  # noqa: BLE001 — Redis 不可用时仍有本地快路径
        logger.debug("interrupt: redis unavailable (%s), local-only", exc)
        return None


def request_interrupt_local(
    session_id: str, *, run_token: str = "", generation: int = 0
) -> None:
    if session_id:
        token, gen = _fence_for(session_id, run_token, generation)
        if run_token and (not token or gen < 1):
            return
        local = _LOCAL.get(session_id)
        if not token and local is not None and not _is_legacy_local(local):
            return
        _LOCAL[session_id] = (token, gen, time.time())


async def request_interrupt(
    session_id: str, *, redis: Any = None, run_token: str = "", generation: int = 0
) -> bool:
    if not session_id:
        return False
    token, gen = _fence_for(session_id, run_token, generation)
    if run_token and (not token or gen < 1):
        return False
    if not token and redis is not None:
        from app.run_registry import owner_of

        owner = await owner_of(redis, session_id)
        if owner is not None:
            token = str(owner.get("run_token") or "")
            gen = int(owner.get("generation") or 0)
            if not token or gen < 1:
                return False
    local = _LOCAL.get(session_id)
    if not token and local is not None and not _is_legacy_local(local):
        return False
    request_interrupt_local(session_id, run_token=token, generation=gen)
    client = await _resolve_redis(redis)
    if client is None:
        return False
    value = json.dumps({"run_token": token, "generation": gen}) if token else "1"
    try:
        if token:
            from app.run_registry import run_key

            result = await client.eval(
                _REQUEST_LUA,
                2,
                run_key(session_id),
                interrupt_key(session_id),
                token,
                gen,
                value,
                INTERRUPT_TTL_SECONDS,
            )
        else:
            result = await client.eval(
                _REQUEST_LEGACY_LUA,
                1,
                interrupt_key(session_id),
                value,
                INTERRUPT_TTL_SECONDS,
            )
        if int(result) != 1:
            local = _LOCAL.get(session_id)
            if local is not None and local[:2] == (token, gen):
                _LOCAL.pop(session_id, None)
            return False
        return True
    except Exception as exc:  # noqa: BLE001
        logger.warning("interrupt: failed to set redis flag: %s", exc)
        return False


async def is_interrupted(
    session_id: str, *, redis: Any = None, run_token: str = "", generation: int = 0
) -> bool:
    return bool(
        await probe_interrupt(
            session_id, redis=redis, run_token=run_token, generation=generation
        )
    )


async def probe_interrupt(
    session_id: str,
    *,
    redis: Any = None,
    run_token: str = "",
    generation: int = 0,
) -> bool | None:
    if not session_id:
        return False
    token, gen = _fence_for(session_id, run_token, generation)
    if run_token and (not token or gen < 1):
        return None
    local = _LOCAL.get(session_id)
    if local is not None and _matches(local[:2], token, gen):
        return True
    client = await _resolve_redis(redis)
    if client is None:
        return None
    try:
        value = await client.get(interrupt_key(session_id))
        return _matches(value, token, gen)
    except Exception as exc:  # noqa: BLE001 — 读失败是"不知道"，不是"没有"
        logger.warning("interrupt: failed to read redis flag: %s", exc)
        return None


async def clear_interrupt(
    session_id: str, *, redis: Any = None, run_token: str = "", generation: int = 0
) -> None:
    token, gen = _fence_for(session_id, run_token, generation)
    if run_token and (not token or gen < 1):
        return
    local = _LOCAL.get(session_id)
    if local is not None and (
        (token and gen > 0 and _matches(local, token, gen)) or _is_legacy_local(local)
    ):
        _LOCAL.pop(session_id, None)
    client = await _resolve_redis(redis)
    if client is None:
        return
    try:
        if token and gen > 0:
            from app.run_registry import run_key

            await client.eval(
                _CLEAR_LUA,
                2,
                run_key(session_id),
                interrupt_key(session_id),
                token,
                gen,
            )
        elif not token:
            await client.eval(_CLEAR_LEGACY_LUA, 1, interrupt_key(session_id))
    except Exception as exc:  # noqa: BLE001
        logger.warning("interrupt: failed to clear redis flag: %s", exc)


_REQUEST_LUA = """
local cur = redis.call('GET', KEYS[1])
if not cur then return 0 end
local ok, data = pcall(cjson.decode, cur)
if not ok or type(data) ~= 'table' or data['run_token'] ~= ARGV[1]
   or data['generation'] ~= tonumber(ARGV[2]) then
  return 0
end
redis.call('SET', KEYS[2], ARGV[3], 'EX', ARGV[4])
return 1
"""

_REQUEST_LEGACY_LUA = """
local cur = redis.call('GET', KEYS[1])
if cur and cur ~= '1' then return 0 end
redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[2])
return 1
"""

_CLEAR_LUA = """
local owner = redis.call('GET', KEYS[1])
if owner then
  local ok, data = pcall(cjson.decode, owner)
  if not ok or type(data) ~= 'table' or data['run_token'] ~= ARGV[1]
     or data['generation'] ~= tonumber(ARGV[2]) then
    return 0
  end
end
local cur = redis.call('GET', KEYS[2])
if not cur then return 0 end
local ok, data = pcall(cjson.decode, cur)
if ok and type(data) == 'table' and data['run_token'] == ARGV[1]
   and data['generation'] == tonumber(ARGV[2]) then
  return redis.call('DEL', KEYS[2])
end
return 0
"""

_CLEAR_LEGACY_LUA = """
local cur = redis.call('GET', KEYS[1])
if cur == '1' then
  return redis.call('DEL', KEYS[1])
end
return 0
"""
