from __future__ import annotations

from collections.abc import AsyncIterator
from contextlib import asynccontextmanager

import httpx

_DEFAULT_TIMEOUT = 5.0

_clients: dict[tuple[float | None, bool], httpx.AsyncClient] = {}


def get_shared_client(
    timeout: float | None = _DEFAULT_TIMEOUT, *, follow_redirects: bool = False
) -> httpx.AsyncClient:
    key: tuple[float | None, bool] = (timeout, bool(follow_redirects))
    client = _clients.get(key)
    if client is None or client.is_closed:
        client = httpx.AsyncClient(
            timeout=timeout,
            follow_redirects=follow_redirects,
            limits=httpx.Limits(max_connections=100, max_keepalive_connections=20),
        )
        _clients[key] = client
    return client


_ORIGINAL_ASYNC_CLIENT = httpx.AsyncClient


@asynccontextmanager
async def shared_client(
    timeout: float | None = _DEFAULT_TIMEOUT, *, follow_redirects: bool = False
) -> AsyncIterator[httpx.AsyncClient]:
    if httpx.AsyncClient is not _ORIGINAL_ASYNC_CLIENT:
        async with httpx.AsyncClient(
            timeout=timeout, follow_redirects=follow_redirects
        ) as client:
            yield client
        return
    yield get_shared_client(timeout, follow_redirects=follow_redirects)


async def aclose_all() -> None:
    for client in list(_clients.values()):
        try:
            await client.aclose()
        except Exception:  # noqa: BLE001 — 关闭失败不应阻塞进程退出
            pass
    _clients.clear()
