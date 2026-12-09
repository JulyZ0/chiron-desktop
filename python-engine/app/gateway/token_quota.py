from __future__ import annotations

import time
from typing import Any

from app.redis_keys import rkey

_KEY_PREFIX = "ratelimit:llm:tpm"
_TTL_SECONDS = 120


def _minute() -> str:
    return time.strftime("%Y%m%d%H%M", time.gmtime())


class TokenQuota:
    def __init__(
        self,
        redis: Any,
        *,
        tenant_tpm: int = 0,
        user_tpm: int = 0,
        key_prefix: str = _KEY_PREFIX,
    ) -> None:
        self._redis = redis
        self.tenant_tpm = max(0, int(tenant_tpm or 0))
        self.user_tpm = max(0, int(user_tpm or 0))
        self._prefix = key_prefix.strip().strip(":") or _KEY_PREFIX

    @property
    def enabled(self) -> bool:
        return self.tenant_tpm > 0 or self.user_tpm > 0

    def _key(self, scope: str, key: int | str) -> str:
        return rkey(f"{self._prefix}:{scope}:{key}:{_minute()}")

    async def _used(self, scope: str, key: int | str) -> int:
        raw = await self._redis.get(self._key(scope, key))
        try:
            return int(raw or 0)
        except (TypeError, ValueError):
            return 0

    async def exceeded(self, tenant_id: int, user_id: str) -> str:
        if self.tenant_tpm > 0 and tenant_id:
            if await self._used("tenant", tenant_id) >= self.tenant_tpm:
                return "tenant"
        if self.user_tpm > 0 and user_id:
            if await self._used("user", user_id) >= self.user_tpm:
                return "user"
        return ""

    async def add(self, tenant_id: int, user_id: str, tokens: int) -> None:
        if tokens <= 0:
            return
        pairs: list[tuple[str, int | str]] = []
        if self.tenant_tpm > 0 and tenant_id:
            pairs.append(("tenant", tenant_id))
        if self.user_tpm > 0 and user_id:
            pairs.append(("user", user_id))
        for scope, key in pairs:
            name = self._key(scope, key)
            await self._redis.incrby(name, tokens)
            await self._redis.expire(name, _TTL_SECONDS)
