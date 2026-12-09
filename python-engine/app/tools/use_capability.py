from __future__ import annotations

import copy
import logging
from typing import Any

from app.tools.registry import HIDDEN_SOURCES, SOURCE_BUILTIN, registry

logger = logging.getLogger(__name__)

USE_CAPABILITY_NAME = "use_capability"
_CAPABILITY_SCHEMA: dict[str, Any] = {
    "type": "object",
    "properties": {
        "capability": {
            "type": "string",
            "description": (
                "Name of the external capability to invoke. Omit to list what is available."
            ),
        },
        "arguments": {
            "type": "object",
            "description": "Arguments object for the capability (matches its parameters).",
        },
    },
}


def capability_schema() -> dict[str, Any]:
    return copy.deepcopy(_CAPABILITY_SCHEMA)


def _available() -> list[str]:
    return [c["name"] for c in registry.list_capabilities()]


def _selected_plugins() -> list[str]:
    try:
        from app.tools.context import get_plugin_names

        return get_plugin_names()
    except ImportError:  # pragma: no cover — 上下文模块不可用时视为未选择
        return []


def _allowed(name: str, selected: list[str]) -> bool:
    if not selected:
        return True
    return any(name.startswith(f"{plugin}_") for plugin in selected)


async def use_capability(
    capability: str = "", arguments: dict[str, Any] | None = None
) -> dict[str, Any]:
    name = (capability or "").strip()
    selected = _selected_plugins()
    if not name:
        caps = [c for c in registry.list_capabilities() if _allowed(c["name"], selected)]
        out: dict[str, Any] = {
            "capabilities": caps,
            "count": len(caps),
            "note": (
                "Pass {'capability': '<name>', 'arguments': {...}} to invoke one. "
                "These are external integrations; built-in tools are called directly. "
                "If a built-in tool is not in the current tool list, activate it with "
                "tool_search first, then call it directly on the next turn."
            ),
        }
        if selected:
            out["scoped_to_plugins"] = selected
            out["note"] += (
                f" This conversation is scoped to plugins: {', '.join(selected)}."
            )
        return out

    tool = registry.get(name)
    if tool is None:
        return {"error": f"unknown capability '{name}'", "available": _available()}
    if tool.source not in HIDDEN_SOURCES:
        return {
            "error": (
                f"'{name}' is a built-in tool; call it directly instead of via "
                f"{USE_CAPABILITY_NAME}. If it is not in the current tool list, call "
                f"tool_search with a query like 'browser' to activate it first, then "
                f"call it directly on the next turn."
            )
        }
    if not _allowed(name, selected):
        return {
            "error": (
                f"'{name}' belongs to a plugin that is not enabled for this conversation"
            ),
            "scoped_to_plugins": selected,
            "available": [
                c["name"] for c in registry.list_capabilities() if _allowed(c["name"], selected)
            ],
        }
    return await registry.execute(name, dict(arguments or {}))


registry.register(
    name=USE_CAPABILITY_NAME,
    description=(
        "Invoke an external capability (MCP server / plugin tool) by name. Call it with no "
        "arguments to list the available capabilities, then call it again with the capability "
        "name and an arguments object matching that capability's parameters. Built-in tools "
        "are called directly, not through this tool; if a built-in tool (for example "
        "browser_navigate) is missing from the current tool list, activate it with "
        "tool_search first and call it directly on the next turn."
    ),
    parameters=_CAPABILITY_SCHEMA,
    handler=use_capability,
    source=SOURCE_BUILTIN,
)
