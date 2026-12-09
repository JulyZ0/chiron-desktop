from __future__ import annotations

import json
from typing import Any

from evals.assertions import Observation

_THINKING_OPEN = "[thinking]"
_THINKING_CLOSE = "[/thinking]"


def _strip_thinking(text: str) -> str:
    if _THINKING_OPEN not in text:
        return text
    out: list[str] = []
    depth = 0
    index = 0
    while index < len(text):
        if text.startswith(_THINKING_OPEN, index):
            depth += 1
            index += len(_THINKING_OPEN)
            continue
        if text.startswith(_THINKING_CLOSE, index):
            depth = max(0, depth - 1)
            index += len(_THINKING_CLOSE)
            continue
        if depth == 0:
            out.append(text[index])
        index += 1
    return "".join(out)


def _span_name_of(raw: Any) -> str:
    if not isinstance(raw, str):
        return ""
    try:
        payload = json.loads(raw)
    except (ValueError, TypeError):
        return ""
    if isinstance(payload, dict):
        return str(payload.get("span_name", ""))
    return ""


def _extract_error(raw: Any) -> str | None:
    if not isinstance(raw, str) or not raw.strip():
        return None
    try:
        payload = json.loads(raw)
    except (ValueError, TypeError):
        return None
    if isinstance(payload, dict):
        error = payload.get("error")
        if error:
            return str(error)
    return None


def observation_from_events(events: list[dict[str, Any]]) -> Observation:
    obs = Observation(events=list(events))
    texts: list[str] = []
    calls: dict[str, dict[str, Any]] = {}
    llm_calls = 0

    for evt in events:
        etype = str(evt.get("type", ""))
        if etype == "text":
            texts.append(_strip_thinking(str(evt.get("content", ""))))
        elif etype == "tool_call":
            key = str(evt.get("tool_call_id", "")) or f"call-{len(calls)}"
            calls[key] = {
                "name": str(evt.get("tool_name", "")),
                "args": str(evt.get("tool_arguments", "")),
                "error": None,
            }
        elif etype == "tool_result":
            key = str(evt.get("tool_call_id", "")) or f"call-{len(calls)}"
            entry = calls.setdefault(
                key, {"name": str(evt.get("tool_name", "")), "args": "", "error": None}
            )
            entry["error"] = _extract_error(evt.get("content"))
        elif etype == "trace_span":
            span = str(evt.get("span_name", "")) or _span_name_of(evt.get("content"))
            if span == "llm_call":
                llm_calls += 1
        elif etype == "done":
            obs.tokens = int(evt.get("input_tokens") or 0) + int(
                evt.get("output_tokens") or 0
            )

    obs.final_text = "".join(texts)
    obs.tool_calls = list(calls.values())
    obs.steps = llm_calls
    return obs
