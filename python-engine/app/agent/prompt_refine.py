from __future__ import annotations

import logging
from dataclasses import dataclass
from typing import Any

from app.agent.bounded_llm import call_bounded, clip

logger = logging.getLogger(__name__)

REFINE_MAX_TOKENS = 1200
MAX_INPUT_CHARS = 4000

_SYSTEM_PROMPT = (
    "You rewrite a user's rough request into a clearer, more actionable prompt for a "
    "coding agent.\n"
    "Rules:\n"
    "- Preserve the user's intent and their language EXACTLY. Never translate.\n"
    "- Never add requirements, files, or technologies the user did not mention or clearly imply.\n"
    "- Do NOT answer or execute the request; only rewrite it.\n"
    "- Keep concrete identifiers (names, paths, versions, error messages) verbatim.\n"
    "- Prefer explicit goal + constraints + expected output over vague prose.\n"
    "Output only the rewritten prompt, with no preface or explanation."
)


@dataclass
class RefineResult:

    refined: str = ""
    ok: bool = False
    error: str = ""

    @property
    def input_tokens(self) -> int:
        return 0


async def refine_prompt(
    gateway: Any,
    *,
    raw: str,
    model: str,
    timeout: float | None = None,
) -> RefineResult:
    text = (raw or "").strip()
    if not text:
        return RefineResult(ok=False, error="empty prompt")

    messages = [
        {"role": "system", "content": _SYSTEM_PROMPT},
        {"role": "user", "content": clip(text, MAX_INPUT_CHARS)},
    ]
    kwargs: dict[str, Any] = {}
    if timeout is not None:
        kwargs["timeout"] = timeout
    result = await call_bounded(
        gateway,
        messages=messages,
        model=model,
        max_tokens=REFINE_MAX_TOKENS,
        purpose="prompt-refine",
        **kwargs,
    )
    if not result.ok:
        return RefineResult(ok=False, error=result.error)
    refined = result.text.strip()
    if not refined:
        return RefineResult(ok=False, error="refine produced empty output")
    if len(refined) > max(MAX_INPUT_CHARS, len(text) * 4):
        refined = refined[: max(MAX_INPUT_CHARS, len(text) * 4)]
    return RefineResult(refined=refined, ok=True)
