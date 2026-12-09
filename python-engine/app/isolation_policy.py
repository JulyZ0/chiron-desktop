from __future__ import annotations

import fnmatch
import os
from dataclasses import dataclass
from enum import StrEnum
from typing import Any


NETWORK_ENV_KEY = "isolation_network_policy"
CREDENTIAL_ENV_KEY = "isolation_credential_policy"
GIT_NETWORK_ENV_KEY = "isolation_git_network_policy"


class NetworkPolicy(StrEnum):
    DEFAULT = "default"
    OFFLINE = "offline"


class CredentialPolicy(StrEnum):
    STANDARD = "standard"
    ISOLATED = "isolated"


class GitNetworkPolicy(StrEnum):

    ALLOW = "allow"
    DENY = "deny"


GIT_NETWORK_SUBCOMMANDS: frozenset[str] = frozenset(
    {"clone", "fetch", "pull", "push", "remote", "submodule", "archive", "ls-remote"}
)


NETWORK_TOOL_NAMES: frozenset[str] = frozenset(
    {
        "web_search",
        "web_fetch",
        "browser_navigate",
        "browser_click",
        "browser_type",
        "browser_read",
        "browser_screenshot",
        "browser_scroll",
        "browser_get_state",
        "browser_tab_list",
        "browser_tab_create",
        "browser_tab_switch",
        "browser_tab_close",
        "use_capability",
    }
)

BROWSER_TOOL_PREFIX = "browser_"

COMPUTER_TOOL_PREFIX = "computer_"

CREDENTIAL_PROXY_TOOL_NAMES: frozenset[str] = frozenset({"use_capability"})

NETWORK_ADMIN_TOOL_NAMES: frozenset[str] = frozenset(
    {
        "skill_install",
        "plugin_install",
        "market_install",
        "kb_sync",
        "kb_reindex_remote",
    }
)

SECRET_DIR_NAMES: frozenset[str] = frozenset({".ssh", ".aws", ".gnupg"})
SECRET_FILE_NAMES: frozenset[str] = frozenset(
    {".env", ".npmrc", ".netrc", "credentials", "credentials.json"}
)
SECRET_SUFFIXES: tuple[str, ...] = (
    ".pem",
    ".key",
    ".p12",
    ".pfx",
    ".keystore",
    ".jks",
    ".ppk",
    ".kdbx",
)
SECRET_PREFIXES: tuple[str, ...] = ("id_rsa", "id_ed25519", "id_ecdsa", "id_dsa")

SECRET_TEMPLATE_NAMES: frozenset[str] = frozenset(
    {
        ".env.example",
        ".env.sample",
        ".env.template",
        ".env.dist",
        ".env.defaults",
        ".env.example.local",
    }
)


@dataclass(frozen=True)
class IsolationPolicy:
    network: NetworkPolicy = NetworkPolicy.DEFAULT
    credentials: CredentialPolicy = CredentialPolicy.STANDARD
    git_network: GitNetworkPolicy = GitNetworkPolicy.ALLOW
    source_network: str = "default"
    source_credentials: str = "default"
    source_git_network: str = "default"

    @property
    def offline(self) -> bool:
        return self.network is NetworkPolicy.OFFLINE

    @property
    def isolated_credentials(self) -> bool:
        return self.credentials is CredentialPolicy.ISOLATED

    @property
    def git_online(self) -> bool:
        return self.git_network is GitNetworkPolicy.ALLOW

    def as_dict(self) -> dict[str, str]:
        return {
            "network": self.network.value,
            "credentials": self.credentials.value,
            "git_network": self.git_network.value,
            "source_network": self.source_network,
            "source_credentials": self.source_credentials,
            "source_git_network": self.source_git_network,
        }


DEFAULT_POLICY = IsolationPolicy()


def _parse_enum(value: Any, enum: type[StrEnum], fallback: StrEnum) -> StrEnum:
    try:
        return enum(str(value or "").strip().lower())
    except ValueError:
        return fallback


def policy_from_context() -> IsolationPolicy:
    from app.tools.context import get_tool_context

    raw = get_tool_context("isolation")
    if not isinstance(raw, dict):
        return DEFAULT_POLICY
    network = _parse_enum(raw.get("network"), NetworkPolicy, NetworkPolicy.DEFAULT)
    credentials = _parse_enum(
        raw.get("credentials"), CredentialPolicy, CredentialPolicy.STANDARD
    )
    git_network = _parse_enum(
        raw.get("git_network"), GitNetworkPolicy, GitNetworkPolicy.ALLOW
    )
    if credentials is CredentialPolicy.ISOLATED and not get_tool_context("shadow_root"):
        credentials = CredentialPolicy.STANDARD
    return IsolationPolicy(
        network=network,  # type: ignore[arg-type]
        credentials=credentials,  # type: ignore[arg-type]
        git_network=git_network,  # type: ignore[arg-type]
        source_network=str(raw.get("source_network") or "default"),
        source_credentials=str(raw.get("source_credentials") or "default"),
        source_git_network=str(raw.get("source_git_network") or "default"),
    )


def set_policy_context(raw: dict[str, Any] | None) -> IsolationPolicy:
    from app.tools.context import set_tool_context

    policy = DEFAULT_POLICY
    if isinstance(raw, dict):
        policy = IsolationPolicy(
            network=_parse_enum(raw.get("network"), NetworkPolicy, NetworkPolicy.DEFAULT),  # type: ignore[arg-type]
            credentials=_parse_enum(
                raw.get("credentials"), CredentialPolicy, CredentialPolicy.STANDARD
            ),  # type: ignore[arg-type]
            git_network=_parse_enum(
                raw.get("git_network"), GitNetworkPolicy, GitNetworkPolicy.ALLOW
            ),  # type: ignore[arg-type]
            source_network=str(raw.get("source_network") or "default"),
            source_credentials=str(raw.get("source_credentials") or "default"),
            source_git_network=str(raw.get("source_git_network") or "default"),
        )
    set_tool_context(isolation=policy.as_dict())
    return policy


def is_secret_path(path: str) -> bool:
    normalized = str(path or "").replace("\\", "/").strip()
    if not normalized:
        return False
    parts = [part for part in normalized.split("/") if part not in ("", ".")]
    if any(part.lower() in SECRET_DIR_NAMES for part in parts):
        return True
    base = parts[-1].lower() if parts else normalized.lower()
    if base in SECRET_TEMPLATE_NAMES:
        return False
    if base in SECRET_FILE_NAMES:
        return True
    if base.startswith(".env."):
        return True
    if base.endswith(".env"):
        return True
    if base.startswith(SECRET_PREFIXES):
        return True
    if any(base.endswith(suffix) for suffix in SECRET_SUFFIXES):
        return True
    if fnmatch.fnmatch(base, "credentials.*"):
        return True
    return False


BROWSER_LOCAL_TOOLS: frozenset[str] = frozenset(
    {
        "browser_tab_list",
        "browser_tab_create",
        "browser_tab_switch",
        "browser_tab_close",
        "browser_read",
        "browser_screenshot",
        "browser_scroll",
        "browser_get_state",
    }
)


def network_tool_denial(tool_name: str, *, source: str = "builtin") -> str | None:
    policy = policy_from_context()
    if not policy.offline:
        return None
    name = (tool_name or "").strip()
    if name.startswith(BROWSER_TOOL_PREFIX):
        return None
    if (
        source == "mcp"
        or name in NETWORK_TOOL_NAMES
        or name in NETWORK_ADMIN_TOOL_NAMES
        or name.startswith(COMPUTER_TOOL_PREFIX)
    ):
        return (
            f"isolation_network_denied: tool '{name}' is not allowed when "
            f"network policy is {policy.network.value} "
            f"(source={policy.source_network})"
        )
    return None


def credential_tool_denial(
    tool_name: str, *, source: str = "builtin", read_only: bool = False
) -> str | None:
    policy = policy_from_context()
    if not policy.isolated_credentials:
        return None
    name = (tool_name or "").strip()
    suffix = (
        f"credential policy {policy.credentials.value} "
        f"(source={policy.source_credentials}); switch this session to 'standard' "
        "if you need it"
    )
    if name.startswith(BROWSER_TOOL_PREFIX):
        return (
            "isolation_credential_denied: browser tools can connect to your browser "
            f"profile (CDP) and reach logged-in sessions; disabled under {suffix}"
        )
    if name.startswith(COMPUTER_TOOL_PREFIX):
        return (
            "isolation_credential_denied: computer control can read any desktop app "
            f"(including credential stores) and is disabled under {suffix}"
        )
    if name in CREDENTIAL_PROXY_TOOL_NAMES:
        return (
            "isolation_credential_denied: external capabilities cannot be verified as "
            f"read-only and are disabled under {suffix}"
        )
    if source == "mcp" and not read_only:
        return (
            "isolation_credential_denied: MCP tool from a server not declared read-only is "
            f"disabled under {suffix}"
        )
    return None


def credential_write_denial(path: str) -> str | None:
    policy = policy_from_context()
    if not policy.isolated_credentials:
        return None
    if is_secret_path(path):
        return (
            "isolation_credential_denied: project secret files are masked under "
            f"credential policy {policy.credentials.value} "
            f"(source={policy.source_credentials}); switch this session to 'standard' "
            "if you need to edit them"
        )
    return None


def git_network_denial(subcommand: str) -> str | None:
    policy = policy_from_context()
    if policy.git_online:
        return None
    sub = (subcommand or "").strip().lower()
    if sub in GIT_NETWORK_SUBCOMMANDS:
        return (
            f"git_network_denied: 'git {sub}' needs network access but git network "
            f"commands are disabled (source={policy.source_git_network}); "
            "enable git network commands for this project or session if you need it"
        )
    return None


def allow_network_host(host: str) -> bool:
    policy = policy_from_context()
    if policy.offline:
        return False
    _ = host
    return True


def is_loopback_host(host: str) -> bool:
    value = (host or "").strip().lower()
    return value in {"localhost", "127.0.0.1", "::1"} or value.endswith(".localhost")


def env_is_offline() -> bool:
    return os.environ.get(NETWORK_ENV_KEY, "").strip().lower() == NetworkPolicy.OFFLINE.value


def _host_is_local(host: str) -> bool:
    import ipaddress
    import socket

    name = (host or "").strip().strip("[]").lower()
    if not name:
        return False
    if name in {"localhost", "localhost.localdomain"} or name.endswith(".localhost"):
        return True

    def _private(ip_text: str) -> bool:
        try:
            ip = ipaddress.ip_address(ip_text)
        except ValueError:
            return False
        if ip.is_loopback or ip.is_link_local or ip.is_private:
            return True
        mapped = getattr(ip, "ipv4_mapped", None)
        return bool(mapped and (mapped.is_loopback or mapped.is_link_local or mapped.is_private))

    if _private(name):
        return True

    try:
        infos = socket.getaddrinfo(name, None)
    except Exception:  # noqa: BLE001 — 解析不了就按外网对待
        return False
    addrs = {str(info[4][0]) for info in infos if info and info[4]}
    return bool(addrs) and all(_private(a) for a in addrs)


def browser_url_denial(url: str, *, tool_name: str = "browser_navigate") -> str | None:
    from urllib.parse import urlparse

    policy = policy_from_context()
    if not policy.offline:
        return None

    raw = (url or "").strip()
    if not raw:
        return None

    parsed = urlparse(raw)
    if parsed.scheme.lower() not in ("http", "https"):
        return (
            f"isolation_network_denied: tool '{tool_name}' only allows http/https "
            f"when network policy is {policy.network.value}"
        )
    if _host_is_local(parsed.hostname or ""):
        return None
    return (
        f"isolation_network_denied: tool '{tool_name}' cannot reach '{parsed.hostname}' "
        f"when network policy is {policy.network.value} (only local/private hosts are "
        f"allowed; source={policy.source_network})"
    )


def url_host_is_local_literal(host: str) -> bool:
    import ipaddress

    name = (host or "").strip().strip("[]").lower()
    if not name:
        return False
    if name in {"localhost", "localhost.localdomain"} or name.endswith(".localhost"):
        return True
    try:
        ip = ipaddress.ip_address(name)
    except ValueError:
        return False
    if ip.is_loopback or ip.is_link_local or ip.is_private:
        return True
    mapped = getattr(ip, "ipv4_mapped", None)
    return bool(mapped and (mapped.is_loopback or mapped.is_link_local or mapped.is_private))


def request_url_denial(url: str) -> str | None:
    from urllib.parse import urlparse

    raw = (url or "").strip()
    if not raw:
        return None
    try:
        parsed = urlparse(raw)
    except Exception:  # noqa: BLE001 — 解析不了就不能放行
        return "isolation_network_denied: malformed url under offline policy"
    scheme = parsed.scheme.lower()
    if scheme in ("data", "blob", "about", "file", "chrome", "devtools"):
        return None
    if scheme not in ("http", "https", "ws", "wss"):
        return f"isolation_network_denied: scheme '{scheme}' is not allowed offline"
    host = parsed.hostname or ""
    if url_host_is_local_literal(host):
        return None
    return (
        f"isolation_network_denied: '{host}' is not a local/private host "
        "(offline policy blocks page sub-requests, not just navigation)"
    )




def fail_closed_network_denial(tool_name: str, *, source: str = "builtin") -> str | None:
    name = (tool_name or "").strip()
    if name.startswith(BROWSER_TOOL_PREFIX):
        return None
    guarded = (
        source == "mcp"
        or name in NETWORK_TOOL_NAMES
        or name in NETWORK_ADMIN_TOOL_NAMES
        or name.startswith(COMPUTER_TOOL_PREFIX)
    )
    if not guarded:
        return None
    reason = "offline" if env_is_offline() else "undetermined (policy gate failed)"
    return (
        f"isolation_network_denied: tool '{name}' denied under {reason} network policy "
        f"(source={source}); the isolation policy gate failed, so it fails closed"
    )


def fail_closed_credential_denial(
    tool_name: str, *, source: str = "builtin", read_only: bool = False
) -> str | None:
    name = (tool_name or "").strip()
    if name.startswith(BROWSER_TOOL_PREFIX):
        return (
            "isolation_credential_denied: browser tools can reach logged-in sessions; "
            "denied because the credential policy gate failed (fails closed)"
        )
    if name.startswith(COMPUTER_TOOL_PREFIX):
        return (
            "isolation_credential_denied: computer control can read credential stores; "
            "denied because the credential policy gate failed (fails closed)"
        )
    if name in CREDENTIAL_PROXY_TOOL_NAMES:
        return (
            "isolation_credential_denied: external capabilities cannot be verified as "
            "read-only; denied because the credential policy gate failed (fails closed)"
        )
    if source == "mcp" and not read_only:
        return (
            "isolation_credential_denied: MCP tool not declared read-only; "
            "denied because the credential policy gate failed (fails closed)"
        )
    return None


def fail_closed_browser_url_denial(
    url: str, *, tool_name: str = "browser_navigate"
) -> str | None:
    from urllib.parse import urlparse

    raw = (url or "").strip()
    if not raw:
        return None
    scheme = ""
    host = raw
    try:
        parsed = urlparse(raw)
        scheme = parsed.scheme.lower()
        host = parsed.hostname or raw
        if scheme in ("http", "https") and _host_is_local(host):
            return None
    except Exception:  # noqa: BLE001
        pass
    return (
        f"isolation_network_denied: tool '{tool_name}' cannot reach '{host}' "
        f"(scheme={scheme or 'unknown'}); only local/private http(s) hosts are allowed "
        "because the isolation policy gate failed (fails closed)"
    )
