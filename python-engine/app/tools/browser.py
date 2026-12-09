from __future__ import annotations

import asyncio
import base64
import json
import logging
import os
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Protocol
from urllib.parse import urlsplit

from app.isolation_policy import (
    browser_url_denial,
    fail_closed_browser_url_denial,
    policy_from_context,
    request_url_denial,
)
from app.tools.context import get_tenant_id_int, get_user_id
from app.tools.registry import registry

logger = logging.getLogger(__name__)

_MAX_TEXT = 8000
_MAX_HTML = 20000


class BrowserUnavailableError(RuntimeError):
    pass


def _refuse_external_executable(requested: str) -> BrowserUnavailableError:
    return BrowserUnavailableError(
        "browser backend rejected: external browsers are not supported "
        f"(requested executable: {requested}). External Chrome/Edge runs outside this "
        "process, so partition isolation, the offline webRequest gate and action "
        "highlighting cannot be enforced on it. Use the bundled Playwright Chromium "
        "(`python -m playwright install chromium`), or set CHIRON_BROWSER_CDP_URL to "
        "this app's embedded view endpoint."
    )


def _no_view_page_message() -> str:
    return (
        "no browser view page to attach to: open the browser panel in the desktop app "
        "first, then retry."
    )


def _single_view_message() -> str:
    return (
        "the desktop client exposes a single browser view per session, so "
        "browser_tab_create is not supported there; use browser_navigate to open "
        "another page in the same view."
    )


def browser_runtime_status() -> dict[str, object]:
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
    cdp = (os.getenv("CHIRON_BROWSER_CDP_URL") or "").strip()
    rejected = (os.getenv("CHIRON_BROWSER_EXECUTABLE") or "").strip()
    if cdp:
        source = "cdp"
    elif bundled_ok:
        source = "bundled"
    else:
        source = "unavailable"
    available = playwright_installed and source != "unavailable"
    if available:
        hint = ""
    elif rejected:
        hint = (
            "不支持外部浏览器（不受本进程控制，隔离与禁网都无法生效）："
            "请清除 CHIRON_BROWSER_EXECUTABLE，并重装安装包（内置 Chromium）"
        )
    else:
        hint = (
            "Playwright 未安装或内置 Chromium 缺失：请重装安装包，"
            "或执行 `python -m playwright install chromium`"
        )
    return {
        "playwright_installed": playwright_installed,
        "source": source,
        "bundled_path": bundled,
        "bundled_available": bundled_ok,
        "system_browser": "",
        "explicit_executable": rejected,
        "cdp_url": cdp,
        "available": available,
        "hint": hint,
    }


def _page_url(page: Any) -> str:
    try:
        return str(getattr(page, "url", "") or "")
    except Exception:  # noqa: BLE001 — 页面可能在读的瞬间被关掉
        return ""


def _is_app_shell(page: Any) -> bool:
    url = _page_url(page)
    if url.lower().startswith("file:"):
        return True
    dev_url = (os.getenv("CHIRON_DEV_URL") or "").strip()
    if not dev_url:
        return False
    try:
        page_parts = urlsplit(url)
        dev_parts = urlsplit(dev_url)
    except ValueError:
        return False
    return bool(
        page_parts.scheme
        and page_parts.netloc
        and page_parts.scheme == dev_parts.scheme
        and page_parts.netloc == dev_parts.netloc
    )


@dataclass
class _Tab:
    id: int
    page: Any


class BrowserManager:

    def __init__(self) -> None:
        self._pw: Any = None
        self._browser: Any = None
        self._contexts: dict[str, Any] = {}
        self._tabs: dict[str, list[_Tab]] = {}
        self._active: dict[str, int] = {}
        self._next_tab = 1
        self._lock = asyncio.Lock()
        self._cdp_attached = False
        self._offline = True
        self._routed: set[int] = set()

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
        headless = os.getenv("CHIRON_BROWSER_HEADLESS", "1").strip().lower() not in {
            "0",
            "false",
            "no",
        }
        requested = os.getenv("CHIRON_BROWSER_EXECUTABLE", "").strip()
        if requested:
            await self._pw.stop()
            self._pw = None
            raise _refuse_external_executable(requested)

        try:
            if cdp:
                try:
                    self._browser = await self._pw.chromium.connect_over_cdp(cdp)
                    self._cdp_attached = True
                except Exception as cdp_exc:  # noqa: BLE001 — 降级而非失败
                    logger.warning(
                        "browser: CDP %s 连接失败，回退到内置 Chromium：%s", cdp, cdp_exc
                    )
                    cdp = ""
                    self._browser = None
            if not cdp:
                self._browser = await self._pw.chromium.launch(headless=headless)
        except BrowserUnavailableError:
            await self._pw.stop()
            self._pw = None
            raise
        except Exception as exc:  # noqa: BLE001 — 统一翻译成可操作错误
            await self._pw.stop()
            self._pw = None
            raise BrowserUnavailableError(
                "browser launch failed: "
                f"{exc}. The bundled Chromium is missing; run "
                "`python -m playwright install chromium`, or set "
                "CHIRON_BROWSER_CDP_URL to this app's embedded view endpoint. "
                "External Chrome/Edge is deliberately not used: policy gates cannot "
                "be enforced on a browser this process does not control."
            ) from exc
        return self._browser

    def _sync_policy(self) -> None:
        try:
            self._offline = policy_from_context().offline
        except Exception:  # noqa: BLE001 — 判定期异常按最严口径兜底
            logger.error("browser policy sync failed; assuming offline", exc_info=True)
            self._offline = True

    async def _install_request_guard(self, ctx: Any) -> None:
        key = id(ctx)
        if key in self._routed:
            return
        route = getattr(ctx, "route", None)
        if route is None:
            return
        self._routed.add(key)

        async def _on_route(route_ctx: Any) -> None:
            request = getattr(route_ctx, "request", None)
            url = str(getattr(request, "url", "") or "")
            denial: str | None = None
            if self._offline:
                try:
                    denial = request_url_denial(url)
                except Exception:  # noqa: BLE001 — 判定期异常按最严口径兜底
                    logger.error("browser request gate crashed: %s", url[:200], exc_info=True)
                    denial = "isolation_network_denied: request gate failed (fails closed)"
            if denial:
                logger.warning("offline policy blocked browser sub-request: %s", url[:200])
                await route_ctx.abort()
                return
            await route_ctx.continue_()

        try:
            await route("**/*", _on_route)
        except Exception:  # noqa: BLE001 — 老版本/特殊后端可能不支持
            logger.error("browser request guard could not be installed", exc_info=True)

        ws_route = getattr(ctx, "route_web_socket", None)
        if ws_route is not None:

            async def _on_ws(ws: Any) -> None:
                url = str(getattr(ws, "url", "") or "")
                if self._offline:
                    denial: str | None
                    try:
                        denial = request_url_denial(url)
                    except Exception:  # noqa: BLE001
                        denial = "isolation_network_denied: ws gate failed (fails closed)"
                        logger.error("browser ws gate crashed: %s", url[:200], exc_info=True)
                    if denial:
                        logger.warning("offline policy blocked browser websocket: %s", url[:200])
                        await ws.close()
                        return
                await ws.connect_to_server()

            try:
                await ws_route("**/*", _on_ws)
            except Exception:  # noqa: BLE001 — 版本差异
                logger.debug("route_web_socket unavailable", exc_info=True)

    async def _context(self, owner: str) -> Any:
        async with self._lock:
            self._sync_policy()
            browser = await self._ensure_browser()
            ctx = self._contexts.get(owner)
            if ctx is None:
                ctx = await self._adopt_or_create_context(browser)
                self._contexts[owner] = ctx
                self._tabs[owner] = []
            await self._install_request_guard(ctx)
            return ctx

    async def _adopt_or_create_context(self, browser: Any) -> Any:
        existing = list(getattr(browser, "contexts", []) or [])
        if existing:
            return existing[0]
        return await browser.new_context()

    async def _tabs_for(self, owner: str) -> list[_Tab]:
        await self._context(owner)
        return self._tabs[owner]

    def _adoptable_pages(self, ctx: Any) -> list[Any]:
        taken = {id(tab.page) for tabs in self._tabs.values() for tab in tabs}
        pages: list[Any] = []
        for page in list(getattr(ctx, "pages", []) or []):
            if id(page) in taken or _is_app_shell(page):
                continue
            pages.append(page)
        return pages

    async def _new_tab(self, owner: str, url: str = "") -> _Tab:
        ctx = await self._context(owner)
        page = None
        if self._cdp_attached:
            candidates = self._adoptable_pages(ctx)
            if not candidates:
                if self._tabs.get(owner):
                    raise BrowserUnavailableError(_single_view_message())
                raise BrowserUnavailableError(_no_view_page_message())
            loaded = [
                p
                for p in candidates
                if _page_url(p) and not _page_url(p).startswith("about:")
            ]
            page = (loaded or candidates)[0]
        if page is None:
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
        if not self._cdp_attached:
            await target.page.close()
        self._tabs[owner] = [tab for tab in tabs if tab.id != tab_id]
        if self._active.get(owner) == tab_id:
            self._active[owner] = self._tabs[owner][-1].id if self._tabs[owner] else 0
        return {"closed": tab_id, "active": self._active.get(owner, 0)}


    async def close(self) -> None:
        async with self._lock:
            browser = self._browser
            self._browser = None
            self._contexts.clear()
            self._tabs.clear()
            self._active.clear()
            cdp_attached = self._cdp_attached
            self._cdp_attached = False

            if browser is not None and not cdp_attached:
                try:
                    await browser.close()
                except Exception:  # noqa: BLE001 — 退出路径，关不掉也不该阻断清理
                    logger.debug("browser close failed", exc_info=True)
            if self._pw is not None:
                try:
                    await self._pw.stop()
                except Exception:  # noqa: BLE001
                    logger.debug("playwright stop failed", exc_info=True)
                self._pw = None


class BrowserBackend(Protocol):

    async def navigate(
        self, owner: str, url: str, tab_id: int | None = None
    ) -> dict[str, Any]: ...

    async def click(
        self, owner: str, selector: str, tab_id: int | None = None
    ) -> dict[str, Any]: ...

    async def type_text(
        self, owner: str, selector: str, text: str, tab_id: int | None = None
    ) -> dict[str, Any]: ...

    async def read(
        self, owner: str, selector: str, tab_id: int | None = None
    ) -> dict[str, Any]: ...

    async def screenshot(
        self, owner: str, *, full_page: bool = False, tab_id: int | None = None
    ) -> dict[str, Any]: ...

    async def scroll(
        self, owner: str, direction: str = "down", amount: int = 500, tab_id: int | None = None
    ) -> dict[str, Any]: ...

    async def state(self, owner: str, tab_id: int | None = None) -> dict[str, Any]: ...

    async def tab_list(self, owner: str) -> dict[str, Any]: ...

    async def tab_create(self, owner: str, url: str = "") -> dict[str, Any]: ...

    async def tab_switch(self, owner: str, tab_id: int) -> dict[str, Any]: ...

    async def tab_close(self, owner: str, tab_id: int) -> dict[str, Any]: ...

    async def close(self) -> None: ...


_manager: BrowserManager | None = None


_device_project: str = ""


def set_device_project(project_id: str) -> None:
    global _device_project
    _device_project = str(project_id or "").strip()


def _mgr() -> BrowserBackend:
    global _manager
    if _device_project:
        from app.config import settings
        from app.tools.browser_device import DeviceBrowserBackend

        base = str(getattr(settings, "gateway_internal_url", "") or "")
        token = str(getattr(settings, "internal_token", "") or "")
        if base and token:
            return DeviceBrowserBackend(base, token, _device_project)
        raise BrowserUnavailableError(
            "device browser backend is not configured: gateway_internal_url / "
            "internal_token must be set for client-owned projects"
        )
    if _manager is None:
        _manager = BrowserManager()
    return _manager


def _owner() -> str:
    tenant = get_tenant_id_int()
    user = get_user_id()
    return f"{tenant}:{user}" if tenant or user else "local"


def _validate_url(url: str) -> str | None:
    from urllib.parse import urlparse

    if urlparse(url).scheme.lower() not in ("http", "https"):
        return "only http/https URLs are allowed"
    return None


def bind_manager(manager: BrowserManager | None) -> None:
    global _manager
    _manager = manager




def _redirect_denial(result: dict[str, Any], tool_name: str) -> dict[str, Any] | None:
    url = result.get("url")
    if not isinstance(url, str) or not url:
        return None
    scheme = url.split(":", 1)[0].strip().lower() if ":" in url else ""
    if scheme not in ("http", "https"):
        return None
    denial = _url_denial(url, tool_name)
    if not denial:
        return None
    return {
        "error": denial,
        "error_code": "isolation_network_denied",
        "tool": tool_name,
        "url": url,
        "navigated": True,
        "hint": (
            "the page navigated to a restricted address after this action; "
            "its content was not returned"
        ),
    }


def _url_denial(url: str, tool_name: str) -> str | None:
    try:
        return browser_url_denial(url, tool_name=tool_name)
    except Exception:  # noqa: BLE001 — 判定期异常按最严口径兜底
        logger.error("browser url policy gate crashed for %s", tool_name, exc_info=True)
        return fail_closed_browser_url_denial(url, tool_name=tool_name)



_HIGHLIGHT_TIMEOUT = 0.2


async def _notify_highlight(action: str, *, selector: str = "", label: str = "") -> None:
    url = (os.getenv("CHIRON_BROWSER_HIGHLIGHT_URL") or "").strip()
    token = (os.getenv("CHIRON_BROWSER_HIGHLIGHT_TOKEN") or "").strip()
    if not url or not token:
        return
    payload = json.dumps(
        {"token": token, "action": action, "selector": selector, "label": label}
    ).encode("utf-8")
    try:
        import urllib.request

        req = urllib.request.Request(
            f"{url}/highlight",
            data=payload,
            headers={"content-type": "application/json"},
            method="POST",
        )
        await asyncio.to_thread(
            urllib.request.urlopen, req, timeout=_HIGHLIGHT_TIMEOUT
        )
    except Exception:  # noqa: BLE001 — 旁路：任何失败都不影响工具结果
        logger.debug("browser highlight notify failed", exc_info=True)


async def browser_navigate(url: str, tab_id: int | None = None) -> dict[str, Any]:
    if not url:
        return {"error": "url is required"}
    invalid = _validate_url(url)
    if invalid:
        return {"error": invalid}
    denial = _url_denial(url, "browser_navigate")
    if denial:
        return {"error": denial, "error_code": "isolation_network_denied", "tool": "browser_navigate"}
    await _notify_highlight("navigate", label=url)
    result = await _mgr().navigate(_owner(), url, tab_id)
    return _redirect_denial(result, "browser_navigate") or result


async def browser_click(selector: str, tab_id: int | None = None) -> dict[str, Any]:
    if not selector:
        return {"error": "selector is required"}
    await _notify_highlight("click", selector=selector, label="点击")
    result = await _mgr().click(_owner(), selector, tab_id)
    return _redirect_denial(result, "browser_click") or result


async def browser_type(
    selector: str, text: str, tab_id: int | None = None
) -> dict[str, Any]:
    if not selector or not text:
        return {"error": "selector and text are required"}
    await _notify_highlight("type", selector=selector, label="输入")
    result = await _mgr().type_text(_owner(), selector, text, tab_id)
    return _redirect_denial(result, "browser_type") or result


async def browser_read(selector: str, tab_id: int | None = None) -> dict[str, Any]:
    if not selector:
        return {"error": "selector is required"}
    result = await _mgr().read(_owner(), selector, tab_id)
    return _redirect_denial(result, "browser_read") or result


async def browser_screenshot(
    tab_id: int | None = None, full_page: bool = False
) -> dict[str, Any]:
    result = await _mgr().screenshot(_owner(), full_page=full_page, tab_id=tab_id)
    return _redirect_denial(result, "browser_screenshot") or result


async def browser_scroll(
    direction: str = "down", amount: int = 500, tab_id: int | None = None
) -> dict[str, Any]:
    await _notify_highlight("scroll", label=f"滚动 {direction}")
    result = await _mgr().scroll(_owner(), direction, amount, tab_id)
    return _redirect_denial(result, "browser_scroll") or result


async def browser_get_state(tab_id: int | None = None) -> dict[str, Any]:
    result = await _mgr().state(_owner(), tab_id)
    return _redirect_denial(result, "browser_get_state") or result


async def browser_tab_list() -> dict[str, Any]:
    return await _mgr().tab_list(_owner())


async def browser_tab_create(
    url: str = "", tab_id: int | None = None
) -> dict[str, Any]:
    if url:
        invalid = _validate_url(url)
        if invalid:
            return {"error": invalid}
        denial = _url_denial(url, "browser_tab_create")
        if denial:
            return {
                "error": denial,
                "error_code": "isolation_network_denied",
                "tool": "browser_tab_create",
            }
    return await _mgr().tab_create(_owner(), url)


async def browser_tab_switch(tab_id: int) -> dict[str, Any]:
    if not tab_id or tab_id <= 0:
        return {"error": "tabId is required"}
    return await _mgr().tab_switch(_owner(), tab_id)


async def browser_tab_close(tab_id: int) -> dict[str, Any]:
    if not tab_id or tab_id <= 0:
        return {"error": "tabId is required"}
    return await _mgr().tab_close(_owner(), tab_id)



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
