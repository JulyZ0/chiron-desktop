from __future__ import annotations

import hashlib
from pathlib import Path

_observed: dict[str, tuple[int, int, str]] = {}


def _tenant_prefix() -> str:
    from app.tools.context import get_tenant_id, get_user_id
    tenant = get_tenant_id() or "default"
    user = get_user_id() or "anonymous"
    return f"{tenant}:{user}:"


def _signature(path: Path) -> tuple[int, int, str]:
    st = path.stat()
    try:
        with open(path, "rb") as f:
            head = f.read(1024)
    except OSError:
        head = b""
    return (st.st_mtime_ns, st.st_size, hashlib.md5(head).hexdigest())


def observe(path: Path) -> None:
    try:
        key = _tenant_prefix() + str(path.resolve())
        _observed[key] = _signature(path)
    except OSError:
        pass


def check_before_write(path: Path) -> str | None:
    key = _tenant_prefix() + str(path.resolve())
    recorded = _observed.get(key)
    if recorded is None:
        if _require_observation() and path.exists():
            return "file exists but was never read — call read_file first (read-before-write is enforced)"
        return None
    if not path.exists():
        return "file was read earlier but no longer exists — re-read before writing"
    if _signature(path) != recorded:
        return "file changed since it was last read — call read_file first to refresh"
    return None


def _require_observation() -> bool:
    from app.config import settings

    return bool(getattr(settings, "fs_require_observation", False))
