from __future__ import annotations

import ipaddress
import json
import logging
import os
import re
import socket
from typing import Any
from urllib.parse import urlparse

import httpx

logger = logging.getLogger(__name__)

_ALLOWED_SCHEMES = {"http", "https"}
_ALLOWED_PORTS = {80, 443, 3000, 5000, 8080, 8443, 9000}

_BLOCKED_IPV4 = [
    ipaddress.ip_network("0.0.0.0/8"),
    ipaddress.ip_network("10.0.0.0/8"),
    ipaddress.ip_network("100.64.0.0/10"),
    ipaddress.ip_network("127.0.0.0/8"),
    ipaddress.ip_network("169.254.0.0/16"),
    ipaddress.ip_network("172.16.0.0/12"),
    ipaddress.ip_network("192.0.0.0/24"),
    ipaddress.ip_network("192.0.2.0/24"),
    ipaddress.ip_network("192.168.0.0/16"),
    ipaddress.ip_network("198.18.0.0/15"),
    ipaddress.ip_network("198.51.100.0/24"),
    ipaddress.ip_network("203.0.113.0/24"),
    ipaddress.ip_network("224.0.0.0/4"),
    ipaddress.ip_network("240.0.0.0/4"),
]
_BLOCKED_IPV6 = [
    ipaddress.ip_network("::/128"),
    ipaddress.ip_network("::1/128"),
    ipaddress.ip_network("64:ff9b:1::/48"),
    ipaddress.ip_network("100::/64"),
    ipaddress.ip_network("2001:db8::/32"),
    ipaddress.ip_network("fc00::/7"),
    ipaddress.ip_network("fe80::/10"),
]


def _is_blocked(ip: ipaddress.IPv4Address | ipaddress.IPv6Address) -> bool:
    if isinstance(ip, ipaddress.IPv6Address):
        embedded: list[ipaddress.IPv4Address] = []
        if ip.ipv4_mapped is not None:
            embedded.append(ip.ipv4_mapped)
        if ip.sixtofour is not None:
            embedded.append(ip.sixtofour)
        teredo = ip.teredo
        if teredo is not None:
            embedded.extend(teredo)
        if embedded:
            return any(_is_blocked(inner) for inner in embedded)
    if ip.is_multicast or ip.is_reserved or not ip.is_global:
        return True
    return False



def assert_safe_url(url: str) -> None:
    parsed = urlparse(url)
    if parsed.scheme not in _ALLOWED_SCHEMES:
        raise ValueError(f"blocked scheme: {parsed.scheme} (only http/https allowed)")
    host = parsed.hostname
    if not host:
        raise ValueError(f"invalid url: {url}")

    allowed = {
        h.strip().lower()
        for h in os.getenv("SSRF_ALLOW_PRIVATE_HOSTS", "").split(",")
        if h.strip()
    }
    if host.lower() in allowed:
        return

    port = parsed.port
    if port is None:
        port = 443 if parsed.scheme == "https" else 80
    if port not in _ALLOWED_PORTS:
        raise ValueError(f"blocked port: {port} (not in allowlist)")

    try:
        ip = ipaddress.ip_address(host)
        if _is_blocked(ip):
            raise ValueError(f"blocked address (internal/private): {host}")
        return
    except ValueError as e:
        if isinstance(e, ValueError) and str(e).startswith("blocked"):
            raise

    resolve_validated_ips(host)


def assert_safe_ip(ip_str: str) -> None:
    try:
        ip = ipaddress.ip_address(ip_str)
    except ValueError as e:
        raise ValueError(f"invalid ip for rebinding check: {ip_str}") from e
    if _is_blocked(ip):
        raise ValueError(f"blocked address at connect time (DNS rebinding?): {ip_str}")


def resolve_validated_ips(host: str, port: int | None = None) -> list[str]:
    try:
        ipaddress.ip_address(host)
        literal = True
    except ValueError:
        literal = False
    if literal:
        assert_safe_ip(host)
        return [host]

    try:
        infos = socket.getaddrinfo(host, port, proto=socket.IPPROTO_TCP)
    except socket.gaierror as e:
        raise ValueError(f"cannot resolve host: {host}") from e
    except OSError as e:
        raise ValueError(f"cannot resolve host: {host}") from e

    out: list[str] = []
    for info in infos:
        raw = str(info[4][0])
        ip = ipaddress.ip_address(raw)
        if _is_blocked(ip):
            raise ValueError(f"blocked address (internal/private): {host} -> {ip}")
        if raw not in out:
            out.append(raw)
    if not out:
        raise ValueError(f"cannot resolve host: {host}")
    return out


_PINNED_MARKER = "_chiron_ssrf_pinned"


class _PinnedNetworkBackend:

    def __init__(self, delegate: Any) -> None:
        self._delegate = delegate
        setattr(self, _PINNED_MARKER, True)

    async def connect_tcp(
        self,
        host: str,
        port: int,
        timeout: float | None = None,
        local_address: str | None = None,
        socket_options: Any = None,
    ) -> Any:
        if _host_explicitly_allowed(host):
            return await self._delegate.connect_tcp(
                host,
                port,
                timeout=timeout,
                local_address=local_address,
                socket_options=socket_options,
            )
        pinned = resolve_validated_ips(host, port)[0]
        return await self._delegate.connect_tcp(
            pinned,
            port,
            timeout=timeout,
            local_address=local_address,
            socket_options=socket_options,
        )

    async def connect_unix_socket(
        self, path: str, timeout: float | None = None, socket_options: Any = None
    ) -> Any:
        return await self._delegate.connect_unix_socket(
            path, timeout=timeout, socket_options=socket_options
        )

    async def sleep(self, seconds: float) -> None:
        await self._delegate.sleep(seconds)


def _host_explicitly_allowed(host: str) -> bool:
    allowed = {
        h.strip().lower()
        for h in os.getenv("SSRF_ALLOW_PRIVATE_HOSTS", "").split(",")
        if h.strip()
    }
    return bool(host) and host.lower() in allowed


def _connection_pools(transport: Any) -> list[Any]:
    pools: list[Any] = []
    seen: set[int] = set()
    node = getattr(transport, "_pool", None)
    for _ in range(8):
        if node is None or id(node) in seen:
            break
        seen.add(id(node))
        pools.append(node)
        node = getattr(node, "_pool", None)
    return pools


def harden_async_client(client: httpx.AsyncClient) -> None:
    transports: list[Any] = []
    primary = getattr(client, "_transport", None)
    if primary is not None:
        transports.append(primary)
    mounts = getattr(client, "_mounts", None)
    if isinstance(mounts, dict):
        transports.extend(mounts.values())

    hardened = 0
    skipped = 0
    for transport in transports:
        if isinstance(transport, httpx.MockTransport):
            skipped += 1
            continue
        for pool in _connection_pools(transport):
            backend = getattr(pool, "_network_backend", None)
            if backend is None:
                continue
            if getattr(backend, _PINNED_MARKER, False):
                hardened += 1
                continue
            pool._network_backend = _PinnedNetworkBackend(backend)
            hardened += 1
    if not hardened and not skipped:
        raise RuntimeError(
            "SSRF hardening failed: no httpcore connection backend found on this client; "
            "use app.tools.ssrf.make_safe_async_client() instead of a hand-built transport"
        )


def make_safe_async_client(**kwargs: Any) -> httpx.AsyncClient:
    kwargs.setdefault("follow_redirects", False)
    client = httpx.AsyncClient(**kwargs)
    harden_async_client(client)
    return client



async def fetch_url_safe(
    client: httpx.AsyncClient,
    url: str,
    max_redirects: int = 5,
    *,
    max_bytes: int | None = None,
    **kwargs: Any,
) -> httpx.Response:
    harden_async_client(client)
    max_redirects = min(max_redirects, 20)
    current = url
    for _ in range(max_redirects + 1):
        assert_safe_url(current)
        if max_bytes is not None and max_bytes > 0:
            async with client.stream("GET", current, follow_redirects=False, **kwargs) as resp:
                status = resp.status_code
                headers = resp.headers
                if status in (301, 302, 303, 307, 308):
                    location = headers.get("location")
                    if not location:
                        return httpx.Response(status, headers=headers)
                    current = str(httpx.URL(current).join(location))
                    continue
                body = bytearray()
                async for chunk in resp.aiter_bytes():
                    room = max_bytes - len(body)
                    if room <= 0:
                        break
                    body.extend(chunk[:room])
                return httpx.Response(status, headers=headers, content=bytes(body))
        resp = await client.get(current, follow_redirects=False, **kwargs)
        if resp.status_code in (301, 302, 303, 307, 308):
            location = resp.headers.get("location")
            if not location:
                return resp
            current = str(httpx.URL(current).join(location))
            continue
        return resp
    raise ValueError(f"too many redirects: {url}")


async def post_json_safe(
    client: httpx.AsyncClient,
    url: str,
    *,
    json_body: Any,
    headers: dict[str, str] | None = None,
    max_bytes: int = 256 * 1024,
    timeout: float = 15.0,
) -> httpx.Response:
    assert_safe_url(url)
    resp = await client.post(
        url,
        json=json_body,
        headers=headers or {},
        follow_redirects=False,
        timeout=timeout,
    )
    if resp.status_code in (301, 302, 303, 307, 308):
        raise ValueError(f"unexpected redirect from provider: {resp.status_code}")
    content = resp.content
    if len(content) > max_bytes:
        raise ValueError(f"provider response too large ({len(content)} bytes)")
    return resp


def _command_path_ok(command: str) -> bool:
    if not command:
        return False
    if command.startswith(("\\\\", "//")):
        return False
    parts = [p for p in re.split(r"[\\/]", command) if p != ""]
    if len(parts) <= 1:
        return True
    if ".." in parts:
        return False
    return command.startswith("/") or bool(re.match(r"^[A-Za-z]:[\\/]", command))


_ALLOWLIST_FILE_NAME = "command_allowlist.json"


def plugin_allowlist_file_entries() -> frozenset[str]:
    try:
        from app.plugins.store import plugin_data_dir
    except Exception:  # noqa: BLE001 — 导入失败只该让这一来源失效
        return frozenset()
    try:
        path = plugin_data_dir() / _ALLOWLIST_FILE_NAME
        with open(path, encoding="utf-8") as fh:
            doc = json.load(fh)
    except (OSError, ValueError):
        return frozenset()
    if not isinstance(doc, dict):
        return frozenset()
    commands = doc.get("commands")
    if not isinstance(commands, list):
        return frozenset()
    out: set[str] = set()
    for raw in commands:
        if not isinstance(raw, str):
            continue
        name = raw.strip()
        if not name or re.search(r"[\\/\x00\r\n]", name) or name in {".", ".."}:
            continue
        out.add(name)
    return frozenset(out)


def command_allowed(command: str) -> bool:
    raw = os.getenv("PLUGIN_COMMAND_ALLOWLIST", "").strip()
    allowed = {part.strip() for part in raw.split(",") if part.strip()}
    allowed |= plugin_allowlist_file_entries()
    if not allowed:
        return False
    if not _command_path_ok(command):
        return False
    base = re.split(r"[\\/]", command)[-1]

    normalized = os.path.normpath(command.replace("\\", "/"))
    _, normalized_base = os.path.split(normalized)

    if normalized_base.lower() != base.lower():
        return False

    return base in allowed
