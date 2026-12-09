from __future__ import annotations

from typing import Any

SESSION_START = "SessionStart"
USER_PROMPT_SUBMIT = "UserPromptSubmit"
PRE_TOOL_USE = "PreToolUse"
POST_TOOL_USE = "PostToolUse"
POST_TOOL_USE_FAILURE = "PostToolUseFailure"
STOP = "Stop"
SUBAGENT_START = "SubagentStart"
SUBAGENT_STOP = "SubagentStop"

ALL_EVENTS: frozenset[str] = frozenset(
    {
        SESSION_START,
        USER_PROMPT_SUBMIT,
        PRE_TOOL_USE,
        POST_TOOL_USE,
        POST_TOOL_USE_FAILURE,
        STOP,
        SUBAGENT_START,
        SUBAGENT_STOP,
    }
)

BLOCKING_EVENTS: frozenset[str] = frozenset({PRE_TOOL_USE, USER_PROMPT_SUBMIT})

MATCHER_EVENTS: frozenset[str] = frozenset(
    {PRE_TOOL_USE, POST_TOOL_USE, POST_TOOL_USE_FAILURE}
)

MATCHER_SUBJECT_FIELD = "tool_name"


def matcher_applies(event: str) -> bool:
    return event in MATCHER_EVENTS


def build_context(
    event: str,
    *,
    session_id: str = "",
    tenant_id: int = 0,
    user_id: str = "",
    tool_name: str = "",
    tool_arguments: Any = None,
    tool_result: Any = None,
    extra: dict[str, Any] | None = None,
) -> dict[str, Any]:
    context: dict[str, Any] = {
        "event": event,
        "session_id": session_id,
        "tenant_id": tenant_id,
        "user_id": user_id,
    }
    if tool_name:
        context["tool_name"] = tool_name
    if tool_arguments is not None:
        context["tool_arguments"] = tool_arguments
    if tool_result is not None:
        context["tool_result"] = tool_result
        context["ok"] = not (isinstance(tool_result, dict) and bool(tool_result.get("error")))
    if extra:
        context.update(extra)
    return context
