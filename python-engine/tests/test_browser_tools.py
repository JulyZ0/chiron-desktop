"""browser.py 注册契约与 Playwright 后端注入测试。

工具名/参数是模型可见契约，必须与旧版一致；执行后端已从 RPA Hub 换成 Playwright，
这里用 FakeManager 验证参数透传与 fail-loud 语义，不启动真实浏览器。
"""

from __future__ import annotations

import pytest

import app.main  # noqa: F401 — 初始化 app 包，避免循环导入
from app.tools import browser
from app.tools.registry import registry

EXPECTED_TOOLS = {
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
}


class FakeManager:
    """记录调用参数的浏览器替身。"""

    def __init__(self) -> None:
        self.calls: list[tuple[str, str, dict]] = []

    async def _record(self, method: str, owner: str, **kwargs) -> dict:
        self.calls.append((owner, method, kwargs))
        return {"ok": True, "method": method}

    async def navigate(self, owner, url, tab_id=None):
        return await self._record("navigate", owner, url=url, tab_id=tab_id)

    async def click(self, owner, selector, tab_id=None):
        return await self._record("click", owner, selector=selector, tab_id=tab_id)

    async def type_text(self, owner, selector, text, tab_id=None):
        return await self._record("type", owner, selector=selector, text=text, tab_id=tab_id)

    async def read(self, owner, selector, tab_id=None):
        return await self._record("read", owner, selector=selector, tab_id=tab_id)

    async def screenshot(self, owner, *, full_page=False, tab_id=None):
        return await self._record("screenshot", owner, full_page=full_page, tab_id=tab_id)

    async def scroll(self, owner, direction="down", amount=500, tab_id=None):
        return await self._record(
            "scroll", owner, direction=direction, amount=amount, tab_id=tab_id
        )

    async def state(self, owner, tab_id=None):
        return await self._record("state", owner, tab_id=tab_id)

    async def tab_list(self, owner):
        return await self._record("tab_list", owner)

    async def tab_create(self, owner, url=""):
        return await self._record("tab_create", owner, url=url)

    async def tab_switch(self, owner, tab_id):
        return await self._record("tab_switch", owner, tab_id=tab_id)

    async def tab_close(self, owner, tab_id):
        return await self._record("tab_close", owner, tab_id=tab_id)


@pytest.fixture
def fake_manager(monkeypatch):
    manager = FakeManager()
    monkeypatch.setattr(browser, "_manager", manager)
    return manager


def test_all_11_browser_tools_registered():
    registered = {n for n in registry.list_names() if n.startswith("browser_")}
    assert registered == EXPECTED_TOOLS


def test_browser_tool_schemas_have_required_params():
    navigate = registry.get("browser_navigate")
    assert navigate is not None
    assert "url" in navigate.parameters.get("required", [])

    click = registry.get("browser_click")
    assert click is not None
    assert "selector" in click.parameters.get("required", [])

    switch = registry.get("browser_tab_switch")
    assert switch is not None
    assert "tab_id" in switch.parameters.get("required", [])


async def test_navigate_forwards_url(fake_manager):
    result = await browser.browser_navigate("https://example.com")
    assert result["method"] == "navigate"
    assert fake_manager.calls[0][1:] == (
        "navigate",
        {"url": "https://example.com", "tab_id": None},
    )


async def test_click_forwards_selector(fake_manager):
    await browser.browser_click("#submit-btn")
    assert fake_manager.calls[0][2]["selector"] == "#submit-btn"


async def test_type_forwards_selector_and_text(fake_manager):
    await browser.browser_type("#search", "hello world")
    call = fake_manager.calls[0][2]
    assert call["selector"] == "#search"
    assert call["text"] == "hello world"


async def test_screenshot_defaults(fake_manager):
    await browser.browser_screenshot(full_page=True)
    assert fake_manager.calls[0][2]["full_page"] is True


async def test_scroll_params(fake_manager):
    await browser.browser_scroll(direction="up", amount=300)
    call = fake_manager.calls[0][2]
    assert call["direction"] == "up"
    assert call["amount"] == 300


async def test_tab_id_forwarded(fake_manager):
    await browser.browser_navigate("https://example.com", tab_id=7)
    assert fake_manager.calls[0][2]["tab_id"] == 7


async def test_navigate_empty_url_rejected(fake_manager):
    assert "error" in await browser.browser_navigate("")


async def test_navigate_rejects_non_http_scheme(fake_manager):
    for url in ("file:///etc/passwd", "javascript:alert(1)", "data:text/html,x"):
        assert "error" in await browser.browser_navigate(url), url


async def test_click_empty_selector_rejected(fake_manager):
    assert "error" in await browser.browser_click("")


async def test_type_empty_text_rejected(fake_manager):
    assert "error" in await browser.browser_type("#sel", "")


async def test_tab_switch_invalid_id_rejected(fake_manager):
    assert "error" in await browser.browser_tab_switch(0)
    assert "error" in await browser.browser_tab_switch(-1)


async def test_playwright_missing_fails_loud(monkeypatch):
    """未安装 Playwright 时必须明确报错，不返回假成功。"""
    import builtins

    real_import = builtins.__import__

    def _fake_import(name, *args, **kwargs):
        if name.startswith("playwright"):
            raise ImportError("no playwright")
        return real_import(name, *args, **kwargs)

    monkeypatch.setattr(builtins, "__import__", _fake_import)
    manager = browser.BrowserManager()
    with pytest.raises(browser.BrowserUnavailableError, match="playwright is not installed"):
        await manager._ensure_browser()
