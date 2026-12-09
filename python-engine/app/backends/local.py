from __future__ import annotations

import asyncio
import os
import re
import tempfile
import threading
from pathlib import Path

from app.backends.protocol import (
    DeleteResult,
    EditResult,
    ExecuteResult,
    FileStat,
    GlobResult,
    GrepMatch,
    GrepResult,
    LsResult,
    ReadBytesResult,
    ReadResult,
    WriteResult,
)
from app.tools.sandbox import safe_join

_INTERNAL_DIR = ".chiron"


def _is_internal(base: Path, candidate: Path) -> bool:
    try:
        parts = candidate.relative_to(base).parts
    except ValueError:
        return False
    return bool(parts) and parts[0] == _INTERNAL_DIR


def _atomic_write_bytes(target: Path, data: bytes) -> None:
    fd, tmp_name = tempfile.mkstemp(
        prefix=f".{target.name}.", suffix=".tmp", dir=str(target.parent)
    )
    try:
        with os.fdopen(fd, "wb") as handle:
            handle.write(data)
            handle.flush()
            os.fsync(handle.fileno())
        os.replace(tmp_name, target)
    except BaseException:
        try:
            os.unlink(tmp_name)
        except OSError:
            pass
        raise


def _append_bytes(target: Path, data: bytes) -> None:
    with open(target, "ab") as handle:
        handle.write(data)



def _grep_sync(base: Path, regex: re.Pattern[str], max_results: int) -> GrepResult:
    candidates = sorted(base.rglob("*")) if base.is_dir() else [base]
    matches: list[GrepMatch] = []
    truncated = False
    for file in candidates:
        if not file.is_file() or _is_internal(base, file):
            continue
        try:
            with open(file, encoding="utf-8", errors="replace") as handle:
                for number, raw in enumerate(handle, start=1):
                    if "\x00" in raw:
                        break
                    line = raw.rstrip("\n").rstrip("\r")
                    if not regex.search(line):
                        continue
                    if len(matches) >= max_results:
                        truncated = True
                        break
                    matches.append(
                        GrepMatch(path=str(file), line_number=number, line=line)
                    )
        except OSError:
            continue
        if truncated:
            break
    return GrepResult(
        matches=matches, truncated=truncated, reason="budget" if truncated else None
    )


_BINARY_PEEK = 8 * 1024
_UTF16_BOMS = (b"\xff\xfe", b"\xfe\xff")


def _looks_binary(target: Path) -> bool:
    try:
        with open(target, "rb") as handle:
            head = handle.read(_BINARY_PEEK)
    except OSError:
        return False
    if head.startswith(_UTF16_BOMS):
        return False
    return b"\x00" in head


_TOTAL_CACHE: dict[str, tuple[int, int, int]] = {}
_TOTAL_CACHE_LOCK = threading.Lock()
_TOTAL_CACHE_MAX = 256


def _stamp(target: Path) -> tuple[int, int] | None:
    try:
        info = target.stat()
    except OSError:
        return None
    return info.st_mtime_ns, info.st_size


def _cached_total(target: Path, stamp: tuple[int, int] | None) -> int | None:
    if stamp is None:
        return None
    with _TOTAL_CACHE_LOCK:
        hit = _TOTAL_CACHE.get(str(target))
    if hit is None:
        return None
    mtime_ns, size, total = hit
    if (mtime_ns, size) != stamp:
        return None
    return total


def _remember_total(target: Path, stamp: tuple[int, int], total: int) -> None:
    with _TOTAL_CACHE_LOCK:
        if len(_TOTAL_CACHE) >= _TOTAL_CACHE_MAX:
            _TOTAL_CACHE.clear()
        _TOTAL_CACHE[str(target)] = (stamp[0], stamp[1], total)


def _read_window(target: Path, offset: int, limit: int) -> tuple[list[str], int]:
    page: list[str] = []
    total = 0
    before = _stamp(target)
    known = _cached_total(target, before)
    stop_at = offset + limit if known is not None else None
    with open(target, encoding="utf-8", errors="replace") as handle:
        for raw in handle:
            total += 1
            if total <= offset:
                continue
            if len(page) < limit:
                page.append(raw.rstrip("\n").rstrip("\r"))
            if stop_at is not None and total >= stop_at:
                break
    if known is not None and stop_at is not None and total >= stop_at:
        return page, known
    if before is not None and _stamp(target) == before:
        _remember_total(target, before, total)
    return page, total



def _shadow_read_roots() -> tuple[Path, Path | None]:
    from app.shadow import read_through

    try:
        root = safe_join(".")
    except Exception:  # noqa: BLE001 — 没有工作区时按"无兜底"处理
        return Path("."), None
    return read_through.read_roots(root)


def _read_target(path: Path) -> Path:
    root, fallback = _shadow_read_roots()
    if fallback is None:
        return path
    from app.shadow import read_through

    return read_through.resolve_read(path, worktree_root=root, fallback=fallback)


def _mirror_path(path: Path, root: Path, fallback: Path) -> Path | None:
    try:
        rel = path.resolve().relative_to(root.resolve())
    except (OSError, ValueError):
        return None
    return fallback / rel


class LocalWorkspaceBackend:

    async def read(self, path: str, *, offset: int = 0, limit: int = 200) -> ReadResult:
        target = _read_target(safe_join(path))
        if not await asyncio.to_thread(target.exists):
            return ReadResult(path=str(target), error=f"file not found: {path}")

        if limit <= 0:
            text = await asyncio.to_thread(target.read_text, encoding="utf-8", errors="replace")
            return ReadResult(
                path=str(target),
                content=text,
                total_lines=len(text.splitlines()),
                offset=0,
                limit=0,
                truncated=False,
            )

        if await asyncio.to_thread(_looks_binary, target):
            return ReadResult(
                path=str(target),
                error=(
                    f"{path} looks like a binary file (NUL byte in its first "
                    f"{_BINARY_PEEK} bytes); read_file reads text"
                ),
            )
        page, total_lines = await asyncio.to_thread(_read_window, target, offset, limit)
        truncated = (offset + len(page)) < total_lines
        return ReadResult(
            path=str(target),
            content="\n".join(page),
            total_lines=total_lines,
            offset=offset,
            limit=limit,
            truncated=truncated,
        )

    async def read_bytes(self, path: str) -> ReadBytesResult:
        target = _read_target(safe_join(path))
        if not await asyncio.to_thread(target.exists):
            return ReadBytesResult(path=str(target), error=f"file not found: {path}")
        try:
            data = await asyncio.to_thread(target.read_bytes)
            return ReadBytesResult(path=str(target), data=data)
        except OSError as exc:
            return ReadBytesResult(path=str(target), error=str(exc))

    async def stat(self, path: str) -> FileStat | None:
        target = _read_target(safe_join(path))
        try:
            info = await asyncio.to_thread(target.stat)
            is_file = await asyncio.to_thread(target.is_file)
        except OSError:
            return None
        return FileStat(
            path=str(target), size=info.st_size, is_file=is_file, mtime=float(info.st_mtime)
        )

    async def write(self, path: str, content: str) -> WriteResult:
        target = safe_join(path)
        data = content.encode("utf-8")
        await asyncio.to_thread(target.parent.mkdir, parents=True, exist_ok=True)
        await asyncio.to_thread(_atomic_write_bytes, target, data)
        return WriteResult(path=str(target), bytes_written=len(data))

    async def append(self, path: str, content: str) -> WriteResult:
        target = safe_join(path)
        data = content.encode("utf-8")
        await asyncio.to_thread(target.parent.mkdir, parents=True, exist_ok=True)
        await asyncio.to_thread(_append_bytes, target, data)
        return WriteResult(path=str(target), bytes_written=len(data))

    async def edit(self, path: str, old: str, new: str) -> EditResult:
        target = safe_join(path)
        if not await asyncio.to_thread(target.exists):
            return EditResult(path=str(target), error=f"file not found: {path}")
        text = await asyncio.to_thread(
            target.read_text, encoding="utf-8", errors="replace"
        )
        occurrences = text.count(old)
        if occurrences == 0:
            return EditResult(path=str(target), error="old text not found")
        await asyncio.to_thread(
            _atomic_write_bytes, target, text.replace(old, new).encode("utf-8")
        )
        return EditResult(path=str(target), occurrences=occurrences)

    async def delete(self, path: str) -> DeleteResult:
        target = safe_join(path)
        if not await asyncio.to_thread(target.exists):
            return DeleteResult(path=str(target), deleted=False)
        if await asyncio.to_thread(target.is_dir):
            return DeleteResult(
                path=str(target),
                error="path is a directory; delete_file only removes files",
            )
        try:
            await asyncio.to_thread(target.unlink)
        except OSError as exc:
            return DeleteResult(path=str(target), error=str(exc))
        return DeleteResult(path=str(target), deleted=True)

    async def ls(self, path: str = ".") -> LsResult:
        target = safe_join(path)
        root, fallback = _shadow_read_roots()
        mirror = _mirror_path(target, root, fallback) if fallback is not None else None
        if not await asyncio.to_thread(target.exists) and (
            mirror is None or not await asyncio.to_thread(mirror.exists)
        ):
            return LsResult(error=f"path not found: {path}")
        if await asyncio.to_thread(target.is_file):
            return LsResult(entries=[str(target)])
        if mirror is not None and await asyncio.to_thread(mirror.is_file):
            return LsResult(entries=[str(mirror)])

        def _list() -> list[str]:
            seen: set[str] = set()
            for base in (target, mirror):
                if base is None or not base.is_dir():
                    continue
                for entry in base.iterdir():
                    seen.add(str(entry))
            return sorted(seen)

        entries = await asyncio.to_thread(_list)
        return LsResult(entries=entries)

    async def glob(self, pattern: str, *, path: str = ".") -> GlobResult:
        base = safe_join(path)
        root, fallback = _shadow_read_roots()
        mirror = _mirror_path(base, root, fallback) if fallback is not None else None

        def _collect() -> list[str]:
            found: set[str] = set()
            for candidate in (base, mirror):
                if candidate is None or not candidate.exists():
                    continue
                found.update(str(p) for p in candidate.glob(pattern))
            return sorted(found)

        paths = await asyncio.to_thread(_collect)
        return GlobResult(paths=paths)

    async def grep(
        self, pattern: str, *, path: str = ".", max_results: int = 100
    ) -> GrepResult:
        base = safe_join(path)
        try:
            regex = re.compile(pattern)
        except re.error as exc:
            return GrepResult(error=f"invalid pattern: {exc}")

        root, fallback = _shadow_read_roots()
        mirror = _mirror_path(base, root, fallback) if fallback is not None else None
        if mirror is None:
            return await asyncio.to_thread(_grep_sync, base, regex, max_results)

        def _grep_both() -> GrepResult:
            primary = _grep_sync(base, regex, max_results) if base.exists() else GrepResult()
            secondary = _grep_sync(mirror, regex, max_results)
            merged = list(primary.matches)
            seen = {match.path for match in primary.matches}
            for match in secondary.matches:
                if match.path in seen:
                    continue
                merged.append(match)
                if len(merged) >= max_results:
                    return GrepResult(matches=merged, truncated=True, reason="budget")
            return GrepResult(
                matches=merged,
                truncated=primary.truncated,
                reason=primary.reason,
            )

        return await asyncio.to_thread(_grep_both)

    def supports_execution(self) -> bool:
        return True

    async def execute(self, command: str, *, timeout: float | None = None) -> ExecuteResult:
        from app.tools.sandbox import run_in_sandbox

        result = await run_in_sandbox(command, timeout=int(timeout) if timeout else 120)
        if "error" in result:
            return ExecuteResult(output=str(result["error"]), error=str(result["error"]))
        output = f"{result.get('stdout', '')}{result.get('stderr', '')}"
        exit_code = result.get("exit_code")
        return ExecuteResult(
            output=output,
            exit_code=exit_code if isinstance(exit_code, int) else None,
            truncated=bool(result.get("truncated")),
        )
