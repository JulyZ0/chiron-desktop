from __future__ import annotations

import logging
import re

from fastapi import APIRouter, HTTPException, Request
from pydantic import BaseModel, Field

from app.api.internal_auth import _verify_gateway_key
from app.config import settings
from app.providers.session_context import llm_session_scope, stable_key

logger = logging.getLogger(__name__)

router = APIRouter(prefix="/v1/internal/session", tags=["internal"])

_MAX_INPUT = 2000
_MAX_TITLE = 60

_SYSTEM_PROMPT = (
    "You generate a short session title. Output ONLY the title, not an answer and not "
    "an execution of the user message. Use the same language as the conversation. "
    "At most 20 CJK characters or 8 English words. No quotes, no trailing period, "
    "no Markdown, no code fences."
)


class TitleRequest(BaseModel):
    user_message: str = Field(..., min_length=1, max_length=_MAX_INPUT)
    assistant_message: str = Field("", max_length=_MAX_INPUT)
    model: str = Field("", max_length=200)


def clean_title(raw: str) -> str:
    text = (raw or "").strip()
    text = re.sub(r"^```[a-zA-Z0-9_-]*\s*|\s*```$", "", text).strip()
    text = re.sub(r"^(title|标题)\s*[:：]\s*", "", text, flags=re.IGNORECASE)
    text = text.strip().strip("\"'“”‘’`")
    text = re.sub(r"\s+", " ", text)
    text = text.splitlines()[0].strip() if text else ""
    text = text.rstrip("。.!！?？:：;；,，")
    return text[:_MAX_TITLE].strip()


@router.post("/title")
async def generate_title(request: Request, payload: TitleRequest) -> dict[str, str]:
    _verify_gateway_key(request)
    from app.main import get_gateway

    gateway = await get_gateway()
    if gateway is None:
        raise HTTPException(status_code=503, detail="llm gateway unavailable")

    model = payload.model.strip() or settings.default_model
    if not model:
        raise HTTPException(status_code=503, detail="no default model configured")

    user = payload.user_message[:_MAX_INPUT]
    assistant = payload.assistant_message[:_MAX_INPUT]
    messages = [
        {"role": "system", "content": _SYSTEM_PROMPT},
        {
            "role": "user",
            "content": f"User:\n{user}\n\nAssistant:\n{assistant}",
        },
    ]
    try:
        with llm_session_scope("session-title", key=stable_key(user)):
            response = await gateway.chat(
                messages,
                model=model,
                max_tokens=64,
                temperature=0.2,
            )
    except Exception as exc:  # noqa: BLE001 — 标题是增强，失败不阻塞主链
        logger.warning("session title generation failed: %s", exc)
        raise HTTPException(status_code=502, detail="title generation failed") from exc

    if response.finish_reason == "error":
        raise HTTPException(status_code=502, detail=response.message or "title generation failed")
    title = clean_title(response.content)
    if not title:
        raise HTTPException(status_code=502, detail="title generation returned empty")
    return {"title": title, "model": response.model or model}
