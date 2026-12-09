from __future__ import annotations

import contextvars
from collections.abc import Iterator
from contextlib import contextmanager
from typing import Any

_current_context: contextvars.ContextVar[dict[str, Any] | None] = contextvars.ContextVar(
    "chiron_tool_context", default=None
)


def set_tool_context(**kwargs: Any) -> None:
    merged = dict(_current_context.get() or {})
    merged.update(kwargs)
    _current_context.set(merged)


def get_tool_context(key: str, default: Any = None) -> Any:
    return (_current_context.get() or {}).get(key, default)


def get_session_id() -> str:
    return str(get_tool_context("session_id", ""))


def get_user_id() -> str:
    return str(get_tool_context("user_id", ""))


def get_tenant_id() -> str:
    tid = get_tenant_id_int()
    return str(tid) if tid else ""


def get_tenant_id_int() -> int:
    return to_tenant_int(get_tool_context("tenant_id", 0))


def to_tenant_int(value: Any) -> int:
    try:
        n = int(value)
    except (TypeError, ValueError):
        return 0
    if n < 0 or n > 32767:
        return 0
    return n


def get_project() -> str:
    return str(get_tool_context("project", ""))


def get_project_locator() -> dict[str, str]:
    raw = get_tool_context("project_locator", {})
    if not isinstance(raw, dict):
        return {}
    return {str(k): str(v) for k, v in raw.items() if isinstance(v, str) and v}


def get_plugin_names() -> list[str]:
    raw = get_tool_context("plugin_names", ())
    if not isinstance(raw, (list, tuple, set, frozenset)):
        return []
    return [str(item).strip() for item in raw if str(item).strip()]


def get_gateway() -> Any:
    return get_tool_context("gateway", None)


def get_activated_tools() -> set[str]:
    ctx = _current_context.get() or {}
    acts = ctx.get("activated_tools")
    if not isinstance(acts, set):
        acts = set()
        merged = dict(ctx)
        merged["activated_tools"] = acts
        _current_context.set(merged)
    return acts


def activate_tools(names: list[str]) -> set[str]:
    acts = get_activated_tools()
    acts.update(n for n in names if n)
    return acts


def get_all() -> dict[str, Any]:
    return dict(_current_context.get() or {})


def restore_context(snapshot: dict[str, Any]) -> None:
    _current_context.set(snapshot)




def get_tool_call_id() -> str:
    return str(get_tool_context("tool_call_id", "") or "")


def get_tool_span_id() -> str:
    return str(get_tool_context("tool_span_id", "") or "")


@contextmanager
def tool_call_scope(tool_call_id: str, *, span_id: str = "") -> Iterator[None]:
    _missing = object()
    previous = _current_context.get() or {}
    prev_call = previous.get("tool_call_id", _missing)
    prev_span = previous.get("tool_span_id", _missing)

    merged = dict(previous)
    if tool_call_id:
        merged["tool_call_id"] = tool_call_id
    if span_id:
        merged["tool_span_id"] = span_id
    _current_context.set(merged)
    try:
        yield
    finally:
        current = dict(_current_context.get() or {})
        for key, prev in (("tool_call_id", prev_call), ("tool_span_id", prev_span)):
            if prev is _missing:
                current.pop(key, None)
            else:
                current[key] = prev
        _current_context.set(current)
