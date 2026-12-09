from __future__ import annotations

import logging
import time
from collections.abc import Awaitable, Callable
from dataclasses import dataclass, field
from typing import Any, cast

from app.isolation_policy import (
    credential_tool_denial,
    fail_closed_credential_denial,
    fail_closed_network_denial,
    network_tool_denial,
)
from app.observability.tool_spans import finish_tool_span, start_tool_span
from app.tools.arg_validation import format_errors, prepare_params
from app.tools.context import get_session_id, get_tenant_id_int
from app.tools.file_queue import serialized
from app.tools.sandbox_slot import (
    SANDBOX_TOOL_NAMES,
    acquire_sandbox_slot,
    sandbox_slot_held,
)
from app.tools.spill import apply_spill

logger = logging.getLogger(__name__)

SOURCE_BUILTIN = "builtin"
SOURCE_MCP = "mcp"

HIDDEN_SOURCES: frozenset[str] = frozenset({SOURCE_MCP})


@dataclass
class ToolDef:
    name: str
    description: str
    parameters: dict[str, Any]
    handler: Callable[..., Awaitable[Any]]
    owners: set[str] = field(default_factory=set)
    source: str = SOURCE_BUILTIN
    concurrency_safe: bool = False
    destructive: bool = False
    read_only: bool = False


class ToolRegistry:
    def __init__(self) -> None:
        self._tools: dict[str, ToolDef] = {}

    def register(
        self,
        name: str,
        description: str,
        parameters: dict[str, Any],
        handler: Callable[..., Awaitable[Any]],
        owner: str = "",
        source: str = SOURCE_BUILTIN,
        concurrency_safe: bool = False,
        destructive: bool = False,
        read_only: bool = False,
    ) -> None:
        existing = self._tools.get(name)
        if existing is not None:
            owners: set[str] = set(existing.owners)
            if owner:
                owners.add(owner)
            existing.owners = owners
            existing.description = description
            existing.parameters = parameters
            existing.handler = handler
            existing.source = source
            existing.concurrency_safe = concurrency_safe
            existing.destructive = destructive
            existing.read_only = read_only
            return
        owners = set()
        if owner:
            owners.add(owner)
        self._tools[name] = ToolDef(
            name=name,
            description=description,
            parameters=parameters,
            handler=handler,
            owners=owners,
            source=source,
            concurrency_safe=concurrency_safe,
            destructive=destructive,
            read_only=read_only,
        )

    def is_parallel_safe(self, name: str) -> bool:
        tool = self._tools.get(name)
        return bool(tool is not None and tool.concurrency_safe and not tool.destructive)

    def is_concurrency_safe(self, name: str) -> bool:
        tool = self._tools.get(name)
        return bool(tool is not None and tool.concurrency_safe)

    def set_owners(self, name: str, owners: set[str]) -> None:
        tool = self._tools.get(name)
        if tool is not None:
            tool.owners = set(owners or ())

    def unregister(self, name: str) -> None:
        self._tools.pop(name, None)

    def unregister_prefix(self, prefix: str) -> int:
        removed = [n for n in self._tools if n.startswith(prefix)]
        for n in removed:
            del self._tools[n]
        return len(removed)

    def get(self, name: str) -> ToolDef | None:
        return self._tools.get(name)

    def list_names(self) -> list[str]:
        return list(self._tools.keys())

    def list_capabilities(self, user_id: str = "") -> list[dict[str, str]]:
        user_id = self._resolve_user(user_id)
        out: list[dict[str, str]] = []
        for tool in self._tools.values():
            if tool.source not in HIDDEN_SOURCES or not self._visible(tool, user_id):
                continue
            out.append({"name": tool.name, "description": tool.description})
        return sorted(out, key=lambda t: t["name"])

    def _visible(self, tool: ToolDef, user_id: str) -> bool:
        return not tool.owners or user_id in tool.owners

    @staticmethod
    def _resolve_user(user_id: str) -> str:
        if user_id:
            return user_id
        try:
            from app.tools.context import get_user_id

            return get_user_id() or ""
        except ImportError:  # pragma: no cover — 上下文模块不可用时视为未认证
            return ""

    def to_openai_tools(self, user_id: str = "") -> list[dict[str, Any]]:
        user_id = self._resolve_user(user_id)
        converted: list[dict[str, Any]] = []
        for tool in self._tools.values():
            if not self._visible(tool, user_id) or tool.source in HIDDEN_SOURCES:
                continue
            converted.append(
                {
                    "type": "function",
                    "source": tool.source,
                    "function": {
                        "name": tool.name,
                        "description": tool.description,
                        "parameters": tool.parameters,
                    },
                }
            )
        return converted

    async def execute(
        self, name: str, params: dict[str, Any], user_id: str = ""
    ) -> dict[str, Any]:
        user_id = self._resolve_user(user_id)
        tool = self._tools.get(name)
        if not tool:
            return {"error": f"Tool '{name}' not found"}
        if not self._visible(tool, user_id):
            return {"error": f"Tool '{name}' is not available for this user"}

        prepared, errors = prepare_params(name, params, tool.parameters)
        if errors:
            logger.warning("tool argument validation failed (%s): %s", name, errors)
            return {
                "error": format_errors(name, errors),
                "invalid_arguments": errors,
            }

        try:
            denial = network_tool_denial(name, source=tool.source)
        except Exception as exc:  # noqa: BLE001 — 判定期异常按最严口径兜底
            logger.error(
                "isolation network gate crashed for %s: %s", name, exc, exc_info=True
            )
            denial = fail_closed_network_denial(name, source=tool.source)
        if denial:
            return {
                "error": denial,
                "error_code": "isolation_network_denied",
                "tool": name,
                "source": tool.source,
            }

        try:
            cred_denial = credential_tool_denial(
                name, source=tool.source, read_only=tool.read_only
            )
        except Exception as exc:  # noqa: BLE001 — 判定期异常按最严口径兜底
            logger.error(
                "credential gate crashed for %s: %s", name, exc, exc_info=True
            )
            cred_denial = fail_closed_credential_denial(
                name, source=tool.source, read_only=tool.read_only
            )
        if cred_denial:
            return {
                "error": cred_denial,
                "error_code": "isolation_credential_denied",
                "tool": name,
                "source": tool.source,
            }

        lease = None
        if name in SANDBOX_TOOL_NAMES and not sandbox_slot_held():
            lease = await acquire_sandbox_slot()
            if lease is None:
                return {
                    "error": "sandbox concurrency limit reached for this tenant; "
                    "wait for a running execution to finish and retry",
                    "code": "sandbox_concurrency_limited",
                }

        span = None
        started = 0.0
        error_text = ""
        try:
            async def _invoke() -> Any:
                async with serialized(name, prepared):
                    return await tool.handler(**prepared)

            span = start_tool_span(
                name=name,
                source=tool.source,
                tenant_id=get_tenant_id_int(),
                user_id=user_id,
            )
            started = time.monotonic()
            if lease is not None:
                with lease.hold():
                    result = await _invoke()
            else:
                result = await _invoke()
            if isinstance(result, dict) and result.get("error"):
                error_text = str(result.get("error"))
            try:
                return cast(
                    dict[str, Any],
                    await apply_spill(
                        result, tool_name=name, session_id=get_session_id()
                    ),
                )
            except Exception as spill_error:  # noqa: BLE001 - 出口兜底：旁路故障不得吞掉结果
                logger.warning(
                    "tool result spill failed at exit (tool=%s): %s", name, spill_error
                )
                return result if isinstance(result, dict) else {"output": result}
        except Exception as e:
            error_text = str(e)
            return {"error": str(e)}
        finally:
            if span is not None:
                finish_tool_span(span, started_at=started, error=error_text)
            if lease is not None:
                await lease.release()


registry = ToolRegistry()


def is_parallel_safe(name: str) -> bool:
    return registry.is_parallel_safe(name)


def is_concurrency_safe(name: str) -> bool:
    return registry.is_concurrency_safe(name)
