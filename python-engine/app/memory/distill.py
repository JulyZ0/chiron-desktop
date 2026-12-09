from __future__ import annotations

import json
import logging
import re
from dataclasses import dataclass
from typing import Any

from app.memory.layers import SlotType

logger = logging.getLogger(__name__)

DEFAULT_MAX_TOKENS = 400
DEFAULT_MAX_ITEMS = 3
MAX_CANDIDATE_CONFIDENCE = 30

_SLOT_VALUES = {s.value for s in SlotType}

_SYSTEM_PROMPT = (
    "You extract durable user facts from a conversation turn. "
    "Reply with a JSON array ONLY (no commentary, no code fences). "
    "Each item: {\"slot\": one of identity|preference|decision|fact, "
    "\"key\": short snake_case key, \"value\": the fact in the user's language, "
    "\"confidence\": integer 0-100}. "
    "Only include facts worth remembering across sessions (stable preferences, "
    "identities, decisions, long-term facts). Never include transient chatter, "
    "secrets, credentials, or anything about the assistant itself. "
    "If there is nothing worth remembering, reply with []."
)


@dataclass
class Candidate:

    slot: str
    key: str
    value: str
    confidence: int


def _strip_fences(raw: str) -> str:
    text = (raw or "").strip()
    if text.startswith("```"):
        text = re.sub(r"^```[a-zA-Z]*\s*", "", text)
        text = re.sub(r"\s*```$", "", text)
    return text.strip()


def parse_candidates(
    raw: str, *, max_items: int = DEFAULT_MAX_ITEMS
) -> list[Candidate]:
    text = _strip_fences(raw)
    start, end = text.find("["), text.rfind("]")
    if start < 0 or end <= start:
        return []
    try:
        payload = json.loads(text[start : end + 1])
    except (json.JSONDecodeError, ValueError):
        logger.info("distill: LLM output is not valid JSON, skipping")
        return []
    if not isinstance(payload, list):
        return []

    out: list[Candidate] = []
    for item in payload:
        if not isinstance(item, dict):
            continue
        slot = str(item.get("slot") or "").strip().lower()
        key = str(item.get("key") or "").strip()
        value = str(item.get("value") or "").strip()
        if slot not in _SLOT_VALUES or not key or not value:
            continue
        try:
            confidence = int(item.get("confidence", 0))
        except (TypeError, ValueError):
            confidence = 0
        out.append(
            Candidate(
                slot=slot,
                key=key[:255],
                value=value[:2000],
                confidence=max(0, min(MAX_CANDIDATE_CONFIDENCE, confidence)),
            )
        )
        if len(out) >= max_items:
            break
    return out


def _usage(response: Any) -> tuple[int, int]:
    return (
        int(getattr(response, "input_tokens", 0) or 0),
        int(getattr(response, "output_tokens", 0) or 0),
    )


async def distill_candidates(
    *,
    gateway: Any,
    model: str,
    transcript: str,
    max_items: int = DEFAULT_MAX_ITEMS,
    max_tokens: int = DEFAULT_MAX_TOKENS,
) -> tuple[list[Candidate], int, int]:
    if gateway is None or not (transcript or "").strip():
        return [], 0, 0
    try:
        from app.providers.session_context import llm_session_scope, stable_key

        with llm_session_scope("memory-distill", key=stable_key(transcript)):
            response = await gateway.chat(
                messages=[
                    {"role": "system", "content": _SYSTEM_PROMPT},
                    {"role": "user", "content": transcript[:6000]},
                ],
                model=model,
                max_tokens=max_tokens,
            )
    except Exception as exc:  # noqa: BLE001 — 提炼失败不影响回合
        logger.info("distill: LLM call failed: %s", str(exc)[:160])
        return [], 0, 0

    in_tokens, out_tokens = _usage(response)
    candidates = parse_candidates(
        str(getattr(response, "content", "") or ""), max_items=max_items
    )
    return candidates, in_tokens, out_tokens


def render_transcript(
    messages: list[dict[str, Any]], *, max_chars: int = 4000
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
    return text[-max_chars:] if len(text) > max_chars else text
