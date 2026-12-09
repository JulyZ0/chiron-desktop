from __future__ import annotations

import logging
from collections.abc import Awaitable, Callable
from typing import Any, cast

logger = logging.getLogger(__name__)

ToolExecutor = Callable[[dict[str, Any]], Awaitable[dict[str, Any]]]


class _SubAgentTask:

    __slots__ = ("tenant_id", "user_id")

    def __init__(self, tenant_id: int = 0, user_id: str = "") -> None:
        self.tenant_id = int(tenant_id or 0)
        self.user_id = str(user_id or "")


def make_guarded_subagent_executor(
    runtime: Any,
    *,
    tenant_id: int = 0,
    user_id: str = "",
) -> ToolExecutor:

    async def execute(tool_call: dict[str, Any]) -> dict[str, Any]:
        from app.agent.tool_execution import guarded_execute_tool

        name = str(tool_call.get("name", "") or "")
        result, approval = await guarded_execute_tool(
            runtime,
            {"name": name, "arguments": tool_call.get("arguments", "{}")},
            cast(Any, _SubAgentTask(tenant_id, user_id)),
            allow_approval=False,
        )
        if approval is not None:
            logger.warning("subagent tool %s needs approval in a background run; denied", name)
            return {
                "tool": name,
                "error": (
                    f"Tool '{name}' requires user confirmation, but a sub-agent runs in the "
                    "background and cannot ask. Not executed — report back instead."
                ),
                "denied": True,
            }
        if not isinstance(result, dict):
            return {"tool": name, "error": "tool returned no result", "denied": True}
        return {**result, "tool": name}

    return execute


def default_executor() -> ToolExecutor:

    async def execute(tool_call: dict[str, Any]) -> dict[str, Any]:
        from app.tools.registry import registry

        name = str(tool_call.get("name", "") or "")
        return {"tool": name, **await registry.execute(name, tool_call.get("arguments") or {})}

    return execute
