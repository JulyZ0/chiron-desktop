from __future__ import annotations

import contextvars
import logging
from collections.abc import Iterator
from contextlib import contextmanager
from typing import Any

from app.redis_keys import rkey

logger = logging.getLogger(__name__)

SANDBOX_TOOL_NAMES = frozenset(
    {"run_code", "execute_python", "shell_exec", "persistent_shell"}
)

_SLOT_TTL_SECONDS = 300
_slot_key_prefix = "sem:sandbox:"

_held: contextvars.ContextVar[bool] = contextvars.ContextVar(
    "chiron_sandbox_slot_held", default=False
)

_ACQUIRE_LUA = """
local v = redis.call('INCR', KEYS[1])
if v > tonumber(ARGV[1]) then
  redis.call('DECR', KEYS[1])
  return 0
end
redis.call('EXPIRE', KEYS[1], ARGV[2])
return 1
"""

_RELEASE_LUA = """
local cur = redis.call('GET', KEYS[1])
if not cur then return 0 end
local n = tonumber(cur)
if not n or n <= 0 then return 0 end
redis.call('DECR', KEYS[1])
return 1
"""


def sandbox_slot_held() -> bool:
    return bool(_held.get())


class SandboxLease:

    def __init__(self, key: str = "", redis: Any = None) -> None:
        self.key = key
        self._redis = redis
        self._released = False

    @contextmanager
    def hold(self) -> Iterator[None]:
        token = _held.set(True)
        try:
            yield
        finally:
            _held.reset(token)

    async def release(self) -> None:
        if self._released or not self.key or self._redis is None:
            return
        self._released = True
        try:
            await self._redis.eval(_RELEASE_LUA, 1, self.key)
        except Exception as exc:  # noqa: BLE001 - 释放失败由 TTL 兜底
            logger.warning("sandbox slot release failed: %s", exc)


async def acquire_sandbox_slot() -> SandboxLease | None:
    from app.config import settings
    from app.tools.context import get_tenant_id_int

    limit = int(getattr(settings, "sandbox_max_concurrency_per_tenant", 0) or 0)
    tenant = get_tenant_id_int()
    if limit <= 0 or not tenant:
        return SandboxLease()

    key = rkey(f"{_slot_key_prefix}{tenant}")
    try:
        from app.redis_client import get_redis

        redis = await get_redis()
        ok = await redis.eval(_ACQUIRE_LUA, 1, key, limit, _SLOT_TTL_SECONDS)
        if int(ok or 0) == 1:
            return SandboxLease(key=key, redis=redis)
        return None
    except Exception as exc:  # noqa: BLE001 - 配额组件故障时放行
        logger.warning("sandbox slot acquire failed; allowing execution: %s", exc)
        return SandboxLease()
