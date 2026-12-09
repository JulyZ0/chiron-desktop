from __future__ import annotations

from app.backends.protocol import (
    AppendingBackendProtocol,
    BackendProtocol,
    DeleteResult,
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


def _normalize_mount(mount: str) -> str:
    trimmed = mount.strip().strip("/")
    return "/" if not trimmed else f"/{trimmed}/"


class CompositeBackend:

    def __init__(
        self,
        default: BackendProtocol,
        routes: dict[str, BackendProtocol] | None = None,
    ) -> None:
        self._default = default
        normalized = {_normalize_mount(k): v for k, v in (routes or {}).items()}
        self._ordered: list[tuple[str, BackendProtocol]] = sorted(
            normalized.items(), key=lambda item: -len(item[0])
        )

    @property
    def mounts(self) -> list[str]:
        return [mount for mount, _ in self._ordered]

    def _resolve(self, path: str) -> tuple[BackendProtocol, str]:
        normalized = path if path.startswith("/") else f"/{path}"
        for mount, backend in self._ordered:
            if normalized.startswith(mount):
                return backend, normalized[len(mount) :]
        return self._default, path

    async def read(self, path: str, *, offset: int = 0, limit: int = 200) -> ReadResult:
        backend, inner = self._resolve(path)
        return await backend.read(inner, offset=offset, limit=limit)

    async def read_bytes(self, path: str) -> ReadBytesResult:
        backend, inner = self._resolve(path)
        return await backend.read_bytes(inner)

    async def stat(self, path: str) -> FileStat | None:
        backend, inner = self._resolve(path)
        return await backend.stat(inner)

    async def write(self, path: str, content: str) -> WriteResult:
        backend, inner = self._resolve(path)
        return await backend.write(inner, content)

    async def append(self, path: str, content: str) -> WriteResult:
        backend, inner = self._resolve(path)
        if isinstance(backend, AppendingBackendProtocol):
            return await backend.append(inner, content)
        existing = await backend.read(inner, limit=0)
        if existing.error:
            return WriteResult(path=inner, error=existing.error)
        return await backend.write(inner, existing.content + content)

    async def edit(self, path: str, old: str, new: str) -> EditResult:
        backend, inner = self._resolve(path)
        return await backend.edit(inner, old, new)

    async def delete(self, path: str) -> DeleteResult:
        backend, inner = self._resolve(path)
        return await backend.delete(inner)

    async def ls(self, path: str = ".") -> LsResult:
        backend, inner = self._resolve(path)
        return await backend.ls(inner)

    async def glob(self, pattern: str, *, path: str = ".") -> GlobResult:
        backend, inner = self._resolve(path)
        return await backend.glob(pattern, path=inner)

    async def grep(
        self, pattern: str, *, path: str = ".", max_results: int = 100
    ) -> GrepResult:
        backend, inner = self._resolve(path)
        return await backend.grep(pattern, path=inner, max_results=max_results)

    def supports_execution(self) -> bool:
        return self._default.supports_execution()

    async def execute(self, command: str, *, timeout: float | None = None) -> ExecuteResult:
        if not self._default.supports_execution():
            return ExecuteResult(
                error="default backend does not support execution",
                exit_code=None,
            )
        if not isinstance(self._default, ExecutingBackendProtocol):
            return ExecuteResult(
                error="default backend claims execution support but lacks execute()",
                exit_code=None,
            )
        return await self._default.execute(command, timeout=timeout)
