from __future__ import annotations

import logging
import time
from typing import Any

logger = logging.getLogger(__name__)

DEFAULT_TTL_SECONDS = 300.0

FILE_WRITE_TOOLS: frozenset[str] = frozenset({"write_file", "edit_file", "delete_file"})

_claims: dict[str, tuple[str, float]] = {}


def _prune(now: float) -> None:
    for path in [p for p, (_, exp) in _claims.items() if exp <= now]:
        _claims.pop(path, None)


def claim(path: str, owner: str, *, ttl: float = DEFAULT_TTL_SECONDS) -> tuple[bool, str]:
    path = (path or "").strip()
    owner = (owner or "").strip()
    if not path or not owner:
        return True, ""
    now = time.time()
    _prune(now)
    existing = _claims.get(path)
    if existing is not None and existing[0] != owner:
        return False, existing[0]
    _claims[path] = (owner, now + ttl)
    return True, ""


def release(path: str, owner: str) -> None:
    path = (path or "").strip()
    existing = _claims.get(path)
    if existing is not None and existing[0] == (owner or "").strip():
        _claims.pop(path, None)


def release_all(owner: str) -> int:
    owner = (owner or "").strip()
    if not owner:
        return 0
    mine = [p for p, (o, _) in _claims.items() if o == owner]
    for p in mine:
        _claims.pop(p, None)
    return len(mine)


def path_of(tool_name: str, params: dict[str, Any] | None) -> str:
    if tool_name not in FILE_WRITE_TOOLS or not isinstance(params, dict):
        return ""
    for key in ("path", "file_path", "filepath", "filename", "file", "target"):
        value = params.get(key)
        if isinstance(value, str) and value.strip():
            return value.strip()
    return ""


def reset() -> None:
    _claims.clear()
