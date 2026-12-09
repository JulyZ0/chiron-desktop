from __future__ import annotations

from collections.abc import Iterable
from pathlib import Path
from typing import TYPE_CHECKING
from urllib.parse import quote, unquote

if TYPE_CHECKING:  # pragma: no cover - 仅类型检查用
    pass

MASK = "***"

_MIN_SECRET_LEN = 4


def _split_userinfo(dsn: str) -> tuple[str, str, str] | None:
    scheme, sep, rest = dsn.partition("://")
    if not sep or not scheme or not rest:
        return None
    userinfo, at, host = rest.rpartition("@")
    if not at or not userinfo or not host:
        return None
    return scheme, userinfo, host


def password_of(dsn: str) -> str:
    parts = _split_userinfo(dsn)
    if parts is None:
        return ""
    _scheme, userinfo, _host = parts
    _user, colon, password = userinfo.partition(":")
    return password if colon else ""


def redact_dsn(dsn: str | None) -> str:
    if not dsn:
        return "(none)"
    parts = _split_userinfo(dsn)
    if parts is None:
        return "(redacted)"
    scheme, userinfo, host = parts
    user, colon, _password = userinfo.partition(":")
    if not colon:
        return f"{scheme}://{userinfo}@{host}"
    return f"{scheme}://{user}:{MASK}@{host}"


def normalize_dsn(dsn: str) -> str:
    value = (dsn or "").strip()
    if value.startswith("postgres://"):
        value = "postgresql://" + value[len("postgres://") :]
    parts = _split_userinfo(value)
    if parts is None:
        return value
    scheme, userinfo, host = parts
    user, colon, password = userinfo.partition(":")
    if not colon or not password:
        return value
    encoded = quote(unquote(password), safe="")
    return f"{scheme}://{user}:{encoded}@{host}"


def sanitize_text(text: str, *secrets: str) -> str:
    out = text or ""
    for secret in secrets:
        if not secret:
            continue
        variants = {secret, quote(secret, safe=""), unquote(secret), quote(secret)}
        for variant in sorted(
            (item for item in variants if len(item) >= _MIN_SECRET_LEN),
            key=len,
            reverse=True,
        ):
            out = out.replace(variant, MASK)
    return out


def target_line(dsn: str | None, head: str = "", source: str = "") -> str:
    parts = [f"target={redact_dsn(dsn)}", f"head={head or '(unknown)'}"]
    if source:
        parts.append(f"source={source}")
    return "[Alembic] " + " ".join(parts)


def load_env_files(paths: Iterable[Path]) -> Path | None:
    from dotenv import load_dotenv

    for path in paths:
        if path.exists():
            load_dotenv(path, override=False)
            return path
    return None
