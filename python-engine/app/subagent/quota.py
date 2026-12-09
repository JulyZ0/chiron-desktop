from __future__ import annotations

import logging
import os
import time
import uuid
from typing import Any

logger = logging.getLogger(__name__)

DEFAULT_SESSION_LIMIT = 8
DEFAULT_TENANT_LIMIT = 24
DEFAULT_GLOBAL_LIMIT = 96
DEFAULT_LEASE_SECONDS = 3600

_ACQUIRE_LUA = """
local now = tonumber(ARGV[1])
local lease_ms = tonumber(ARGV[2])
local member = ARGV[3]
local lim = {tonumber(ARGV[4]), tonumber(ARGV[5]), tonumber(ARGV[6])}
local names = {'tenant', 'session', 'global'}

-- 先清掉已过期的租约，否则崩溃留下的僵尸槽位会永久占用配额。
for i = 1, 3 do
  redis.call('ZREMRANGEBYSCORE', KEYS[i], '-inf', now)
end

for i = 1, 3 do
  if lim[i] > 0 and redis.call('ZCARD', KEYS[i]) >= lim[i] then
    return names[i]
  end
end

for i = 1, 3 do
  redis.call('ZADD', KEYS[i], now + lease_ms, member)
  redis.call('PEXPIRE', KEYS[i], lease_ms)
end
return 'ok'
"""

_RELEASE_LUA = """
for i = 1, 3 do
  redis.call('ZREM', KEYS[i], ARGV[1])
end
return 1
"""


def _env_int(name: str, default: int) -> int:
    raw = (os.getenv(name) or "").strip()
    if not raw:
        return default
    try:
        return int(raw)
    except ValueError:
        return default


def limits() -> tuple[int, int, int]:
    return (
        max(0, _env_int("SUBAGENT_QUOTA_PER_TENANT", DEFAULT_TENANT_LIMIT)),
        max(0, _env_int("SUBAGENT_QUOTA_PER_SESSION", DEFAULT_SESSION_LIMIT)),
        max(0, _env_int("SUBAGENT_QUOTA_GLOBAL", DEFAULT_GLOBAL_LIMIT)),
    )


def lease_seconds() -> int:
    return max(1, _env_int("SUBAGENT_QUOTA_LEASE_SECONDS", DEFAULT_LEASE_SECONDS))


def new_owner_id() -> str:
    return f"sq_{uuid.uuid4().hex[:12]}"


def _keys(tenant_id: int, session_id: str) -> list[str]:
    return [
        f"subq:t:{int(tenant_id or 0)}",
        f"subq:s:{session_id}",
        "subq:g",
    ]


def _as_text(value: Any) -> str:
    if isinstance(value, (bytes, bytearray)):
        return value.decode("utf-8", errors="replace")
    return str(value)


async def acquire(*, owner: str, tenant_id: int, session_id: str) -> str | None:
    if not session_id:
        return None

    t_lim, s_lim, g_lim = limits()
    if t_lim == 0 and s_lim == 0 and g_lim == 0:
        return None

    from app.redis_client import get_redis

    now_ms = int(time.time() * 1000)
    try:
        redis = await get_redis()
        verdict = await redis.eval(
            _ACQUIRE_LUA,
            3,
            *_keys(tenant_id, session_id),
            now_ms,
            lease_seconds() * 1000,
            owner,
            t_lim,
            s_lim,
            g_lim,
        )
    except Exception as exc:  # noqa: BLE001 — 见 docstring：配额不可用不该阻断委派
        logger.warning("subagent quota unavailable, allowing delegation: %s", exc)
        return None

    text = _as_text(verdict)
    if text == "ok":
        return None
    logger.info("subagent quota exceeded (layer=%s tenant=%s session=%s)", text, tenant_id, session_id)
    return text


async def release(*, owner: str, tenant_id: int, session_id: str) -> None:
    if not owner or not session_id:
        return

    from app.redis_client import get_redis

    try:
        redis = await get_redis()
        await redis.eval(_RELEASE_LUA, 3, *_keys(tenant_id, session_id), owner)
    except Exception as exc:  # noqa: BLE001 — 租约 TTL 会兜底
        logger.warning("subagent quota release failed (owner=%s): %s", owner, exc)


def rejection_payload(layer: str, *, tenant_id: int, session_id: str) -> dict[str, Any]:
    limit = {"tenant": limits()[0], "session": limits()[1], "global": limits()[2]}.get(layer, 0)
    scope = {
        "tenant": "this tenant",
        "session": "this conversation",
        "global": "this deployment",
    }.get(layer, "the system")
    return {
        "status": "rejected",
        "reason": "subagent_quota_exceeded",
        "layer": layer,
        "limit": limit,
        "error": (
            f"Too many concurrent subagents for {scope} (limit={limit}). "
            "Do the work yourself instead, or wait for a running subagent to finish "
            "before delegating again. Retrying immediately will be rejected again."
        ),
        "retryable": False,
    }
