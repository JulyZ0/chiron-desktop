from __future__ import annotations

import logging
from typing import TYPE_CHECKING, Any

if TYPE_CHECKING:
    from app.memory.consolidator import Summariser

logger = logging.getLogger(__name__)

DEFAULT_MAX_TOKENS = 700
DEFAULT_MAX_INPUT_CHARS = 12000

_SYSTEM_PROMPT = (
    "You consolidate a window of a conversation into durable session memory. "
    "Write a short summary that a different assistant will rely on weeks later. "
    "Keep: decisions actually taken, facts established about the user or the work, "
    "file/URL/identifier strings verbatim, unresolved questions. "
    "Drop: greetings, small talk, restated instructions, and the play-by-play of "
    "tool calls. "
    "Reply with plain prose in the user's own language, 2-6 lines, no preamble, "
    "no markdown fences, no headings. "
    "If the window contains nothing worth remembering, reply with exactly NONE."
)

_EMPTY_ANSWERS = {"none", "n/a", "no content", "(no content)"}


class NothingWorthRememberingError(Exception):
    pass


def _is_empty_answer(text: str) -> bool:
    return text.strip().lower().rstrip(".。") in _EMPTY_ANSWERS


def render_conversation(
    messages: list[dict[str, Any]], *, max_chars: int = DEFAULT_MAX_INPUT_CHARS
) -> str:
    lines: list[str] = []
    for msg in messages or []:
        role = str(msg.get("role") or "")
        if role not in ("user", "assistant"):
            continue
        content = str(msg.get("content") or "").strip()
        if not content:
            continue
        lines.append(f"[{role}] {content}")
    text = "\n".join(lines)
    return text[:max_chars] if len(text) > max_chars else text


async def summarise_messages(
    messages: list[dict[str, Any]],
    *,
    gateway: Any,
    model: str,
    tenant_id: int = 0,
    max_input_chars: int = DEFAULT_MAX_INPUT_CHARS,
    max_tokens: int = DEFAULT_MAX_TOKENS,
) -> str:
    if gateway is None:
        return ""
    transcript = render_conversation(messages, max_chars=max_input_chars)
    if not transcript.strip():
        return ""
    try:
        from app.providers.session_context import llm_session_scope, stable_key

        with llm_session_scope("memory-summary", key=stable_key(transcript)):
            response = await gateway.chat(
                messages=[
                    {"role": "system", "content": _SYSTEM_PROMPT},
                    {"role": "user", "content": transcript},
                ],
                model=model,
                tenant_id=tenant_id,
                max_tokens=max_tokens,
                temperature=0.1,
            )
    except Exception as exc:  # noqa: BLE001 — 摘要失败退回抽取式，不影响写入
        logger.info("summariser: LLM call failed: %s", str(exc)[:160])
        return ""

    if getattr(response, "finish_reason", "") == "error":
        logger.info(
            "summariser: gateway returned error: %s",
            str(getattr(response, "message", "") or "")[:160],
        )
        return ""

    content = str(getattr(response, "content", "") or "").strip()
    if not content:
        return ""
    if _is_empty_answer(content):
        raise NothingWorthRememberingError("模型判定该巩固窗口没有值得长期记忆的内容")
    return content


def build_summariser(
    gateway: Any,
    *,
    model: str = "",
    tenant_id: int = 0,
    max_input_chars: int = DEFAULT_MAX_INPUT_CHARS,
    max_tokens: int = DEFAULT_MAX_TOKENS,
) -> Summariser:
    from app.config import settings

    use_model = model or settings.memory_summariser_model or settings.default_model

    async def _summarise(messages: list[dict[str, Any]], tid: int = 0) -> str:
        if not settings.memory_summariser_enabled:
            return ""
        return await summarise_messages(
            messages,
            gateway=gateway,
            model=use_model,
            tenant_id=tid or tenant_id,
            max_input_chars=int(settings.memory_summariser_max_input_chars),
            max_tokens=int(settings.memory_summariser_max_tokens),
        )

    return _summarise
