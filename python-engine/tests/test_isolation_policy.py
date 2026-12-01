"""会话级网络/凭证策略的判定契约。"""

from __future__ import annotations

import pytest

from app.isolation_policy import (
    CredentialPolicy,
    NetworkPolicy,
    credential_tool_denial,
    credential_write_denial,
    is_secret_path,
    network_tool_denial,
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
    assert network_tool_denial("browser_navigate") is not None
    assert network_tool_denial("use_capability") is not None
    assert network_tool_denial("some_mcp_tool", source="mcp") is not None
    assert network_tool_denial("read_file") is None
    assert network_tool_denial("shell_exec") is None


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
