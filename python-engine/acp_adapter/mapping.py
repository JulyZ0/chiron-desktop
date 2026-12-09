from __future__ import annotations

import json
from dataclasses import dataclass, field
from typing import Any

_THINKING_OPEN = "[thinking]"
_THINKING_CLOSE = "[/thinking]"


@dataclass
class TextDelta:

    text: str


@dataclass
class ThoughtDelta:

    text: str


@dataclass
class ToolStarted:

    call_id: str
    name: str
    arguments: str = ""


@dataclass
class ToolFinished:

    call_id: str
    ok: bool = True
    detail: str = ""


@dataclass
class PermissionAsk:

    call_id: str
    tool: str
    arguments: str = ""
    options: list[str] = field(default_factory=lambda: ["approve", "reject"])


@dataclass
class Notice:

    kind: str
    detail: str = ""


@dataclass
class RunFinished:

    reason: str
    detail: str = ""


Update = (
    TextDelta | ThoughtDelta | ToolStarted | ToolFinished | PermissionAsk | Notice | RunFinished
)


def split_thinking(text: str) -> list[TextDelta | ThoughtDelta]:
    if _THINKING_OPEN not in text:
        return [TextDelta(text)] if text else []

    out: list[TextDelta | ThoughtDelta] = []
    depth = 0
    buffer: list[str] = []
    index = 0
    while index < len(text):
        if text.startswith(_THINKING_OPEN, index):
            if buffer:
                out.append(
                    (ThoughtDelta if depth else TextDelta)("".join(buffer))
                )
                buffer = []
            depth += 1
            index += len(_THINKING_OPEN)
            continue
        if text.startswith(_THINKING_CLOSE, index):
            if buffer:
                out.append(
                    (ThoughtDelta if depth else TextDelta)("".join(buffer))
                )
                buffer = []
            depth = max(0, depth - 1)
            index += len(_THINKING_CLOSE)
            continue
        buffer.append(text[index])
        index += 1

    if buffer:
        out.append((ThoughtDelta if depth else TextDelta)("".join(buffer)))
    return out


def _error_of(raw: Any) -> str:
    if not isinstance(raw, str) or not raw.strip():
        return ""
    try:
        payload = json.loads(raw)
    except (ValueError, TypeError):
        return ""
    if isinstance(payload, dict):
        return str(payload.get("error") or "")
    return ""


def translate(event: dict[str, Any]) -> list[Update]:
    etype = str(event.get("type", ""))

    if etype == "text":
        return list(split_thinking(str(event.get("content", ""))))

    if etype == "thinking":
        return [ThoughtDelta(str(event.get("content", "")))]

    if etype == "tool_call":
        return [
            ToolStarted(
                call_id=str(event.get("tool_call_id", "")),
                name=str(event.get("tool_name", "")),
                arguments=str(event.get("tool_arguments", "")),
            )
        ]

    if etype == "tool_result":
        error = _error_of(event.get("content"))
        return [
            ToolFinished(
                call_id=str(event.get("tool_call_id", "")),
                ok=not error,
                detail=error,
            )
        ]

    if etype == "approval":
        return [
            PermissionAsk(
                call_id=str(event.get("tool_call_id", "")),
                tool=str(event.get("tool_name", "")),
                arguments=str(event.get("tool_arguments", "")),
            )
        ]

    if etype == "guardrail_blocked":
        return [Notice(kind="guardrail", detail=str(event.get("content", "")))]

    if etype == "todo_updated":
        return [Notice(kind="plan", detail=str(event.get("content", "")))]

    if etype == "ask":
        return [Notice(kind="ask", detail=str(event.get("content", "")))]

    if etype == "cancelled":
        return [RunFinished("cancelled", str(event.get("content", "")))]

    if etype == "done":
        return [RunFinished("done")]

    if etype == "error":
        return [RunFinished("error", str(event.get("error", "")))]

    return []
