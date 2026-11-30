"""会话/项目级隔离策略：网络出口与凭证可见性。

这两条是**独立属性**，不要合并成一个“档位”：

* ``network_policy``：Agent 的工具/子进程能不能访问外部网络；
* ``credential_policy``：Agent 能不能看到项目里的真实密钥。

生效值由 Go 网关注入到 ``workbench_context.isolation``，引擎只读取、不信任客户端
自报。默认值刻意与历史行为一致（``default`` / ``standard``），避免升级惊吓。

本模块只做**策略判定**，具体强制点分散在：
- 工具注册表（网络工具闸门）；
- 影子创建/应用（项目密钥脱敏）；
- 写工具（``isolated`` 下禁止写 secret 路径）；
- 现有沙箱环境与 git 硬化（凭证剥离）。
"""

from __future__ import annotations

import fnmatch
import os
from dataclasses import dataclass
from enum import StrEnum
from typing import Any

from app.tools.context import get_tool_context

NETWORK_ENV_KEY = "isolation_network_policy"
CREDENTIAL_ENV_KEY = "isolation_credential_policy"


class NetworkPolicy(StrEnum):
    DEFAULT = "default"
    OFFLINE = "offline"


class CredentialPolicy(StrEnum):
    STANDARD = "standard"
    ISOLATED = "isolated"


#: 已知会发起外部网络请求的内置工具。MCP/插件工具由注册表按 ``source`` 另行判定。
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
        # 代理 MCP / 插件能力的单一入口；其实际目标工具也在 source=mcp 下被再拦一次。
        "use_capability",
    }
)

#: 可能触发下载/外呼的管理类工具（Agent 能调用时同样受 offline 约束）。
NETWORK_ADMIN_TOOL_NAMES: frozenset[str] = frozenset(
    {
        "skill_install",
        "plugin_install",
        "market_install",
        "kb_sync",
        "kb_reindex_remote",
    }
)

#: 项目密钥文件的匹配规则。与 ``git_checkpoint.SECRET_GLOBS`` 保持同一口径，
#: 但这里不 import 那个重模块（它带 subprocess / 检查点依赖，工具热路径不值得）。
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


@dataclass(frozen=True)
class IsolationPolicy:
    network: NetworkPolicy = NetworkPolicy.DEFAULT
    credentials: CredentialPolicy = CredentialPolicy.STANDARD
    source_network: str = "default"
    source_credentials: str = "default"

    @property
    def offline(self) -> bool:
        return self.network is NetworkPolicy.OFFLINE

    @property
    def isolated_credentials(self) -> bool:
        return self.credentials is CredentialPolicy.ISOLATED

    def as_dict(self) -> dict[str, str]:
        return {
            "network": self.network.value,
            "credentials": self.credentials.value,
            "source_network": self.source_network,
            "source_credentials": self.source_credentials,
        }


DEFAULT_POLICY = IsolationPolicy()


def _parse_enum(value: Any, enum: type[StrEnum], fallback: StrEnum) -> StrEnum:
    try:
        return enum(str(value or "").strip().lower())
    except ValueError:
        return fallback


def policy_from_context() -> IsolationPolicy:
    """读取当前回合注入的策略；缺失/非法一律回到历史默认值。

    非法值不回退成 ``offline`` 是刻意的：一个拼写错误不应该让用户以为“已禁网”
    而实际没有。返回值里的 source 字段会如实说明来源，便于审计。
    """
    raw = get_tool_context("isolation")
    if not isinstance(raw, dict):
        return DEFAULT_POLICY
    network = _parse_enum(raw.get("network"), NetworkPolicy, NetworkPolicy.DEFAULT)
    credentials = _parse_enum(
        raw.get("credentials"), CredentialPolicy, CredentialPolicy.STANDARD
    )
    # 项目密钥脱敏只在影子存在时成立；直接模式下不能给 "isolated" 这个假承诺。
    if credentials is CredentialPolicy.ISOLATED and not get_tool_context("shadow_root"):
        credentials = CredentialPolicy.STANDARD
    return IsolationPolicy(
        network=network,  # type: ignore[arg-type]
        credentials=credentials,  # type: ignore[arg-type]
        source_network=str(raw.get("source_network") or "default"),
        source_credentials=str(raw.get("source_credentials") or "default"),
    )


def set_policy_context(raw: dict[str, Any] | None) -> IsolationPolicy:
    """把 Go 注入的策略写进工具上下文（供本回合所有工具/子 Agent 读取）。"""
    from app.tools.context import set_tool_context

    policy = DEFAULT_POLICY
    if isinstance(raw, dict):
        policy = IsolationPolicy(
            network=_parse_enum(raw.get("network"), NetworkPolicy, NetworkPolicy.DEFAULT),  # type: ignore[arg-type]
            credentials=_parse_enum(
                raw.get("credentials"), CredentialPolicy, CredentialPolicy.STANDARD
            ),  # type: ignore[arg-type]
            source_network=str(raw.get("source_network") or "default"),
            source_credentials=str(raw.get("source_credentials") or "default"),
        )
    set_tool_context(isolation=policy.as_dict())
    return policy


def is_secret_path(path: str) -> bool:
    """路径是否是项目密钥文件（相对或绝对都按 basename/目录段判定）。"""
    normalized = str(path or "").replace("\\", "/").strip()
    if not normalized:
        return False
    parts = [part for part in normalized.split("/") if part not in ("", ".")]
    if any(part.lower() in SECRET_DIR_NAMES for part in parts):
        return True
    base = parts[-1].lower() if parts else normalized.lower()
    if base in SECRET_FILE_NAMES:
        return True
    if base.startswith(".env."):
        return True
    if base.startswith(SECRET_PREFIXES):
        return True
    if any(base.endswith(suffix) for suffix in SECRET_SUFFIXES):
        return True
    if fnmatch.fnmatch(base, "credentials.*"):
        return True
    return False


def network_tool_denial(tool_name: str, *, source: str = "builtin") -> str | None:
    """工具执行前的网络策略判定；``None`` = 放行。"""
    policy = policy_from_context()
    if not policy.offline:
        return None
    name = (tool_name or "").strip()
    if source == "mcp" or name in NETWORK_TOOL_NAMES or name in NETWORK_ADMIN_TOOL_NAMES:
        return (
            f"isolation_network_denied: tool '{name}' is not allowed when "
            f"network policy is {policy.network.value} "
            f"(source={policy.source_network})"
        )
    return None


def credential_write_denial(path: str) -> str | None:
    """``credential=isolated`` 下禁止写项目密钥文件；``None`` = 放行。"""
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


def allow_network_host(host: str) -> bool:
    """v1 只区分 default/offline；allowlist 预留给 P2。离线时一律拒绝。"""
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
