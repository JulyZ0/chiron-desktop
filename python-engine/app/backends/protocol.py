from __future__ import annotations

from dataclasses import dataclass, field
from typing import Protocol, runtime_checkable


@dataclass(frozen=True)
class ReadResult:

    path: str
    content: str = ""
    total_lines: int = 0
    offset: int = 0
    limit: int = 0
    truncated: bool = False
    error: str | None = None


@dataclass(frozen=True)
class ReadBytesResult:

    path: str
    data: bytes = b""
    error: str | None = None


@dataclass(frozen=True)
class FileStat:

    path: str
    size: int = 0
    is_file: bool = True
    mtime: float = 0.0


@dataclass(frozen=True)
class WriteResult:

    path: str
    bytes_written: int = 0
    error: str | None = None


@dataclass(frozen=True)
class EditResult:

    path: str
    occurrences: int = 0
    error: str | None = None


@dataclass(frozen=True)
class DeleteResult:

    path: str
    deleted: bool = False
    error: str | None = None


@dataclass(frozen=True)
class LsResult:

    entries: list[str] = field(default_factory=list)
    error: str | None = None


@dataclass(frozen=True)
class GlobResult:

    paths: list[str] = field(default_factory=list)
    truncated: bool = False
    reason: str | None = None
    error: str | None = None


@dataclass(frozen=True)
class GrepMatch:

    path: str
    line_number: int
    line: str


@dataclass(frozen=True)
class GrepResult:

    matches: list[GrepMatch] = field(default_factory=list)
    truncated: bool = False
    reason: str | None = None
    error: str | None = None


@dataclass(frozen=True)
class ExecuteResult:

    output: str = ""
    exit_code: int | None = None
    truncated: bool = False
    error: str | None = None


@runtime_checkable
class BackendProtocol(Protocol):

    async def read(self, path: str, *, offset: int = 0, limit: int = 200) -> ReadResult:
        ...

    async def read_bytes(self, path: str) -> ReadBytesResult:
        ...

    async def stat(self, path: str) -> FileStat | None:
        ...

    async def write(self, path: str, content: str) -> WriteResult: ...

    async def edit(self, path: str, old: str, new: str) -> EditResult: ...

    async def delete(self, path: str) -> DeleteResult: ...

    async def ls(self, path: str = ".") -> LsResult: ...

    async def glob(self, pattern: str, *, path: str = ".") -> GlobResult: ...

    async def grep(
        self, pattern: str, *, path: str = ".", max_results: int = 100
    ) -> GrepResult: ...

    def supports_execution(self) -> bool:
        ...


@runtime_checkable
class ExecutingBackendProtocol(BackendProtocol, Protocol):

    async def execute(self, command: str, *, timeout: float | None = None) -> ExecuteResult: ...


@runtime_checkable
class AppendingBackendProtocol(Protocol):

    async def append(self, path: str, content: str) -> WriteResult: ...
