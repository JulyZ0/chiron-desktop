from __future__ import annotations

import asyncio
import logging
import os
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from typing import Any

logger = logging.getLogger(__name__)

FILE_MUTATION_TOOLS: frozenset[str] = frozenset({"write_file", "edit_file", "delete_file"})

_PATH_KEYS = ("path", "file_path", "filepath", "filename", "file", "target")


class _Entry:

    __slots__ = ("lock", "users")

    def __init__(self) -> None:
        self.lock = asyncio.Lock()
        self.users = 0


_entries: dict[str, _Entry] = {}


def mutation_key(tool_name: str, params: dict[str, Any] | None) -> str:
    if tool_name not in FILE_MUTATION_TOOLS or not isinstance(params, dict):
        return ""
    raw = ""
    for key in _PATH_KEYS:
        value = params.get(key)
        if isinstance(value, str) and value.strip():
            raw = value.strip()
            break
    if not raw:
        return ""
    try:
        from app.tools.sandbox import safe_join

        target = safe_join(raw)
    except (ValueError, OSError):
        return ""
    return os.path.normcase(str(target))


@asynccontextmanager
async def serialized(
    tool_name: str, params: dict[str, Any] | None
) -> AsyncIterator[None]:
    key = mutation_key(tool_name, params)
    if not key:
        yield
        return

    entry = _entries.get(key)
    if entry is None:
        entry = _entries[key] = _Entry()
    entry.users += 1
    try:
        async with entry.lock:
            yield
    finally:
        entry.users -= 1
        if entry.users <= 0 and _entries.get(key) is entry:
            _entries.pop(key, None)


def pending(path: str) -> int:
    entry = _entries.get(os.path.normcase(str(path)))
    return 0 if entry is None else entry.users


def reset() -> None:
    _entries.clear()
