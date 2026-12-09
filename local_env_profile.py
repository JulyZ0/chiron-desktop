#!/usr/bin/env python3

from __future__ import annotations

import socket
from pathlib import Path
from urllib.parse import urlsplit, urlunsplit

CONTAINER_ALIASES: dict[str, str] = {
    "postgres": "127.0.0.1",
    "redis": "127.0.0.1",
    "sandbox-lb": "127.0.0.1",
    "sandbox-service": "127.0.0.1",
}

_ADDRESS_KEYS = ("POSTGRES_DSN", "REDIS_URL", "SANDBOX_SERVICE_URL", "REDIS_ADDR", "DATABASE_URL")

_PROBE_TIMEOUT = 1.0

DEFAULT_PROFILE = "local"


def _tcp_reachable(host: str, port: int, timeout: float = _PROBE_TIMEOUT) -> bool:
    if not host or not port:
        return False
    try:
        with socket.create_connection((host, port), timeout=timeout):
            return True
    except OSError:
        return False


def _split_host_port(value: str) -> tuple[str, int | None]:
    if not value:
        return "", None
    if "://" in value:
        try:
            parts = urlsplit(value)
        except ValueError:
            return "", None
        return parts.hostname or "", parts.port
    host, _, port = value.partition(":")
    if not host:
        return "", None
    try:
        return host, int(port) if port else None
    except ValueError:
        return host, None


def _redis_auth_required(host: str, port: int, timeout: float = _PROBE_TIMEOUT) -> bool | None:
    try:
        with socket.create_connection((host, port), timeout=timeout) as sock:
            sock.settimeout(timeout)
            sock.sendall(b"PING\r\n")
            data = sock.recv(256)
    except OSError:
        return None
    if not data:
        return None
    head = data.split(b"\r\n", 1)[0].decode("utf-8", "replace")
    if head.startswith("+PONG"):
        return False
    if head.startswith("-NOAUTH") or head.startswith("-ERR Client sent AUTH"):
        return True
    return None


def _rewrite_host(value: str, new_host: str) -> str:
    if "://" in value:
        parts = urlsplit(value)
        userinfo = ""
        if parts.username:
            userinfo = parts.username
            if parts.password:
                userinfo += f":{parts.password}"
            userinfo += "@"
        netloc = f"{userinfo}{new_host}"
        if parts.port:
            netloc += f":{parts.port}"
        return urlunsplit((parts.scheme, netloc, parts.path, parts.query, parts.fragment))
    _, _, port = value.partition(":")
    return f"{new_host}:{port}" if port else new_host


def load_profile(base_dir: Path, profile: str) -> dict[str, str]:
    if not profile:
        return {}
    if not all(ch.isalnum() or ch in "-_" for ch in profile):
        raise ValueError(f"invalid profile name: {profile!r} (letters, digits, - and _ only)")
    path = base_dir / f".env.{profile}"
    if not path.exists():
        raise FileNotFoundError(f"profile file not found: {path.name}")
    values: dict[str, str] = {}
    for line in path.read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        key, _, value = line.partition("=")
        key = key.strip()
        if key:
            values[key] = value.strip()
    return values


def detect_profile(env: dict[str, str]) -> str:
    for key in ("POSTGRES_DSN", "REDIS_URL", "SANDBOX_SERVICE_URL"):
        value = env.get(key, "") or ""
        host, port = _split_host_port(value)
        if host == "127.0.0.1" or host == "localhost":
            return "local"
        if host and host not in CONTAINER_ALIASES:
            return "external"
        if host and port and _tcp_reachable(host, port):
            return "docker"
    return "local"


def adapt(env: dict[str, str]) -> list[str]:
    notes: list[str] = []

    for key in _ADDRESS_KEYS:
        value = env.get(key, "") or ""
        if not value:
            continue
        host, port = _split_host_port(value)
        if not host or host not in CONTAINER_ALIASES:
            continue
        if port and _tcp_reachable(host, port):
            continue
        local = CONTAINER_ALIASES[host]
        if port and not _tcp_reachable(local, port):
            notes.append(f"{key}: {host}:{port} 不可达，且本机 {local}:{port} 也没有服务在听 —— 未改写")
            continue
        env[key] = _rewrite_host(value, local)
        notes.append(f"{key}: {host} → {local}（容器名在本机不可达）")

    password = env.get("REDIS_PASSWORD", "") or ""
    if password:
        url = env.get("REDIS_URL", "") or ""
        host, port = _split_host_port(url) if url else ("", None)
        if host and port is None:
            port = 6379
        if host:
            needs = _redis_auth_required(host, port or 6379)
            if needs is False:
                env["REDIS_PASSWORD"] = ""
                notes.append("REDIS_PASSWORD: 目标 Redis 未启用认证 → 已清空（否则 AUTH 必被拒）")

    backend = (env.get("SANDBOX_BACKEND", "") or "service").lower()
    if backend == "service":
        url = env.get("SANDBOX_SERVICE_URL", "") or "http://sandbox-service:8001"
        host, port = _split_host_port(url)
        if host and port and not _tcp_reachable(host, port):
            notes.append(
                f"SANDBOX_BACKEND=service 但 {host}:{port} 不可达 —— 未改写为 local"
                "（引擎会按 fail-closed 自行处理；桌面端隔离由 SANDBOX_ISOLATION_LEVEL 承担）"
            )

    return notes


def apply_profile(
    base_dir: Path,
    env: dict[str, str],
    *,
    profile: str | None = None,
    adapt_auto: bool = True,
) -> list[str]:
    notes: list[str] = []

    chosen = profile
    if not chosen and (base_dir / f".env.{DEFAULT_PROFILE}").exists():
        chosen = DEFAULT_PROFILE
    if chosen:
        try:
            overrides = load_profile(base_dir, chosen)
        except (FileNotFoundError, ValueError) as exc:
            raise RuntimeError(f"profile {chosen}: {exc}") from exc
        env.update(overrides)
        notes.append(f"已加载档位 .env.{chosen}（覆盖 {len(overrides)} 项）")
        return notes

    if not adapt_auto:
        return notes
    detected = detect_profile(env)
    if detected == "external":
        return notes
    notes.extend(adapt(env))
    if notes:
        notes.insert(0, f"未指定档位，自动检测为 {detected} 环境并自适应")
    return notes


def _main() -> int:
    import json
    import re

    base = Path(__file__).parent.resolve()
    env: dict[str, str] = {}
    env_file = base / ".env"
    if env_file.exists():
        for line in env_file.read_text(encoding="utf-8").splitlines():
            line = line.strip()
            if line and not line.startswith("#") and "=" in line:
                key, _, value = line.partition("=")
                env[key.strip()] = value.strip()
    before = dict(env)
    notes = apply_profile(base, env)
    print("profile / adaptation:")
    for note in notes or ["(none — 没有档位文件，且 .env 里的地址在本机都可达)"]:
        print(f"  - {note}")
    changed = {k: env[k] for k in env if env.get(k) != before.get(k)}
    safe = {
        k: (re.sub(r"://[^@/]*@", "://***@", v) if isinstance(v, str) and "://" in v else v)
        for k, v in changed.items()
    }
    print("resulting values (secrets hidden):", json.dumps(safe, ensure_ascii=False, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(_main())
