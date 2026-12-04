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
GIT_NETWORK_ENV_KEY = "isolation_git_network_policy"


class NetworkPolicy(StrEnum):
    DEFAULT = "default"
    OFFLINE = "offline"


class CredentialPolicy(StrEnum):
    STANDARD = "standard"
    ISOLATED = "isolated"


class GitNetworkPolicy(StrEnum):
    """git 的网络子命令（clone/fetch/pull/push…）能不能联网。

    这一项**曾经不是**独立设置：它被硬编码在 sandbox 的 git 分支里，等于"永远禁网"，
    并被文案写成 network=default 的一部分。两件事的语义其实不同：

    * `network=offline` 说的是"Agent 的工具/子进程不要去外网"；
    * git 的网络子命令是一次**用户可见的、以项目为单位的**操作（`git fetch`、
      `git push`），被离线策略顺带干掉会让"禁外网"变成一个连同步代码都做不到的开关。

    所以它独立成项，默认 `allow`（历史硬编码行为是 deny，那是个缺陷而不是设计）。
    """

    ALLOW = "allow"
    DENY = "deny"


#: 一定会联网的 git 子命令。`remote` 也在内：`git remote update` / `prune` 会外呼，
#: 而"纯本地"的 `git remote -v` 在 deny 下被一起挡掉是可接受的（安全侧宁可多说一句）。
GIT_NETWORK_SUBCOMMANDS: frozenset[str] = frozenset(
    {"clone", "fetch", "pull", "push", "remote", "submodule", "archive", "ls-remote"}
)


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

#: 浏览器工具的公共前缀。``credential=isolated`` 下整体禁用，理由见
#: :func:`credential_tool_denial` —— 浏览器可能通过 CHIRON_BROWSER_CDP_URL 连到
#: 用户自己的 Chrome（带 cookie/session），即使 headless 也能用已有登录态访问站点。
BROWSER_TOOL_PREFIX = "browser_"

#: 桌面控制工具的公共前缀。它可以操作任意应用（包括浏览器与凭据管理器），
#: 因此在 offline 与 credential=isolated 下都整体禁用。
COMPUTER_TOOL_PREFIX = "computer_"

#: 代理外部能力的单一入口（``use_capability``）：背后挂什么工具由 MCP/插件决定，
#: 库里无法保证只读 ⇒ 凭证隔离下不放行。
CREDENTIAL_PROXY_TOOL_NAMES: frozenset[str] = frozenset({"use_capability"})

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

#: 模板类文件名：**不含真实值**，是给人和 Agent 看的样板。
#:
#: 为什么必须单列：`.env.*` 通配会把 `.env.example` 也算成密钥，于是
#: 1) 影子里它被替换成 `[redacted]`，Agent 改不了模板；
#: 2) `git add -A` 的密钥拦截会因为仓库里有个模板就整条命令被拒 —— 噪声会把
#:    真正的拦截淹没掉。
#: 代价：若有人把真实值写进 `.env.example`，它不会被当作密钥。这是**命名约定**
#: 的代价，比"模板不可编辑 + 拦截全是误报"更容易接受；文档里写明该约定。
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
    git_network = _parse_enum(
        raw.get("git_network"), GitNetworkPolicy, GitNetworkPolicy.ALLOW
    )
    # 项目密钥脱敏只在影子存在时成立；直接模式下不能给 "isolated" 这个假承诺。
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
    """把 Go 注入的策略写进工具上下文（供本回合所有工具/子 Agent 读取）。"""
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
    """路径是否是项目密钥文件（相对或绝对都按 basename/目录段判定）。"""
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
    # `*.env`：`prod.env` / `secrets.env` 这类命名与 `.env` 等价，
    # 但早先只认 `.env` 前缀，于是它们在 isolated 下既不脱敏也不禁止写回
    # （检查点侧 `SECRET_GLOBS` 一直排除它们 —— 两侧口径必须一致）。
    if base.endswith(".env"):
        return True
    if base.startswith(SECRET_PREFIXES):
        return True
    if any(base.endswith(suffix) for suffix in SECRET_SUFFIXES):
        return True
    if fnmatch.fnmatch(base, "credentials.*"):
        return True
    return False


#: 浏览器工具的**本地**白名单：offline 下这些照常可用。
#:
#: 为什么不是整块禁掉：禁网的用户要的是"别把数据送出去"，不是"别用浏览器"。
#: 用 localhost 上的文档站、内网的管理页、自己刚起的开发服务器，都符合这个意图。
#: 真正的边界在 URL 上（见 :func:`browser_url_denial`），不在工具上。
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
    """工具执行前的网络策略判定；``None`` = 放行。"""
    policy = policy_from_context()
    if not policy.offline:
        return None
    name = (tool_name or "").strip()
    # 浏览器工具在 offline 下**放行**：边界改由 URL 判定守（`browser_url_denial`）。
    # 否则"禁网"和"禁用浏览器"被混成一件事，用户想在内网查个页面也做不到。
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
    """``credential=isolated`` 下的**工具级**闸门；``None`` = 放行。

    口径只有一条：**这个工具能不能把用户凭据带进 Agent 的可达范围**。
    由此三类工具被挡：

    1. ``browser_*``：跑在用户自己的 Chrome 里，带着用户全部 cookie/session。
       影子只遮住项目里的 ``.env``，遮不住浏览器登录态 —— 那正是"凭证隔离"最容易
       名不副实的地方（文案承诺脱敏，工具却把用户账号拱手给出）。
    2. ``use_capability``：代理 MCP/插件能力。库里看不到实际被代理的工具，
       无法声称它只读 ⇒ fail-closed。
    3. ``source=mcp`` 且**没有**声明 ``read_only`` 的服务器工具：写型 MCP 通常握着
       用户配置的 API key / 外部账号（``assert_server_connectable`` 也按同一口径
       拒绝引擎直连）。只读检索类服务器（内置知识库插件）继续放行。

    与 :func:`credential_write_denial` 分工：那个管"写项目密钥文件"，这个管"用凭据"。
    两者互不替代 —— 只挡写不挡浏览器，就是当前这个漏洞的形状。
    """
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


def git_network_denial(subcommand: str) -> str | None:
    """`git_network=deny` 下拦掉要联网的 git 子命令；``None`` = 放行。

    这一项与 `network` 策略**互不相干**：`network=offline` 不会顺手禁掉 git 联网，
    `git_network=deny` 也不影响 `web_fetch` 之类的网络工具。本地子命令（`status` /
    `add` / `commit` / `log` …）在两挡下都放行。
    """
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


def _host_is_local(host: str) -> bool:
    """主机名/字面量 IP 是否落在"本机或内网"。"""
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
        # IPv4 直接看 is_private / 链路本地；IPv6 还要认 ULA 与回环。
        if ip.is_loopback or ip.is_link_local or ip.is_private:
            return True
        mapped = getattr(ip, "ipv4_mapped", None)
        return bool(mapped and (mapped.is_loopback or mapped.is_link_local or mapped.is_private))

    if _private(name):
        return True

    # 域名要解析后再判：`internal.corp` 这类内网域名只有解析才知道落点。
    # 解析失败当作"不可判定"，按非本地处理（安全侧默认拒绝）。
    try:
        infos = socket.getaddrinfo(name, None)
    except Exception:  # noqa: BLE001 — 解析不了就按外网对待
        return False
    addrs = {info[4][0] for info in infos if info and info[4]}
    return bool(addrs) and all(_private(a) for a in addrs)


def browser_url_denial(url: str, *, tool_name: str = "browser_navigate") -> str | None:
    """``network=offline`` 下浏览器能去哪些地址；``None`` = 放行。

    浏览器工具本身在 offline 下是**可用**的（见 :func:`network_tool_denial`），
    边界落在这里：只允许本机与内网。这样"禁网"既不等于"禁用浏览器"，也不至于让
    浏览器成为绕过策略的后门。

    三道判据，缺一不可：
    1. 只允许 http/https —— 与工具层 ``_validate_url`` 同一口径；
    2. 具体 IP 必须在私有/回环/链路本地段内；
    3. 域名先解析，**所有**结果都必须是内网地址（防止 DNS 返回一公一私时的绕过）。
    """
    from urllib.parse import urlparse

    policy = policy_from_context()
    if not policy.offline:
        return None

    raw = (url or "").strip()
    if not raw:
        return None  # 没有地址可判（例如 tab 操作），交给工具自己校验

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
