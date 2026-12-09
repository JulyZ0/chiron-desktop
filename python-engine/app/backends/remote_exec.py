from __future__ import annotations

import asyncio
import logging
from collections.abc import Sequence

import httpx

from app.backends.protocol import (
    EditResult,
    ExecuteResult,
    ExecutingBackendProtocol,
    FileStat,
    GlobResult,
    GrepResult,
    LsResult,
    ReadBytesResult,
    ReadResult,
    WriteResult,
)
from app.http_client import shared_client
from app.tools.context import get_session_id, get_tenant_id, get_user_id

logger = logging.getLogger(__name__)

SERVICE_RUN_PATH = "/v1/internal/exec/run"
SERVICE_HEALTH_PATH = "/v1/internal/exec/health"

DEFAULT_SERVICE_TIMEOUT_SECONDS = 60.0


class RemoteExecBackend:

    def __init__(
        self,
        inner: ExecutingBackendProtocol,
        *,
        url: str = "",
        token: str = "",
        tenants: Sequence[str] = (),
        timeout: float = DEFAULT_SERVICE_TIMEOUT_SECONDS,
        max_concurrency: int = 0,
    ) -> None:
        self._inner = inner
        self._url = (url or "").strip().rstrip("/")
        self._token = token or ""
        self._tenants = frozenset(t.strip() for t in tenants if t and t.strip())
        self._timeout = float(timeout)
        self._semaphore = (
            asyncio.Semaphore(max_concurrency) if max_concurrency > 0 else None
        )


    def should_use_service(self, *, tenant: str | None = None) -> bool:
        if not self._url:
            return False
        if not self._tenants or "*" in self._tenants:
            return True
        who = (tenant if tenant is not None else get_tenant_id()) or ""
        return bool(who) and who in self._tenants


    async def execute(self, command: str, *, timeout: float | None = None) -> ExecuteResult:
        if not self.should_use_service():
            return await self._inner.execute(command, timeout=timeout)
        return await self._call_service(command, timeout=timeout)

    async def _call_service(self, command: str, *, timeout: float | None = None) -> ExecuteResult:
        if self._semaphore is None:
            return await self._call_service_unbounded(command, timeout=timeout)
        async with self._semaphore:
            return await self._call_service_unbounded(command, timeout=timeout)

    async def _call_service_unbounded(
        self, command: str, *, timeout: float | None = None
    ) -> ExecuteResult:
        payload = {
            "command": command,
            "tenant_id": get_tenant_id() or "",
            "user_id": get_user_id() or "",
            "session_id": get_session_id() or "",
        }
        wait = float(timeout) if timeout else self._timeout
        try:
            async with shared_client(timeout=wait) as client:
                resp = await client.post(
                    f"{self._url}{SERVICE_RUN_PATH}",
                    json=payload,
                    headers={"X-Internal-Token": self._token},
                )
        except Exception as exc:  # noqa: BLE001 — 连接类失败一律显式失败
            return self._unavailable(f"{type(exc).__name__}: {exc}")

        if resp.status_code != httpx.codes.OK:
            return self._unavailable(f"HTTP {resp.status_code}: {resp.text[:200]}")

        try:
            data = resp.json()
        except Exception as exc:  # noqa: BLE001
            return self._unavailable(f"invalid response body: {exc}")

        if not isinstance(data, dict):
            return self._unavailable("invalid response shape")

        output = f"{data.get('stdout', '')}{data.get('stderr', '')}"
        exit_code = data.get("exit_code")
        return ExecuteResult(
            output=output,
            exit_code=exit_code if isinstance(exit_code, int) else None,
            truncated=bool(data.get("truncated")),
        )

    @staticmethod
    def _unavailable(detail: str) -> ExecuteResult:
        message = (
            f"sandbox service unavailable ({detail}); "
            "refusing to fall back to in-process execution "
            "(set SANDBOX_BACKEND=local to opt out explicitly)"
        )
        logger.error("remote exec: %s", message)
        return ExecuteResult(output=message, error=message)


    async def read(self, path: str, *, offset: int = 0, limit: int = 200) -> ReadResult:
        return await self._inner.read(path, offset=offset, limit=limit)

    async def read_bytes(self, path: str) -> ReadBytesResult:
        return await self._inner.read_bytes(path)

    async def stat(self, path: str) -> FileStat | None:
        return await self._inner.stat(path)

    async def write(self, path: str, content: str) -> WriteResult:
        return await self._inner.write(path, content)

    async def edit(self, path: str, old: str, new: str) -> EditResult:
        return await self._inner.edit(path, old, new)

    async def ls(self, path: str = ".") -> LsResult:
        return await self._inner.ls(path)

    async def glob(self, pattern: str, *, path: str = ".") -> GlobResult:
        return await self._inner.glob(pattern, path=path)

    async def grep(
        self, pattern: str, *, path: str = ".", max_results: int = 100
    ) -> GrepResult:
        return await self._inner.grep(pattern, path=path, max_results=max_results)

    def supports_execution(self) -> bool:
        return bool(self._inner.supports_execution())


__all__ = [
    "DEFAULT_SERVICE_TIMEOUT_SECONDS",
    "SERVICE_HEALTH_PATH",
    "SERVICE_RUN_PATH",
    "RemoteExecBackend",
]
