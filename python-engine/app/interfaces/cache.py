from __future__ import annotations

from collections.abc import AsyncIterator
from typing import Protocol


class CacheClient(Protocol):

    async def get(self, key: str) -> str | None:
        ...

    async def set(
        self,
        key: str,
        value: str,
        ttl: int = 0,
    ) -> None:
        ...

    async def delete(self, key: str) -> None:
        ...

    async def rpush(self, key: str, value: str) -> None:
        ...

    async def lrange(
        self,
        key: str,
        start: int,
        stop: int,
    ) -> list[str]:
        ...

    async def expire(self, key: str, ttl: int) -> None:
        ...

    def scan_iter(self, match: str) -> AsyncIterator[str]:
        ...

    async def ping(self) -> bool:
        ...

    async def close(self) -> None:
        ...
