"""会话级网络/凭证策略的判定契约。"""

from __future__ import annotations

import pytest

from app.isolation_policy import (
    CredentialPolicy,
    GitNetworkPolicy,
    NetworkPolicy,
    credential_tool_denial,
    credential_write_denial,
    git_network_denial,
    is_secret_path,
    network_tool_denial,
    browser_url_denial,
    policy_from_context,
    set_policy_context,
)


@pytest.fixture(autouse=True)
def _reset_tool_context():
    """contextvars 是跨用例共享的合并语义；不清会让别的测试看到上一个用例的根。"""
    yield
    from app.tools.context import set_tool_context

    set_tool_context(project_root="", shadow_root="", isolation={})


def test_default_policy_matches_historical_behaviour() -> None:
    set_policy_context(None)
    policy = policy_from_context()
    assert policy.network is NetworkPolicy.DEFAULT
    assert policy.credentials is CredentialPolicy.STANDARD
    assert network_tool_denial("web_fetch") is None
    assert credential_write_denial(".env") is None


def test_offline_blocks_network_tools_but_not_file_tools() -> None:
    set_policy_context({"network": "offline", "credentials": "standard"})
    assert network_tool_denial("web_fetch") is not None
    assert network_tool_denial("use_capability") is not None
    assert network_tool_denial("some_mcp_tool", source="mcp") is not None
    assert network_tool_denial("read_file") is None
    assert network_tool_denial("shell_exec") is None


def test_offline_allows_browser_tools_but_gates_urls() -> None:
    """禁网 ≠ 禁用浏览器：工具放行，边界落在地址上。

    整块禁掉会顺手把"在内网查一下本地文档站"这类正当用途也砍掉，而用户要的是
    "别把数据送出去"。所以工具闸门放行，由 `browser_url_denial` 逐条判地址。
    """
    set_policy_context({"network": "offline", "credentials": "standard"})

    # 工具本身可用
    for name in ("browser_navigate", "browser_read", "browser_tab_create", "browser_click"):
        assert network_tool_denial(name) is None, name

    # 本机 / 内网可去
    for url in (
        "http://localhost:8080/docs",
        "http://127.0.0.1:8000/",
        "http://10.1.2.3/",
        "http://192.168.0.10/",
        "http://172.20.0.5/",
        "http://[::1]:9000/",
    ):
        assert browser_url_denial(url) is None, url

    # 外网一律拦下
    for url in (
        "https://example.com/",
        "https://api.github.com/x",
        "http://8.8.8.8/",
        "http://172.32.0.1/",
    ):
        assert browser_url_denial(url) is not None, url

    # 非 http(s) 也拦：与工具层 _validate_url 同一口径
    assert browser_url_denial("file:///C:/Windows/win.ini") is not None


def test_default_policy_does_not_gate_browser_urls() -> None:
    """策略没开时不能误伤：这是逐条判地址的闸门，默认必须全放行。"""
    set_policy_context(None)
    assert browser_url_denial("https://example.com/") is None


def test_isolated_blocks_secret_writes_only(tmp_path) -> None:
    from app.tools.context import set_tool_context

    shadow = tmp_path / "shadow"
    shadow.mkdir()
    set_tool_context(shadow_root=str(shadow))
    set_policy_context({"network": "default", "credentials": "isolated"})
    assert credential_write_denial(".env") is not None
    assert credential_write_denial("config/.env.local") is not None
    assert credential_write_denial("id_rsa") is not None
    assert credential_write_denial("src/main.py") is None
    assert credential_write_denial("docs/keys.md") is None


def test_isolated_credential_gate_blocks_browser_and_write_mcp(tmp_path) -> None:
    """`credential=isolated` 必须同时盖住浏览器与写型 MCP（否则承诺名不副实）。"""
    from app.tools.context import set_tool_context

    shadow = tmp_path / "shadow"
    shadow.mkdir()
    set_tool_context(shadow_root=str(shadow))

    # standard 下都放行（不能把默认行为改坏）
    set_policy_context({"network": "default", "credentials": "standard"})
    assert credential_tool_denial("browser_navigate") is None
    assert credential_tool_denial("kb_search", source="mcp") is None
    assert credential_tool_denial("use_capability") is None

    set_policy_context({"network": "default", "credentials": "isolated"})
    assert credential_tool_denial("browser_navigate") is not None
    assert credential_tool_denial("browser_screenshot") is not None
    assert credential_tool_denial("use_capability") is not None
    # 未声明只读的 MCP 工具：fail-closed
    assert credential_tool_denial("some_mcp_tool", source="mcp") is not None
    # 明确声明只读的检索类 server：仍可用
    assert credential_tool_denial("kb_search", source="mcp", read_only=True) is None
    # 内置文件/web 工具不受影响（凭证策略不是"禁网"）
    assert credential_tool_denial("read_file") is None
    assert credential_tool_denial("web_fetch") is None


def test_credential_gate_requires_shadow(tmp_path) -> None:
    """没有影子时 `isolated` 不算生效 ⇒ 工具闸门也不该拦（与 policy_from_context 一致）。"""
    from app.tools.context import set_tool_context

    set_tool_context(shadow_root="")
    set_policy_context({"network": "default", "credentials": "isolated"})
    assert policy_from_context().credentials is CredentialPolicy.STANDARD
    assert credential_tool_denial("browser_navigate") is None


def test_secret_path_detection_is_path_segment_aware() -> None:
    assert is_secret_path(".env")
    assert is_secret_path("a/.env.production")
    assert is_secret_path("home/.ssh/id_ed25519")
    assert is_secret_path("certs/server.pem")
    assert not is_secret_path("src/environment.ts")
    assert not is_secret_path("docs/secrets.md")


def test_invalid_values_fall_back_to_historical_defaults() -> None:
    set_policy_context({"network": "bogus", "credentials": "bogus"})
    policy = policy_from_context()
    assert policy.network is NetworkPolicy.DEFAULT
    assert policy.credentials is CredentialPolicy.STANDARD


def test_active_workspace_root_prefers_shadow(tmp_path) -> None:
    from app.tools.context import set_tool_context
    from app.tools.sandbox import workspace_dir

    shadow = tmp_path / "shadow"
    shadow.mkdir()
    project = tmp_path / "project"
    project.mkdir()
    set_tool_context(project_root=str(project), shadow_root=str(shadow))
    assert workspace_dir() == shadow
    set_tool_context(shadow_root="")
    assert workspace_dir() == project


def test_git_network_defaults_to_allow() -> None:
    """默认必须允许：历史硬编码的"永远禁网"是缺陷，不是设计。"""
    set_policy_context(None)
    assert policy_from_context().git_network is GitNetworkPolicy.ALLOW
    assert git_network_denial("fetch") is None
    assert git_network_denial("push") is None


def test_git_network_is_independent_of_network_policy() -> None:
    """两个开关互不牵连：offline 不禁 git，deny 不禁工具外呼。"""
    set_policy_context({"network": "offline", "credentials": "standard"})
    assert git_network_denial("fetch") is None
    assert git_network_denial("ls-remote") is None

    set_policy_context(
        {"network": "default", "credentials": "standard", "git_network": "deny"}
    )
    assert network_tool_denial("web_fetch") is None
    assert git_network_denial("clone") is not None
    assert git_network_denial("push") is not None
    assert git_network_denial("submodule") is not None
    # 本地子命令在任何策略下都放行
    assert git_network_denial("status") is None
    assert git_network_denial("commit") is None
    assert git_network_denial("log") is None


def test_git_safe_config_opens_only_whitelisted_protocols() -> None:
    """allow 时也只放开真实传输协议，`ext::` 永远不在其中。"""
    from app.tools.git_tools import (
        GIT_NETWORK_PROTOCOLS,
        git_allow_protocol_env,
        git_safe_config,
    )

    allow = dict(git_safe_config(GitNetworkPolicy.ALLOW))
    assert allow["protocol.allow"] == "never"
    for name in GIT_NETWORK_PROTOCOLS:
        assert allow[f"protocol.{name}.allow"] == "always", name
    assert "protocol.ext.allow" not in allow
    protocols = git_allow_protocol_env(GitNetworkPolicy.ALLOW).split(":")
    assert "ext" not in protocols
    assert "https" in protocols

    deny = dict(git_safe_config(GitNetworkPolicy.DENY))
    assert deny["protocol.allow"] == "never"
    assert [k for k in deny if k.startswith("protocol.")] == ["protocol.allow"]
    assert git_allow_protocol_env(GitNetworkPolicy.DENY) == ""


def test_git_network_denial_cites_source() -> None:
    """拒绝信息要能告诉用户"去哪儿改"，否则只会撞同一面墙。"""
    set_policy_context(
        {
            "network": "default",
            "credentials": "standard",
            "git_network": "deny",
            "source_git_network": "project",
        }
    )
    reason = git_network_denial("fetch")
    assert reason is not None
    assert "source=project" in reason
    assert "git fetch" in reason
