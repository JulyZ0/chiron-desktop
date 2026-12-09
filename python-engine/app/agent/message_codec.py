from __future__ import annotations

import json
from typing import TYPE_CHECKING, Any

if TYPE_CHECKING:
    from app.gateway.provider import ChatMessage


ROLES = ("system", "user", "assistant", "tool")


def make_message(
    role: str,
    content: str = "",
    tool_call_id: str = "",
    tool_calls: list[dict[str, Any]] | None = None,
    **extra: Any,
) -> dict[str, Any]:
    if role not in ROLES:
        raise ValueError(f"unknown role: {role}")
    msg: dict[str, Any] = {"role": role}
    msg["content"] = content if content is not None else ""
    if tool_call_id and role == "tool":
        msg["tool_call_id"] = tool_call_id
    if tool_calls:
        normalized = []
        for tc in tool_calls:
            if (
                isinstance(tc, dict)
                and "function" in tc
                and isinstance(tc.get("function"), dict)
            ):
                fn = tc["function"]
                normalized.append(
                    {
                        "id": tc.get("id", ""),
                        "name": fn.get("name", ""),
                        "arguments": fn.get("arguments", ""),
                    }
                )
            else:
                normalized.append(
                    {
                        "id": tc.get("id", ""),
                        "name": tc.get("name", ""),
                        "arguments": tc.get("arguments", ""),
                    }
                )
        msg["tool_calls"] = normalized
    if extra:
        extra.pop("reasoning_content", None)
        if extra:
            msg.update(extra)
    return msg


def is_neutral(messages: list[dict[str, Any]]) -> bool:
    for m in messages:
        for tc in m.get("tool_calls") or []:
            if isinstance(tc, dict) and "function" in tc:
                return False
    return True




def to_openai(messages: list[dict[str, Any]]) -> list[dict[str, Any]]:
    out = []
    for m in messages:
        msg: dict[str, Any] = {"role": m.get("role", "user")}
        content = m.get("content") or ""
        tool_calls = m.get("tool_calls")
        msg["content"] = content if content else (None if tool_calls else "")
        tc_id = m.get("tool_call_id")
        if tc_id and msg["role"] == "tool":
            msg["tool_call_id"] = tc_id
        if tool_calls:
            msg["tool_calls"] = [
                {
                    "id": tc.get("id", ""),
                    "type": "function",
                    "function": {
                        "name": tc.get("name", ""),
                        "arguments": tc.get("arguments", ""),
                    },
                }
                for tc in tool_calls
            ]
        out.append(msg)
    return out


def from_openai(messages: list[dict[str, Any]]) -> list[dict[str, Any]]:
    return [
        make_message(
            role=m.get("role", "user"),
            content=m.get("content") or "",
            tool_call_id=m.get("tool_call_id", ""),
            tool_calls=m.get("tool_calls"),
        )
        for m in messages
    ]




def detect_format(messages: list[dict[str, Any]]) -> str:
    for m in messages or []:
        if not isinstance(m, dict):
            continue
        role = m.get("role", "")
        content = m.get("content")
        tool_calls = m.get("tool_calls")
        if tool_calls and any(
            isinstance(tc, dict) and "function" in tc for tc in tool_calls
        ):
            return "openai"
        if role == "model":
            return "gemini"
        if isinstance(content, list):
            types = {b.get("type") for b in content if isinstance(b, dict)}
            if types & {"tool_use", "tool_result"}:
                return "anthropic"
            if types & {"functionCall", "functionResponse"}:
                return "gemini"
    if is_neutral(messages or []):
        return "neutral"
    return "unknown"


def auto_normalize(messages: list[dict[str, Any]]) -> list[dict[str, Any]]:
    if not messages:
        return []
    fmt = detect_format(messages)
    if fmt == "openai":
        return from_openai(messages)
    if fmt == "anthropic":
        return from_anthropic(messages)
    if fmt == "gemini":
        return from_gemini(messages)
    if fmt == "neutral":
        return messages
    return [
        make_message(
            role=m.get("role", "user"),
            content=m.get("content", "") if isinstance(m.get("content"), str) else "",
            tool_call_id=m.get("tool_call_id", ""),
            tool_calls=m.get("tool_calls"),
        )
        for m in messages
    ]




def from_anthropic(messages: list[dict[str, Any]]) -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    for m in messages or []:
        role = m.get("role", "user")
        blocks = m.get("content")
        if not isinstance(blocks, list):
            out.append(
                make_message(
                    role=role, content=blocks if isinstance(blocks, str) else ""
                )
            )
            continue
        text_parts: list[str] = []
        tool_calls: list[dict[str, Any]] = []
        tool_results: list[dict[str, Any]] = []
        for b in blocks:
            if not isinstance(b, dict):
                continue
            btype = b.get("type")
            if btype == "text":
                text_parts.append(str(b.get("text", "")))
            elif btype == "tool_use":
                tool_calls.append(
                    {
                        "id": b.get("id", ""),
                        "name": b.get("name", ""),
                        "arguments": json.dumps(
                            b.get("input") or {}, ensure_ascii=False
                        ),
                    }
                )
            elif btype == "tool_result":
                res = b.get("content")
                tool_results.append(
                    {
                        "tool_call_id": b.get("tool_use_id", ""),
                        "content": (
                            res
                            if isinstance(res, str)
                            else json.dumps(res, ensure_ascii=False, default=str)
                        ),
                    }
                )
        if tool_calls:
            out.append(
                make_message(
                    role="assistant",
                    content="\n".join(text_parts),
                    tool_calls=tool_calls,
                )
            )
        elif text_parts:
            out.append(make_message(role=role, content="\n".join(text_parts)))
        for tr in tool_results:
            out.append(
                make_message(
                    role="tool", content=tr["content"], tool_call_id=tr["tool_call_id"]
                )
            )
    return out




def from_gemini(messages: list[dict[str, Any]]) -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    for m in messages or []:
        role = "assistant" if m.get("role") == "model" else m.get("role", "user")
        parts = (
            m.get("content")
            if isinstance(m.get("content"), list)
            else m.get("parts", [])
        )
        text_parts: list[str] = []
        tool_calls: list[dict[str, Any]] = []
        for p in parts or []:
            if not isinstance(p, dict):
                continue
            if "text" in p:
                text_parts.append(str(p.get("text", "")))
            elif "functionCall" in p:
                fc = p["functionCall"]
                tool_calls.append(
                    {
                        "id": fc.get("id", ""),
                        "name": fc.get("name", ""),
                        "arguments": json.dumps(
                            fc.get("args") or {}, ensure_ascii=False
                        ),
                    }
                )
            elif "functionResponse" in p:
                fr = p["functionResponse"]
                out.append(
                    make_message(
                        role="tool",
                        content=json.dumps(
                            fr.get("response") or {}, ensure_ascii=False, default=str
                        ),
                        tool_call_id=fr.get("id", ""),
                    )
                )
        if tool_calls:
            out.append(
                make_message(
                    role="assistant",
                    content="\n".join(text_parts),
                    tool_calls=tool_calls,
                )
            )
        elif text_parts:
            out.append(make_message(role=role, content="\n".join(text_parts)))
    return out




def to_chat_messages(messages: list[dict[str, Any]]) -> list[ChatMessage]:
    from app.gateway.provider import ChatMessage, ToolCall

    return [
        ChatMessage(
            role=m.get("role", "user"),
            content=m.get("content") or "",
            tool_call_id=m.get("tool_call_id", ""),
            tool_calls=[
                ToolCall(
                    id=tc.get("id", ""),
                    name=tc.get("name", ""),
                    arguments=tc.get("arguments", ""),
                )
                for tc in (m.get("tool_calls") or [])
            ]
            or None,
        )
        for m in messages
    ]
