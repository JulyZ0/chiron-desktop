from __future__ import annotations

import logging
from typing import Any

import httpx

from app.config import settings

logger = logging.getLogger(__name__)


class GatewayClientError(Exception):
    pass


class DBClientError(GatewayClientError):
    pass


class RedisClientError(GatewayClientError):
    pass


class _BaseGatewayClient:

    _error_cls: type[GatewayClientError] = GatewayClientError
    _health_path: str = ""

    def __init__(self, base_url: str | None = None, internal_token: str | None = None):
        self.base_url = (base_url or settings.gateway_internal_url).rstrip("/")
        self.internal_token = internal_token or settings.internal_token
        self._client: httpx.AsyncClient | None = None

    async def _get_client(self) -> httpx.AsyncClient:
        if self._client is None:
            self._client = httpx.AsyncClient(timeout=settings.http_timeout_default)
        return self._client

    async def close(self) -> None:
        if self._client:
            await self._client.aclose()
            self._client = None

    async def _request(
        self, method: str, path: str, data: dict[str, Any] | None = None
    ) -> dict[str, Any]:
        client = await self._get_client()
        headers = {"X-Internal-Token": self.internal_token}
        url = f"{self.base_url}{path}"

        try:
            if method == "GET":
                resp = await client.get(url, headers=headers)
            else:
                resp = await client.post(url, headers=headers, json=data)

            resp.raise_for_status()
            result = resp.json()
            if not result.get("success"):
                raise self._error_cls(result.get("error", "unknown error"))
            payload: dict[str, Any] = result.get("data", {})
            return payload
        except httpx.HTTPStatusError as e:
            logger.error(f"HTTP error {e.response.status_code}: {e.response.text}")
            raise self._error_cls(f"HTTP {e.response.status_code}") from e
        except self._error_cls:
            raise
        except Exception as e:
            logger.error(f"Request failed: {e}")
            raise self._error_cls(str(e)) from e

    async def health_check(self) -> dict[str, Any]:
        return await self._request("GET", self._health_path)

    async def ping(self) -> bool:
        try:
            result = await self.health_check()
            available: bool = result.get("available", False)
            ping_ok: bool = result.get("ping_ok", False)
            return available and ping_ok
        except Exception:
            return False


def _rows_of(result: dict[str, Any]) -> list[dict[str, Any]]:
    rows = result.get("rows")
    return rows if isinstance(rows, list) else []


class UnifiedDBClient(_BaseGatewayClient):

    _error_cls = DBClientError
    _health_path = "/v1/internal/db/health"

    async def fetch_one(self, sql: str, args: list[Any] | None = None) -> dict[str, Any] | None:
        data = {"sql": sql, "args": args or []}
        result = await self._request("POST", "/v1/internal/db/query", data)
        rows = _rows_of(result)
        return rows[0] if rows else None

    async def fetch_all(self, sql: str, args: list[Any] | None = None) -> list[dict[str, Any]]:
        data = {"sql": sql, "args": args or []}
        result = await self._request("POST", "/v1/internal/db/query", data)
        return _rows_of(result)

    async def execute(self, sql: str, args: list[Any] | None = None) -> int:
        data = {"sql": sql, "args": args or []}
        result = await self._request("POST", "/v1/internal/db/execute", data)
        affected: int = result.get("rows_affected", 0)
        return affected

    async def batch_execute(self, queries: list[str]) -> bool:
        data = {"queries": queries}
        result = await self._request("POST", "/v1/internal/db/batch-execute", data)
        ok: bool = result.get("success", False)
        return ok


class UnifiedRedisClient(_BaseGatewayClient):

    _error_cls = RedisClientError
    _health_path = "/v1/internal/redis/health"

    async def get(self, key: str) -> str | None:
        data = {"key": key}
        result = await self._request("POST", "/v1/internal/redis/get", data)
        value: str | None = result.get("value")
        return value

    async def set(self, key: str, value: Any, ttl: int | None = None) -> bool:
        data = {"key": key, "value": value}
        if ttl is not None:
            data["ttl"] = ttl
        result = await self._request("POST", "/v1/internal/redis/set", data)
        ok: bool = result.get("success", False)
        return ok

    async def delete(self, *keys: str) -> bool:
        data = {"keys": list(keys)}
        result = await self._request("POST", "/v1/internal/redis/del", data)
        ok: bool = result.get("success", False)
        return ok


_db_client: UnifiedDBClient | None = None
_redis_client: UnifiedRedisClient | None = None


def get_db_client() -> UnifiedDBClient:
    global _db_client
    if _db_client is None:
        _db_client = UnifiedDBClient()
    return _db_client


def get_redis_client() -> UnifiedRedisClient:
    global _redis_client
    if _redis_client is None:
        _redis_client = UnifiedRedisClient()
    return _redis_client


async def close_clients() -> None:
    global _db_client, _redis_client
    if _db_client:
        await _db_client.close()
        _db_client = None
    if _redis_client:
        await _redis_client.close()
        _redis_client = None
