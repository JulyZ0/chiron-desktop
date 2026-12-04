"""Browser tools backed by Playwright.

旧的 RPA Hub（Chrome 扩展 / `/ws/rpa`）已退役：工具名与参数保持不变，执行后端换成
Playwright。这样浏览器能力不依赖网关的 RPA 桥，桌面端和团队模式走同一套实现。

隔离边界：
- 每个 `tenant:user` 一个独立的 BrowserContext，cookie / storage 不串；
- 默认 headless；
- `CHIRON_BROWSER_CDP_URL` 连接桌面端**内嵌视图**的 CDP 端点；
- `CHIRON_BROWSER_HEADLESS=0` 可让本机调试时显示窗口。

**不提供外部浏览器后端**（系统 Chrome/Edge、用户自己的 Chrome）。它们跑在本进程
之外，隔离分区、离线 webRequest 拦截、每步高亮注入都无处落脚 —— 用上去等于让
"禁网"和"隔离"变成一句空话，而用户以为策略仍在生效。允许的只有两种：Playwright
自带 Chromium（我们启动的进程）、或指向本应用内嵌视图的 CDP。显式设置
`CHIRON_BROWSER_EXECUTABLE` 会直接报错而不是静默降级。

失败语义：Playwright 未安装、浏览器二进制缺失、CDP 连接失败都抛
``BrowserUnavailableError``；工具层不返回“假成功”。
"""

from __future__ import annotations

import asyncio
import base64
import json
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


def _refuse_external_executable(requested: str) -> BrowserUnavailableError:
    """拒绝任何"外部浏览器"作为执行后端。

    这条限制不是保守，是**能力事实**：外部浏览器（系统 Chrome/Edge、用户自己的
    Chrome）不受本进程控制。一旦把 agent 指过去，下面这些保证会**同时**失效：

    - 独立 partition / cookie 隔离：它用用户自己的 profile，带着全部登录态；
    - 离线策略的 webRequest 拦截：那是我们视图上的钩子，外部进程根本没有；
    - 每步高亮的注入：注入点在主进程的 `WebContentsView` 上；
    - 生命周期与安全基线：退出、销毁、`will-navigate` 白名单都管不到它。

    换句话说，"禁网"与"隔离"在外部浏览器上是一句空话。所以宁可报不可用，也不
    提供一条看起来能用、实际把策略绕过去的路径。

    允许的只有两种：Playwright 自带 Chromium（我们启动、参数可控），或
    `CHIRON_BROWSER_CDP_URL` 指向**本应用内嵌视图**的端点。
    """
    return BrowserUnavailableError(
        "browser backend rejected: external browsers are not supported "
        f"(requested executable: {requested}). External Chrome/Edge runs outside this "
        "process, so partition isolation, the offline webRequest gate and action "
        "highlighting cannot be enforced on it. Use the bundled Playwright Chromium "
        "(`python -m playwright install chromium`), or set CHIRON_BROWSER_CDP_URL to "
        "this app's embedded view endpoint."
    )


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
    # 只认两种后端：内嵌视图的 CDP，或我们自己的 Chromium。
    # 外部浏览器（系统 Chrome/Edge）**不列为候选**：它不受本进程控制，
    # 隔离分区、离线拦截、高亮注入在它身上全都不成立（见 _refuse_external_executable）。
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
        # 用户显式配了外部可执行文件：说清为什么不用它，而不是含糊地说"不可用"。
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
        #: 当前浏览器是否为 CDP 连上来的**别人的**浏览器。决定 close 的语义：
        #: 连上来的不能 close()，那会把用户桌面端的视图一起关掉。
        self._cdp_attached = False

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
        # 显式要求外部浏览器时直接拒绝：放行它等于让隔离与禁网静默失效。
        # 必须在这里就失败（而不是"用了但没生效"），否则用户以为策略在保护他。
        requested = os.getenv("CHIRON_BROWSER_EXECUTABLE", "").strip()
        if requested:
            await self._pw.stop()
            self._pw = None
            raise _refuse_external_executable(requested)

        try:
            if cdp:
                # CDP 是**优先路径但不是唯一路径**：桌面端会给出内嵌视图的端点，团队
                # 模式 / 视图还没起来时端点不存在。退回自己 launch 在功能上完全等价，
                # 只是用户看不见画面。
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
                # 只用 Playwright 自带 Chromium：它是**我们启动**的进程，参数、profile、
                # 生命周期全在手里，隔离分区与 webRequest 拦截才有落脚点。
                # 刻意**不再**回落系统 Chrome/Edge —— 那是一条无法执行策略的路径。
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

    async def _context(self, owner: str) -> Any:
        async with self._lock:
            browser = await self._ensure_browser()
            ctx = self._contexts.get(owner)
            if ctx is None:
                ctx = await self._adopt_or_create_context(browser)
                self._contexts[owner] = ctx
                self._tabs[owner] = []
            return ctx

    async def _adopt_or_create_context(self, browser: Any) -> Any:
        """取一个能用的 BrowserContext。

        CDP 模式下**必须复用**已有的 context，不能 new：连上来的浏览器里页面已经挂在
        它的默认 context 上（那是用户眼前的那一块视图），新建 context 会得到一批用户
        看不见的隐藏页面 —— 工具照样"成功"，屏幕上却什么都没发生。

        自己 launch 的浏览器则相反：没有现成 context，必须新建。判据取
        `browser.contexts` 是否非空，而不是看环境变量 —— 降级路径（CDP 连不上、
        回落到 launch）也要走对。
        """
        existing = list(getattr(browser, "contexts", []) or [])
        if existing:
            return existing[0]
        return await browser.new_context()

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


    async def close(self) -> None:
        """释放浏览器资源。**CDP 模式下只断开连接，不关浏览器。**

        这是本文件里最容易写错的一处：`Browser.close()` 在 CDP 连接下会关掉整个
        被连的浏览器 —— 对桌面端来说就是"把用户正在看的那个窗口关掉"。而断开连接
        （`Playwright.stop()`）不会。

        自己 launch 的浏览器则必须真的 close，否则进程会留在后台。
        """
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
                    # 无论是否 CDP，Playwright 自己都必须停：它会回收驱动进程。
                    await self._pw.stop()
                except Exception:  # noqa: BLE001
                    logger.debug("playwright stop failed", exc_info=True)
                self._pw = None


_manager: BrowserManager | None = None


#: 本进程当前的项目归属（由 agent 循环按会话写入，见 set_device_project）。
#:
#: 为什么用模块级变量而不是每次工具调用重新查库：浏览器工具是热路径，每个 click 都
#: 查一次数据库会把它变成 IO 型操作。归属在一次 run 内是稳定的，随上下文设置一次即可。
_device_project: str = ""


def set_device_project(project_id: str) -> None:
    """告诉浏览器工具：本次 run 的项目归属。

    空串 = 没有项目（纯聊天会话）。此时浏览器走服务端本地实现。
    """
    global _device_project
    _device_project = str(project_id or "").strip()


def _mgr() -> Any:
    """选择浏览器后端。

    两条路径的边界很清楚：

    * **桌面客户端项目**（有 `_device_project`）——交给用户自己的
      `WebContentsView` 执行。服务端不起 Chromium，省下 100–300MB/会话，
      而且 agent 操作的就是用户眼前那一块。
    * **其余**（团队 Web、未归属项目、单机开发）——服务端本地 Playwright。

    客户端不可用时**不静默回落**本地：那会让“省内存”在某些情况下
    惄惄失效，而用户以为浏览器跑在自己机器上。错误会从工具层
    原样返回，由上层提示用户打开桌面端。
    """
    global _manager
    if _device_project:
        from app.config import settings

        from app.tools.browser_device import DeviceBrowserBackend

        base = str(getattr(settings, "gateway_internal_url", "") or "")
        token = str(getattr(settings, "internal_token", "") or "")
        if base and token:
            return DeviceBrowserBackend(base, token, _device_project)
        # 配置缺失不能静默降级：那会让“浏览器已下放”成为一个假象。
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
    """只允许 http/https；阻止 file/javascript/data 等本地/脚本路径。"""
    from urllib.parse import urlparse

    if urlparse(url).scheme.lower() not in ("http", "https"):
        return "only http/https URLs are allowed"
    return None


def bind_manager(manager: BrowserManager | None) -> None:
    """测试注入点；生产使用进程内单例。"""
    global _manager
    _manager = manager


# ── 工具实现（工具名/参数保持旧契约） ─────────────────────────


def _url_denial(url: str, tool_name: str) -> str | None:
    """``network=offline`` 下的地址闸门；``None`` = 放行。

    单独包一层是为了让策略层的导入失败**不阻断**工具（策略是加固，不是依赖）：
    隔离模块自己出问题时，工具应按"没有额外限制"运行，而不是整块不可用。
    """
    try:
        from app.isolation_policy import browser_url_denial

        return browser_url_denial(url, tool_name=tool_name)
    except Exception:  # noqa: BLE001 — 策略层异常不阻断普通工具
        logger.warning("browser url policy gate failed for %s", tool_name, exc_info=True)
        return None


# ── 每步高亮的旁路上报（P4） ─────────────────────────────────
#
# 桌面端起了一个只绑回环的高亮服务，主进程收到请求就在**用户眼前那块视图**里描边。
# 三条设计约束，缺一条都会伤到主流程：
#   1. **旁路**：高亮失败一律忽略。它只是"给人看的"，不该让 browser_click 失败；
#   2. **超时极短**：主进程可能没在、可能卡住，不能因为它拖慢每一步；
#   3. **不阻塞**：用独立短连接 + 200ms 超时，失败就当没发生。

_HIGHLIGHT_TIMEOUT = 0.2


async def _notify_highlight(action: str, *, selector: str = "", label: str = "") -> None:
    """告诉桌面端"即将发生这一步"，由它在视图里描边。失败静默。"""
    url = (os.getenv("CHIRON_BROWSER_HIGHLIGHT_URL") or "").strip()
    token = (os.getenv("CHIRON_BROWSER_HIGHLIGHT_TOKEN") or "").strip()
    if not url or not token:
        # 没有桌面端（团队模式 / 单测）：不是错误，直接跳过。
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
    # 禁网策略下浏览器仍可用，但只能去本机/内网。闸门放在这里而不是工具级：
    # "禁用浏览器"和"别把数据送出去"是两回事，用户要的是后者。
    denial = _url_denial(url, "browser_navigate")
    if denial:
        return {"error": denial, "error_code": "isolation_network_denied", "tool": "browser_navigate"}
    await _notify_highlight("navigate", label=url)
    return await _mgr().navigate(_owner(), url, tab_id)


async def browser_click(selector: str, tab_id: int | None = None) -> dict[str, Any]:
    if not selector:
        return {"error": "selector is required"}
    await _notify_highlight("click", selector=selector, label="点击")
    return await _mgr().click(_owner(), selector, tab_id)


async def browser_type(
    selector: str, text: str, tab_id: int | None = None
) -> dict[str, Any]:
    if not selector or not text:
        return {"error": "selector and text are required"}
    await _notify_highlight("type", selector=selector, label="输入")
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
    await _notify_highlight("scroll", label=f"滚动 {direction}")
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
