from __future__ import annotations

from typing import Any
from urllib.parse import parse_qsl, urlsplit, urlunsplit

SENSITIVE_ENV_MARKERS: tuple[str, ...] = (
    "token", "secret", "password", "passwd", "api_key", "apikey", "access_key",
    "private_key", "credential", "auth",
)

SENSITIVE_QUERY_KEYS: frozenset[str] = frozenset({
    "token", "access_token", "api_key", "apikey", "key", "secret", "password", "sig", "signature",
})

SENSITIVE_FLAGS: frozenset[str] = frozenset({
    "--token", "--api-key", "--apikey", "--key", "--secret", "--password", "--auth",
})

PLACEHOLDER = "[redacted]"

MIN_SECRET_LEN = 6


def _is_sensitive_env_name(name: str) -> bool:
    lowered = (name or "").lower()
    return any(marker in lowered for marker in SENSITIVE_ENV_MARKERS)


def collect_secrets(server: Any) -> list[str]:
    found: list[str] = []

    env = getattr(server, "env", None)
    if isinstance(env, dict):
        for key, value in env.items():
            if isinstance(value, str) and value and _is_sensitive_env_name(str(key)):
                found.append(value)

    url = getattr(server, "url", "") or ""
    if url:
        try:
            parts = urlsplit(url)
        except ValueError:
            parts = None
        if parts is not None:
            if parts.password:
                found.append(parts.password)
            if parts.username:
                found.append(parts.username)
            for qkey, qval in parse_qsl(parts.query, keep_blank_values=False):
                if qkey.lower() in SENSITIVE_QUERY_KEYS and qval:
                    found.append(qval)

    args = getattr(server, "args", None)
    if isinstance(args, (list, tuple)):
        for i, item in enumerate(args):
            if not isinstance(item, str):
                continue
            for flag in SENSITIVE_FLAGS:
                prefix = f"{flag}="
                if item.lower().startswith(prefix):
                    value = item[len(prefix):]
                    if value:
                        found.append(value)
            if item.lower() in SENSITIVE_FLAGS and i + 1 < len(args):
                nxt = args[i + 1]
                if isinstance(nxt, str) and nxt:
                    found.append(nxt)

    out: list[str] = []
    for value in found:
        value = value.strip()
        if len(value) >= MIN_SECRET_LEN and value not in out:
            out.append(value)
    out.sort(key=len, reverse=True)
    return out


def redact(text: str, secrets: list[str]) -> str:
    if not text or not secrets:
        return text
    out = text
    for secret in secrets:
        if secret and secret in out:
            out = out.replace(secret, PLACEHOLDER)
    return out


def safe_label(server: Any) -> str:
    name = str(getattr(server, "name", "") or "<unnamed>")
    url = str(getattr(server, "url", "") or "")
    if not url:
        return name
    try:
        parts = urlsplit(url)
    except ValueError:
        return name
    netloc = parts.hostname or ""
    if parts.port:
        netloc = f"{netloc}:{parts.port}"
    return f"{name} ({urlunsplit((parts.scheme, netloc, parts.path, '', ''))})"


def project_stdio_env(server: Any, base_env: dict[str, str]) -> dict[str, str]:
    env = dict(base_env or {})
    declared = getattr(server, "env", None)
    if isinstance(declared, dict):
        for key, value in declared.items():
            if isinstance(key, str) and isinstance(value, str):
                env[key] = value
    return env



_REGISTERED: set[str] = set()


def register_secrets(values: Any) -> int:
    added = 0
    if values is None:
        return 0
    if isinstance(values, str):
        values = [values]
    if not isinstance(values, (list, tuple, set, frozenset)):
        return 0
    for value in values:
        if not isinstance(value, str):
            continue
        value = value.strip()
        if len(value) < MIN_SECRET_LEN:
            continue
        if value not in _REGISTERED:
            _REGISTERED.add(value)
            added += 1
    return added


def registered_secrets() -> list[str]:
    return sorted(_REGISTERED, key=len, reverse=True)


def reset_registered_secrets() -> None:
    _REGISTERED.clear()
