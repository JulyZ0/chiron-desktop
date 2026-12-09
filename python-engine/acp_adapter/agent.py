from __future__ import annotations

import logging
import os
from typing import Any

logger = logging.getLogger(__name__)

API_KEY_ENV = "CHIRON_API_KEY"
BASE_URL_ENV = "CHIRON_BASE_URL"
DEFAULT_BASE_URL = "http://127.0.0.1:8080"

_SDK_HINT = (
    "ACP 适配层需要官方 SDK（它只属于本条产品线，不在引擎/评测的依赖清单里）。\n"
    "  pip install agent-client-protocol\n"
    "它与引擎、评测互不影响：不装的人只用不到 ACP 这一块。"
)

try:
    from acp import Agent as _ACPBase  # type: ignore[import-not-found]

    _SDK_AVAILABLE = True
except ImportError:  # pragma: no cover — 取决于是否装了可选依赖
    _ACPBase = object
    _SDK_AVAILABLE = False


def require_sdk() -> None:
    if not _SDK_AVAILABLE:
        raise SystemExit(_SDK_HINT)


def prompt_text(prompt: list[Any]) -> str:
    parts: list[str] = []
    for block in prompt or []:
        if isinstance(block, str):
            parts.append(block)
            continue
        kind = getattr(block, "type", "") or (
            block.get("type", "") if isinstance(block, dict) else ""
        )
        if kind in ("text", "text_block", ""):
            text = getattr(block, "text", None) or (
                block.get("text", "") if isinstance(block, dict) else ""
            )
            if text:
                parts.append(str(text))
        else:
            logger.warning("ACP prompt: 非文本块被忽略（kind=%s）", kind)
    return "\n".join(parts).strip()


class ChironACPAgent(_ACPBase):  # type: ignore[misc]  # SDK 未安装时基类是 Any（CI 与本机都不装它）

    def __init__(self, *, base_url: str = "", api_key: str = "") -> None:
        self._base_url = (base_url or os.getenv(BASE_URL_ENV) or DEFAULT_BASE_URL).rstrip("/")
        self._api_key = (api_key or os.getenv(API_KEY_ENV) or "").strip()
        if not self._api_key:
            raise SystemExit(
                f"{API_KEY_ENV} 未设置 —— ACP 适配层不接受无身份连接。\n"
                f"在编辑器配置里传入（或设环境变量 {API_KEY_ENV}）。"
            )


    async def initialize(
        self,
        protocol_version: int,
        client_capabilities: Any = None,
        client_info: Any = None,
        **kwargs: Any,
    ) -> Any:
        require_sdk()
        from acp import InitializeResponse

        return InitializeResponse(protocol_version=protocol_version)

    async def new_session(
        self,
        cwd: str,
        additional_directories: Any = None,
        mcp_servers: Any = None,
        **kwargs: Any,
    ) -> Any:
        require_sdk()
        import uuid

        from acp import NewSessionResponse

        if cwd:
            logger.info("ACP new_session: cwd=%s（工作区由引擎侧决定）", cwd)
        return NewSessionResponse(session_id=uuid.uuid4().hex)

    async def load_session(
        self,
        cwd: str,
        session_id: str,
        additional_directories: Any = None,
        mcp_servers: Any = None,
        **kwargs: Any,
    ) -> Any:
        require_sdk()
        from acp import LoadSessionResponse

        logger.info("ACP load_session: session=%s（拉历史，不承诺事件回放）", session_id)
        return LoadSessionResponse()

    async def set_session_mode(self, *args: Any, **kwargs: Any) -> Any:
        require_sdk()
        from acp import SetSessionModeResponse

        return SetSessionModeResponse()

    async def set_config_option(self, *args: Any, **kwargs: Any) -> Any:
        require_sdk()
        from acp import SetSessionConfigOptionResponse

        return SetSessionConfigOptionResponse()


    async def prompt(self, prompt: list[Any], session_id: str, **kwargs: Any) -> Any:
        require_sdk()
        from acp import PromptResponse

        from acp_adapter.mapping import (
            RunFinished,
            translate,
        )
        from acp_adapter.stream import stream_run

        text = prompt_text(prompt)
        if not text:
            return PromptResponse(stop_reason="end_turn")

        reason = "done"
        async for event in stream_run(self._client(), session_id, text):
            for update in translate(event):
                if isinstance(update, RunFinished):
                    reason = update.reason
                    continue
                await self._emit(session_id, update)
            if reason != "done":
                break
        return PromptResponse(stop_reason="cancelled" if reason == "cancelled" else "end_turn")

    async def _emit(self, session_id: str, update: Any) -> None:
        from acp import text_block, update_agent_message

        from acp_adapter.mapping import (
            Notice,
            PermissionAsk,
            TextDelta,
            ThoughtDelta,
            ToolFinished,
            ToolStarted,
        )

        if isinstance(update, (TextDelta, ThoughtDelta, Notice)):
            payload = update.text if isinstance(update, (TextDelta, ThoughtDelta)) else update.detail
            await self._conn.session_update(
                session_id=session_id,
                update=update_agent_message(text_block(payload)),
                source="Chiron",
            )
            return

        if isinstance(update, ToolStarted):
            logger.debug("ACP tool started: %s", update.name)
            return

        if isinstance(update, ToolFinished):
            logger.debug("ACP tool finished: ok=%s detail=%s", update.ok, update.detail)
            return

        if isinstance(update, PermissionAsk):
            logger.warning(
                "ACP permission 请求尚未接线（tool=%s call=%s）—— 见 README 的待联调一节",
                update.tool,
                update.call_id,
            )


    async def cancel(self, session_id: str, **kwargs: Any) -> None:
        require_sdk()
        from acp_adapter.stream import interrupt

        ok = await interrupt(self._client(), session_id)
        logger.info("ACP cancel: session=%s accepted=%s", session_id, ok)


    def _client(self) -> Any:
        from acp_adapter.stream import ChironClient

        return ChironClient(self._base_url, self._api_key)
