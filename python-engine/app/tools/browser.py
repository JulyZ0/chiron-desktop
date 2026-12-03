"""Browser tools backed by Playwright.

旧的 RPA Hub（Chrome 扩展 / `/ws/rpa`）已退役：工具名与参数保持不变，执行后端换成
Playwright。这样浏览器能力不依赖网关的 RPA 桥，桌面端和团队模式走同一套实现。

隔离边界：
- 每个 `tenant:user` 一个独立的 BrowserContext，cookie / storage 不串；
- 默认 headless；Playwright Chromium 未下载时自动回退系统 Chrome/Edge；
- `CHIRON_BROWSER_EXECUTABLE` 指定浏览器，`CHIRON_BROWSER_CDP_URL` 连接现有 CDP；
- `CHIRON_BROWSER_HEADLESS=0` 可让本机调试时显示窗口。

失败语义：Playwright 未安装、浏览器二进制缺失、CDP 连接失败都抛
``BrowserUnavailableError``；工具层不返回“假成功”。
"""

from __future__ import annotations

import asyncio
import base64
import logging
import os
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from app.tools.context import get_tenant_id_int, get_user_id
from app.tools.registry import registry

logger = logging.getLogger(__name__)

_MAX_TEXT = 8000
_MAX_HTML = 20000


class BrowserUnavailableError(RuntimeError):
    """浏览器后端不可用（未安装 / 无浏览器二进制 / CDP 连不上）。"""


def _detect_system_browser() -> str | None:
    """找本机已安装的 Chrome/Edge；找不到返回 None。

    Playwright 自带的 Chromium 未下载时，用它兜底，避免“工具装了但浏览器没装”
    直接不可用。显式 `CHIRON_BROWSER_EXECUTABLE` 优先于这里的探测。
    """
    import shutil

    candidates = [
        os.path.join(os.environ.get("PROGRAMFILES", ""), "Google", "Chrome", "Application", "chrome.exe"),
        os.path.join(os.environ.get("PROGRAMFILES(X86)", ""), "Google", "Chrome", "Application", "chrome.exe"),
        os.path.join(os.environ.get("PROGRAMFILES", ""), "Microsoft", "Edge", "Application", "msedge.exe"),
        os.path.join(os.environ.get("PROGRAMFILES(X86)", ""), "Microsoft", "Edge", "Application", "msedge.exe"),
        os.path.join(os.environ.get("LOCALAPPDATA", ""), "Google", "Chrome", "Application", "chrome.exe"),
    ]
    for candidate in candidates:
        if candidate and os.path.isfile(candidate):
            return candidate
    for name in ("google-chrome", "chromium", "chromium-browser", "microsoft-edge", "msedge"):
        found = shutil.which(name)
        if found:
            return found
    return None


def browser_runtime_status() -> dict[str, object]:
    """浏览器运行时的可观测状态（不启动浏览器，只做能力探测）。

    安装包内置 Chromium 后，用户仍可能因为 PATH/权限/系统策略落到系统浏览器或
    直接不可用。状态接口把“当前会用哪一层、缺什么”说清楚，避免只报一句
    `browser launch failed`。
    """
    try:
        import playwright  # noqa: F401

        playwright_installed = True
    except ImportError:
        playwright_installed = False
    bundled = (os.getenv("PLAYWRIGHT_BROWSERS_PATH") or "").strip()
    bundled_ok = False
    if bundled:
        root = Path(bundled)
        bundled_ok = root.is_dir() and any(root.glob("chromium-*"))
    explicit = (os.getenv("CHIRON_BROWSER_EXECUTABLE") or "").strip()
    cdp = (os.getenv("CHIRON_BROWSER_CDP_URL") or "").strip()
    system = _detect_system_browser()
    if cdp:
        source = "cdp"
    elif explicit:
        source = "explicit"
    elif bundled_ok:
        source = "bundled"
    elif system:
        source = "system"
    else:
        source = "unavailable"
    return {
        "playwright_installed": playwright_installed,
        "source": source,
        "bundled_path": bundled,
        "bundled_available": bundled_ok,
        "system_browser": system or "",
        "explicit_executable": explicit,
        "cdp_url": cdp,
        "available": playwright_installed and source != "unavailable",
        "hint": ""
        if playwright_installed and source != "unavailable"
        else (
            "Playwright 未安装或没有可用浏览器：请重装安装包（内置 Chromium），"
            "或安装系统 Chrome/Edge，或设置 CHIRON_BROWSER_EXECUTABLE/CDP_URL"
        ),
    }


@dataclass
class _Tab:
    id: int
    page: Any


class BrowserManager:
    """进程内 Playwright 浏览器 + 按用户隔离的 context。"""

    def __init__(self) -> None:
        self._pw: Any = None
        self._browser: Any = None
        self._contexts: dict[str, Any] = {}
        self._tabs: dict[str, list[_Tab]] = {}
        self._active: dict[str, int] = {}
        self._next_tab = 1
        self._lock = asyncio.Lock()

    async def _ensure_browser(self) -> Any:
        if self._browser is not None:
            return self._browser
        try:
            from playwright.async_api import async_playwright
        except ImportError as exc:  # pragma: no cover - 环境缺失
            raise BrowserUnavailableError(
                "playwright is not installed; install the browser component "
                "(pip install playwright && python -m playwright install chromium)"
            ) from exc

        self._pw = await async_playwright().start()
        cdp = os.getenv("CHIRON_BROWSER_CDP_URL", "").strip()
        executable = os.getenv("CHIRON_BROWSER_EXECUTABLE", "").strip()
        headless = os.getenv("CHIRON_BROWSER_HEADLESS", "1").strip().lower() not in {
            "0",
            "false",
            "no",
        }
        try:
            if cdp:
                self._browser = await self._pw.chromium.connect_over_cdp(cdp)
            else:
                kwargs: dict[str, Any] = {"headless": headless}
                if executable:
                    # 复用已安装的 Chrome/Edge，避免强制下载 Playwright Chromium。
                    kwargs["executable_path"] = executable
                try:
                    self._browser = await self._pw.chromium.launch(**kwargs)
                except Exception as first:  # noqa: BLE001 — 先尝试 Playwright 自带 Chromium
                    system = None if executable else _detect_system_browser()
                    if system is None:
                        raise
                    try:
                        self._browser = await self._pw.chromium.launch(
                            headless=headless, executable_path=system
                        )
                    except Exception as second:  # noqa: BLE001
                        raise BrowserUnavailableError(
                            f"browser launch failed: {first}; fallback {system}: {second}"
                        ) from second
        except Exception as exc:  # noqa: BLE001 — 统一翻译成可操作错误
            await self._pw.stop()
            self._pw = None
            raise BrowserUnavailableError(
                "browser launch failed: "
                f"{exc}. If the browser binary is missing, run "
                "`python -m playwright install chromium`, or set "
                "CHIRON_BROWSER_CDP_URL to an existing Chrome/Electron CDP endpoint."
            ) from exc
        return self._browser

    async def _context(self, owner: str) -> Any:
        async with self._lock:
            browser = await self._ensure_browser()
            ctx = self._contexts.get(owner)
            if ctx is None:
                ctx = await browser.new_context()
                self._contexts[owner] = ctx
                self._tabs[owner] = []
            return ctx

    async def _tabs_for(self, owner: str) -> list[_Tab]:
        await self._context(owner)
        return self._tabs[owner]

    async def _new_tab(self, owner: str, url: str = "") -> _Tab:
        ctx = await self._context(owner)
        page = await ctx.new_page()
        tab = _Tab(id=self._next_tab, page=page)
        self._next_tab += 1
        self._tabs[owner].append(tab)
        self._active[owner] = tab.id
        if url:
            await page.goto(url, wait_until="domcontentloaded", timeout=30000)
        return tab

    async def _current(self, owner: str, tab_id: int | None = None) -> _Tab:
        tabs = await self._tabs_for(owner)
        if tab_id and tab_id > 0:
            for tab in tabs:
                if tab.id == tab_id:
                    self._active[owner] = tab.id
                    return tab
            raise BrowserUnavailableError(f"tab {tab_id} not found")
        if not tabs:
            return await self._new_tab(owner)
        active = self._active.get(owner)
        for tab in tabs:
            if tab.id == active:
                return tab
        return tabs[-1]

    async def _info(self, owner: str, tab: _Tab) -> dict[str, Any]:
        try:
            title = await tab.page.title()
        except Exception:  # noqa: BLE001 — 页面可能已关闭
            title = ""
        return {
            "tab_id": tab.id,
            "url": getattr(tab.page, "url", ""),
            "title": title,
            "active": self._active.get(owner) == tab.id,
        }

    async def navigate(
        self, owner: str, url: str, tab_id: int | None = None
    ) -> dict[str, Any]:
        tab = await self._current(owner, tab_id)
        resp = await tab.page.goto(url, wait_until="domcontentloaded", timeout=30000)
        return {
            **await self._info(owner, tab),
            "status": getattr(resp, "status", 0) if resp is not None else 0,
        }

    async def click(
        self, owner: str, selector: str, tab_id: int | None = None
    ) -> dict[str, Any]:
        tab = await self._current(owner, tab_id)
        await tab.page.locator(selector).first.click(timeout=15000)
        return {"ok": True, **await self._info(owner, tab)}

    async def type_text(
        self, owner: str, selector: str, text: str, tab_id: int | None = None
    ) -> dict[str, Any]:
        tab = await self._current(owner, tab_id)
        await tab.page.locator(selector).first.fill(text, timeout=15000)
        return {"ok": True, **await self._info(owner, tab)}

    async def read(
        self, owner: str, selector: str, tab_id: int | None = None
    ) -> dict[str, Any]:
        tab = await self._current(owner, tab_id)
        locator = tab.page.locator(selector).first
        text = await locator.inner_text(timeout=15000)
        html = await locator.inner_html(timeout=15000)
        return {
            "text": text[:_MAX_TEXT],
            "html": html[:_MAX_HTML],
            "truncated": len(text) > _MAX_TEXT or len(html) > _MAX_HTML,
            **await self._info(owner, tab),
        }

    async def screenshot(
        self, owner: str, *, full_page: bool = False, tab_id: int | None = None
    ) -> dict[str, Any]:
        tab = await self._current(owner, tab_id)
        data = await tab.page.screenshot(full_page=full_page, type="png")
        return {
            "mime": "image/png",
            "bytes": len(data),
            "image_base64": base64.b64encode(data).decode("ascii"),
            **await self._info(owner, tab),
        }

    async def scroll(
        self,
        owner: str,
        direction: str = "down",
        amount: int = 500,
        tab_id: int | None = None,
    ) -> dict[str, Any]:
        tab = await self._current(owner, tab_id)
        dx = dy = 0
        if direction == "down":
            dy = amount
        elif direction == "up":
            dy = -amount
        elif direction == "right":
            dx = amount
        elif direction == "left":
            dx = -amount
        else:
            return {"error": "direction must be up/down/left/right"}
        await tab.page.evaluate("([x, y]) => window.scrollBy(x, y)", [dx, dy])
        return {
            "ok": True,
            "direction": direction,
            "amount": amount,
            **await self._info(owner, tab),
        }

    async def state(self, owner: str, tab_id: int | None = None) -> dict[str, Any]:
        tab = await self._current(owner, tab_id)
        try:
            text = await tab.page.locator("body").inner_text(timeout=5000)
        except Exception:  # noqa: BLE001 — 页面无 body / 已关闭
            text = ""
        return {
            "text": text[:_MAX_TEXT],
            "truncated": len(text) > _MAX_TEXT,
            **await self._info(owner, tab),
        }

    async def tab_list(self, owner: str) -> dict[str, Any]:
        tabs = self._tabs.get(owner)
        if not tabs:
            return {"tabs": []}
        return {"tabs": [await self._info(owner, tab) for tab in tabs]}

    async def tab_create(self, owner: str, url: str = "") -> dict[str, Any]:
        tab = await self._new_tab(owner, url)
        return await self._info(owner, tab)

    async def tab_switch(self, owner: str, tab_id: int) -> dict[str, Any]:
        tab = await self._current(owner, tab_id)
        try:
            await tab.page.bring_to_front()
        except Exception:  # noqa: BLE001 — headless 下可能不支持
            pass
        return await self._info(owner, tab)

    async def tab_close(self, owner: str, tab_id: int) -> dict[str, Any]:
        tabs = await self._tabs_for(owner)
        target = next((tab for tab in tabs if tab.id == tab_id), None)
        if target is None:
            raise BrowserUnavailableError(f"tab {tab_id} not found")
        await target.page.close()
        self._tabs[owner] = [tab for tab in tabs if tab.id != tab_id]
        if self._active.get(owner) == tab_id:
            self._active[owner] = self._tabs[owner][-1].id if self._tabs[owner] else 0
        return {"closed": tab_id, "active": self._active.get(owner, 0)}


_manager: BrowserManager | None = None


def _owner() -> str:
    tenant = get_tenant_id_int()
    user = get_user_id()
    return f"{tenant}:{user}" if tenant or user else "local"


def _validate_url(url: str) -> str | None:
    """只允许 http/https；阻止 file/javascript/data 等本地/脚本路径。"""
    from urllib.parse import urlparse

    if urlparse(url).scheme.lower() not in ("http", "https"):
        return "only http/https URLs are allowed"
    return None


def _mgr() -> BrowserManager:
    global _manager
    if _manager is None:
        _manager = BrowserManager()
    return _manager


def bind_manager(manager: BrowserManager | None) -> None:
    """测试注入点；生产使用进程内单例。"""
    global _manager
    _manager = manager


# ── 工具实现（工具名/参数保持旧契约） ─────────────────────────


async def browser_navigate(url: str, tab_id: int | None = None) -> dict[str, Any]:
    if not url:
        return {"error": "url is required"}
    invalid = _validate_url(url)
    if invalid:
        return {"error": invalid}
    return await _mgr().navigate(_owner(), url, tab_id)


async def browser_click(selector: str, tab_id: int | None = None) -> dict[str, Any]:
    if not selector:
        return {"error": "selector is required"}
    return await _mgr().click(_owner(), selector, tab_id)


async def browser_type(
    selector: str, text: str, tab_id: int | None = None
) -> dict[str, Any]:
    if not selector or not text:
        return {"error": "selector and text are required"}
    return await _mgr().type_text(_owner(), selector, text, tab_id)


async def browser_read(selector: str, tab_id: int | None = None) -> dict[str, Any]:
    if not selector:
        return {"error": "selector is required"}
    return await _mgr().read(_owner(), selector, tab_id)


async def browser_screenshot(
    tab_id: int | None = None, full_page: bool = False
) -> dict[str, Any]:
    return await _mgr().screenshot(_owner(), full_page=full_page, tab_id=tab_id)


async def browser_scroll(
    direction: str = "down", amount: int = 500, tab_id: int | None = None
) -> dict[str, Any]:
    return await _mgr().scroll(_owner(), direction, amount, tab_id)


async def browser_get_state(tab_id: int | None = None) -> dict[str, Any]:
    return await _mgr().state(_owner(), tab_id)


async def browser_tab_list() -> dict[str, Any]:
    return await _mgr().tab_list(_owner())


async def browser_tab_create(
    url: str = "", tab_id: int | None = None
) -> dict[str, Any]:
    if url:
        invalid = _validate_url(url)
        if invalid:
            return {"error": invalid}
    return await _mgr().tab_create(_owner(), url)


async def browser_tab_switch(tab_id: int) -> dict[str, Any]:
    if not tab_id or tab_id <= 0:
        return {"error": "tabId is required"}
    return await _mgr().tab_switch(_owner(), tab_id)


async def browser_tab_close(tab_id: int) -> dict[str, Any]:
    if not tab_id or tab_id <= 0:
        return {"error": "tabId is required"}
    return await _mgr().tab_close(_owner(), tab_id)


# ── 注册（11 个工具，名称/顺序与旧契约一致） ──────────────────

_TOOL_DEFS: list[tuple[str, str, dict[str, Any], list[str], Any]] = [
    (
        "browser_navigate",
        "Navigate to a URL",
        {"url": {"type": "string"}, "tab_id": {"type": "integer"}},
        ["url"],
        browser_navigate,
    ),
    (
        "browser_click",
        "Click an element by selector",
        {"selector": {"type": "string"}, "tab_id": {"type": "integer"}},
        ["selector"],
        browser_click,
    ),
    (
        "browser_type",
        "Type text into an element",
        {
            "selector": {"type": "string"},
            "text": {"type": "string"},
            "tab_id": {"type": "integer"},
        },
        ["selector", "text"],
        browser_type,
    ),
    (
        "browser_read",
        "Read element text/attributes",
        {"selector": {"type": "string"}, "tab_id": {"type": "integer"}},
        ["selector"],
        browser_read,
    ),
    (
        "browser_screenshot",
        "Take a page screenshot",
        {
            "tab_id": {"type": "integer"},
            "full_page": {"type": "boolean", "default": False},
        },
        [],
        browser_screenshot,
    ),
    (
        "browser_scroll",
        "Scroll the page",
        {
            "direction": {"type": "string", "default": "down"},
            "amount": {"type": "integer", "default": 500},
            "tab_id": {"type": "integer"},
        },
        [],
        browser_scroll,
    ),
    (
        "browser_get_state",
        "Get current page state",
        {"tab_id": {"type": "integer"}},
        [],
        browser_get_state,
    ),
    ("browser_tab_list", "List open tabs", {}, [], browser_tab_list),
    (
        "browser_tab_create",
        "Create a new tab",
        {"url": {"type": "string"}},
        [],
        browser_tab_create,
    ),
    (
        "browser_tab_switch",
        "Switch to a tab",
        {"tab_id": {"type": "integer"}},
        ["tab_id"],
        browser_tab_switch,
    ),
    (
        "browser_tab_close",
        "Close a tab",
        {"tab_id": {"type": "integer"}},
        ["tab_id"],
        browser_tab_close,
    ),
]

for _name, _desc, _props, _required, _handler in _TOOL_DEFS:
    registry.register(
        name=_name,
        description=_desc,
        parameters={"type": "object", "properties": _props, "required": _required},
        handler=_handler,
    )
