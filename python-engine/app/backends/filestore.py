from __future__ import annotations

import base64
import re
from typing import TYPE_CHECKING, Any

if TYPE_CHECKING:
    import httpx

from app.backends.protocol import (
    DeleteResult,
    EditResult,
    FileStat,
    GlobResult,
    GrepMatch,
    GrepResult,
    LsResult,
    ReadBytesResult,
    ReadResult,
    WriteResult,
)


def _glob_to_regex(pattern: str) -> re.Pattern[str]:
    out: list[str] = []
    index = 0
    while index < len(pattern):
        char = pattern[index]
        if pattern.startswith("**/", index):
            out.append("(?:.*/)?")
            index += 3
            continue
        if char == "*":
            out.append("[^/]*")
        elif char == "?":
            out.append("[^/]")
        elif char == "[":
            end = pattern.find("]", index + 1)
            if end == -1:
                out.append(re.escape(char))
            else:
                out.append(pattern[index : end + 1])
                index = end + 1
                continue
        else:
            out.append(re.escape(char))
        index += 1
    return re.compile("^" + "".join(out) + "$")


class FileStoreBackend:

    def __init__(
        self,
        base_url: str,
        internal_token: str,
        *,
        timeout: float = 30.0,
    ) -> None:
        self._base_url = base_url.rstrip("/")
        self._token = internal_token
        self._timeout = timeout


    def _http_client(self) -> httpx.AsyncClient:
        import httpx

        client = getattr(self, "_client", None)
        if client is None or client.is_closed:
            headers = {"X-Internal-Token": self._token} if self._token else {}
            client = httpx.AsyncClient(
                base_url=self._base_url, timeout=self._timeout, headers=headers
            )
            self._client = client
        return client

    async def _call(
        self, method: str, path: str, *, params: dict[str, str] | None = None,
        body: dict[str, Any] | None = None,
    ) -> tuple[int, dict[str, Any]]:
        if not self._base_url:
            return 503, {"error": "file store backend not configured"}

        client = self._http_client()
        resp = await client.request(method, path, params=params, json=body)
        try:
            payload = resp.json()
        except ValueError:
            payload = {"error": resp.text[:200]}
        return resp.status_code, payload


    @staticmethod
    def _identity() -> tuple[str, str]:
        from app.tools.context import get_tenant_id, get_user_id

        return get_tenant_id() or "default", get_user_id() or "anonymous"

    async def _list_entries(self, prefix: str = "") -> list[dict[str, Any]]:
        tenant, user = self._identity()
        status, payload = await self._call(
            "GET",
            "/v1/internal/storage/list",
            params={"tenant_id": tenant, "user_id": user, "prefix": prefix},
        )
        if status != 200:
            return []
        files = payload.get("files")
        return [f for f in files if isinstance(f, dict)] if isinstance(files, list) else []


    async def read(self, path: str, *, offset: int = 0, limit: int = 200) -> ReadResult:
        tenant, user = self._identity()
        status, payload = await self._call(
            "GET",
            "/v1/internal/storage/read",
            params={"tenant_id": tenant, "user_id": user, "path": path},
        )
        if status == 404:
            return ReadResult(path=path, error=f"file not found: {path}")
        if status != 200:
            return ReadResult(
                path=path, error=str(payload.get("error") or f"read failed ({status})")
            )

        text = self._decode(payload)
        lines = text.splitlines()
        if limit <= 0:
            return ReadResult(
                path=path, content=text, total_lines=len(lines), offset=0, limit=0
            )
        page = lines[offset : offset + limit]
        return ReadResult(
            path=path,
            content="\n".join(page),
            total_lines=len(lines),
            offset=offset,
            limit=limit,
            truncated=(offset + limit) < len(lines),
        )

    async def read_bytes(self, path: str) -> ReadBytesResult:
        tenant, user = self._identity()
        status, payload = await self._call(
            "GET",
            "/v1/internal/storage/read",
            params={"tenant_id": tenant, "user_id": user, "path": path},
        )
        if status == 404:
            return ReadBytesResult(path=path, error=f"file not found: {path}")
        if status != 200:
            return ReadBytesResult(
                path=path, error=str(payload.get("error") or f"read failed ({status})")
            )
        if payload.get("encoding") == "base64":
            try:
                return ReadBytesResult(
                    path=path,
                    data=base64.b64decode(str(payload.get("content", ""))),
                )
            except (ValueError, TypeError) as exc:
                return ReadBytesResult(path=path, error=f"invalid base64 payload: {exc}")
        return ReadBytesResult(path=path, data=str(payload.get("content", "")).encode("utf-8"))

    async def stat(self, path: str) -> FileStat | None:
        target = path.strip("/")
        for entry in await self._list_entries(prefix=target):
            if str(entry.get("path", "")).strip("/") == target:
                return FileStat(
                    path=path,
                    size=int(entry.get("size") or 0),
                    is_file=not bool(entry.get("is_dir")),
                )
        return None

    async def write(self, path: str, content: str) -> WriteResult:
        tenant, user = self._identity()
        status, payload = await self._call(
            "POST",
            "/v1/internal/storage/write",
            body={"tenant_id": tenant, "user_id": user, "path": path, "content": content},
        )
        if status != 200:
            return WriteResult(
                path=path, error=str(payload.get("error") or f"write failed ({status})")
            )
        return WriteResult(path=path, bytes_written=len(content.encode("utf-8")))

    async def edit(self, path: str, old: str, new: str) -> EditResult:
        current = await self.read(path, limit=0)
        if current.error:
            return EditResult(path=path, error=current.error)
        occurrences = current.content.count(old)
        if occurrences == 0:
            return EditResult(path=path, error="old text not found")
        written = await self.write(path, current.content.replace(old, new))
        if written.error:
            return EditResult(path=path, error=written.error)
        return EditResult(path=path, occurrences=occurrences)

    async def delete(self, path: str) -> DeleteResult:
        tenant, user = self._identity()
        status, payload = await self._call(
            "POST",
            "/v1/internal/storage/delete",
            body={"tenant_id": tenant, "user_id": user, "path": path},
        )
        if status != 200:
            return DeleteResult(
                path=path, error=str(payload.get("error") or f"delete failed ({status})")
            )
        return DeleteResult(path=path, deleted=bool(payload.get("deleted", True)))

    async def ls(self, path: str = ".") -> LsResult:
        prefix = "" if path in (".", "./", "") else path.strip("/")
        entries = await self._list_entries(prefix=prefix)
        return LsResult(entries=sorted(str(e.get("path", "")) for e in entries))

    async def glob(self, pattern: str, *, path: str = ".") -> GlobResult:
        prefix = "" if path in (".", "./", "") else path.strip("/")
        entries = await self._list_entries(prefix=prefix)
        regex = _glob_to_regex(pattern)
        paths = [
            str(e.get("path", ""))
            for e in entries
            if not e.get("is_dir") and regex.match(str(e.get("path", "")))
        ]
        return GlobResult(paths=sorted(paths))

    async def grep(
        self, pattern: str, *, path: str = ".", max_results: int = 100
    ) -> GrepResult:
        try:
            regex = re.compile(pattern)
        except re.error as exc:
            return GrepResult(error=f"invalid pattern: {exc}")

        prefix = "" if path in (".", "./", "") else path.strip("/")
        matches: list[GrepMatch] = []
        truncated = False
        for entry in await self._list_entries(prefix=prefix):
            if entry.get("is_dir"):
                continue
            rel = str(entry.get("path", ""))
            read = await self.read(rel, limit=0)
            if read.error:
                continue
            for number, line in enumerate(read.content.splitlines(), start=1):
                if regex.search(line):
                    if len(matches) >= max_results:
                        truncated = True
                        break
                    matches.append(GrepMatch(path=rel, line_number=number, line=line))
            if truncated:
                break
        return GrepResult(
            matches=matches, truncated=truncated, reason="budget" if truncated else None
        )

    def supports_execution(self) -> bool:
        return False


    @staticmethod
    def _decode(payload: dict[str, Any]) -> str:
        if payload.get("encoding") == "base64":
            try:
                return base64.b64decode(str(payload.get("content", ""))).decode(
                    "utf-8", errors="replace"
                )
            except (ValueError, TypeError):
                return ""
        return str(payload.get("content", ""))


def build_filestore_backend_from_settings() -> FileStoreBackend | None:
    from app.config import settings

    if (getattr(settings, "backend_kind", "") or "local") != "filestore":
        return None
    base_url = getattr(settings, "gateway_internal_url", "") or ""
    if not base_url:
        return None
    return FileStoreBackend(base_url, getattr(settings, "internal_token", "") or "")
