from __future__ import annotations

import json
import logging
import time
import uuid
from collections.abc import AsyncIterator
from typing import Any, Literal

from fastapi import APIRouter, HTTPException, Request
from fastapi.responses import JSONResponse, StreamingResponse
from pydantic import BaseModel, Field, field_validator, model_validator

logger = logging.getLogger(__name__)

router = APIRouter(tags=["openai"])

MAX_TOTAL_CHARS = 2_000_000

MAX_OUTPUT_TOKENS = 8192

_ALLOWED_FINISH = {"stop", "length", "content_filter", "tool_calls"}


class ChatMessageIn(BaseModel):

    role: Literal["system", "user", "assistant"]
    content: str | None = None

    @field_validator("content", mode="before")
    @classmethod
    def _reject_parts(cls, v: Any) -> Any:
        if isinstance(v, list):
            raise ValueError(
                "multimodal content parts are not supported on this endpoint; "
                "send a plain string"
            )
        return v


class ChatCompletionRequest(BaseModel):

    model: str = Field(min_length=1, max_length=200)
    messages: list[ChatMessageIn] = Field(min_length=1, max_length=200)
    temperature: float = Field(default=0.7, ge=0.0, le=2.0)
    max_tokens: int | None = Field(default=None, ge=1, le=MAX_OUTPUT_TOKENS)
    max_completion_tokens: int | None = Field(default=None, ge=1, le=MAX_OUTPUT_TOKENS)
    stream: bool = False
    response_format: dict[str, Any] | None = None
    tools: list[Any] | None = None
    tool_choice: Any | None = None

    @model_validator(mode="after")
    def _enforce_limits(self) -> ChatCompletionRequest:
        total = sum(len(m.content or "") for m in self.messages)
        if total > MAX_TOTAL_CHARS:
            raise ValueError(f"messages too large: {total} chars > {MAX_TOTAL_CHARS}")
        return self

    @property
    def effective_max_tokens(self) -> int:
        if self.max_tokens:
            return self.max_tokens
        if self.max_completion_tokens:
            return self.max_completion_tokens
        return 1024


def _completion_id() -> str:
    return "chatcmpl-" + uuid.uuid4().hex


def _finish_reason(raw: str) -> str:
    value = (raw or "").strip()
    if not value:
        return "stop"
    return value if value in _ALLOWED_FINISH else "stop"


def _usage_block(input_tokens: int, output_tokens: int, cached_tokens: int) -> dict[str, Any]:
    return {
        "prompt_tokens": input_tokens,
        "completion_tokens": output_tokens,
        "total_tokens": input_tokens + output_tokens,
        "prompt_tokens_details": {"cached_tokens": cached_tokens},
    }


def _error(status: int, message: str, err_type: str, code: str) -> JSONResponse:
    return JSONResponse(
        status_code=status,
        content={"error": {"message": message, "type": err_type, "code": code}},
    )


async def _gateway_or_502() -> Any:
    from app.main import get_gateway

    try:
        return await get_gateway()
    except RuntimeError:
        logger.warning("openai compat: engine gateway unavailable")
        raise _upstream_error() from None


def _upstream_error() -> HTTPException:
    return HTTPException(status_code=502, detail="upstream inference failed")


def _to_messages(body: ChatCompletionRequest) -> list[dict[str, Any]]:
    return [{"role": m.role, "content": m.content or ""} for m in body.messages]


@router.post("/v1/chat/completions")
async def chat_completions(body: ChatCompletionRequest, request: Request) -> Any:
    tenant_id = int(getattr(request.state, "tenant_id", 0) or 0)

    logger.info(
        "openai compat: model=%s messages=%d chars=%d stream=%s tenant=%s",
        body.model,
        len(body.messages),
        sum(len(m.content or "") for m in body.messages),
        body.stream,
        tenant_id,
    )

    if body.tools or body.tool_choice:
        return _error(
            400,
            "tools/tool_choice are not supported by this endpoint yet; "
            "send a plain chat request",
            "invalid_request_error",
            "tools_not_supported",
        )

    gateway = await _gateway_or_502()
    messages = _to_messages(body)
    completion_id = _completion_id()
    created = int(time.time())

    if not body.stream:
        return await _complete(
            gateway, body, messages, tenant_id, completion_id, created
        )
    return _stream(
        gateway, body, messages, tenant_id, completion_id, created
    )


def _session_id_for(messages: list[dict[str, Any]], model: str) -> str:
    import hashlib

    first_user = next(
        (str(m.get("content") or "") for m in messages if m.get("role") == "user"),
        "",
    )
    if not first_user:
        return ""
    digest = hashlib.sha1(f"{model}\n{first_user[:2000]}".encode()).hexdigest()[:16]
    return f"compat-{digest}"


async def _complete(
    gateway: Any,
    body: ChatCompletionRequest,
    messages: list[dict[str, Any]],
    tenant_id: int,
    completion_id: str,
    created: int,
) -> Any:
    from app.providers.session_context import reset_llm_session_id, set_llm_session_id

    _token = set_llm_session_id(_session_id_for(messages, body.model))
    try:
        resp = await gateway.chat(
            messages,
            body.model,
            tenant_id=tenant_id,
            max_tokens=body.effective_max_tokens,
            temperature=body.temperature,
            response_format=body.response_format,
        )
    except Exception as exc:  # noqa: BLE001 — 上游任何异常都归一到 502（细节只进日志）
        logger.warning(
            "openai compat: upstream failure: %s: %s", type(exc).__name__, exc
        )
        raise _upstream_error() from None
    finally:
        reset_llm_session_id(_token)

    if resp.finish_reason == "error":
        logger.warning(
            "openai compat: provider error (provider=%s): %s",
            resp.provider or "-",
            resp.message or "-",
        )
        if resp.error_code == "rate_limited":
            raise HTTPException(
                status_code=429, detail=resp.message or "model rate limit exceeded"
            )
        raise _upstream_error()

    message: dict[str, Any] = {"role": "assistant", "content": resp.content or ""}
    if resp.reasoning_content:
        message["reasoning_content"] = resp.reasoning_content

    return JSONResponse(
        content={
            "id": completion_id,
            "object": "chat.completion",
            "created": created,
            "model": resp.model or body.model,
            "choices": [
                {
                    "index": 0,
                    "message": message,
                    "finish_reason": _finish_reason(resp.finish_reason),
                    "logprobs": None,
                }
            ],
            "usage": _usage_block(
                resp.input_tokens, resp.output_tokens, resp.cached_tokens
            ),
        }
    )


def _sse(payload: dict[str, Any]) -> bytes:
    return b"data: " + json.dumps(payload, ensure_ascii=False).encode("utf-8") + b"\n\n"


def _stream(
    gateway: Any,
    body: ChatCompletionRequest,
    messages: list[dict[str, Any]],
    tenant_id: int,
    completion_id: str,
    created: int,
) -> StreamingResponse:

    def _frame(
        delta: dict[str, Any],
        finish: str | None = None,
        usage: dict[str, Any] | None = None,
        model: str | None = None,
    ) -> bytes:
        payload: dict[str, Any] = {
            "id": completion_id,
            "object": "chat.completion.chunk",
            "created": created,
            "model": model or body.model,
            "choices": []
            if usage is not None
            else [{"index": 0, "delta": delta, "finish_reason": finish, "logprobs": None}],
        }
        if usage is not None:
            payload["usage"] = usage
        return _sse(payload)

    async def _generate() -> AsyncIterator[bytes]:
        yield _frame({"role": "assistant", "content": ""})

        total_input = 0
        total_output = 0
        total_cached = 0
        finish = "stop"
        model = body.model

        from app.providers.session_context import (
            reset_llm_session_id,
            set_llm_session_id,
        )

        _token = set_llm_session_id(_session_id_for(messages, body.model))

        try:
            async for chunk in gateway.chat_stream(
                messages,
                body.model,
                tenant_id=tenant_id,
                max_tokens=body.effective_max_tokens,
                temperature=body.temperature,
                response_format=body.response_format,
            ):
                if chunk.model:
                    model = chunk.model
                if chunk.input_tokens:
                    total_input += chunk.input_tokens
                if chunk.output_tokens:
                    total_output += chunk.output_tokens
                if chunk.cached_tokens:
                    total_cached += chunk.cached_tokens

                if chunk.finish_reason == "error":
                    logger.warning(
                        "openai compat: stream provider error: %s", chunk.message or "-"
                    )
                    rate_limited = chunk.error_code == "rate_limited"
                    yield _sse(
                        {
                            "error": {
                                "message": chunk.message or "upstream inference failed",
                                "type": "rate_limit_error" if rate_limited else "upstream_error",
                                "code": "rate_limited" if rate_limited else "upstream_failed",
                            }
                        }
                    )
                    return
                if chunk.finish_reason:
                    finish = _finish_reason(chunk.finish_reason)

                if chunk.reasoning_content:
                    yield _frame({"reasoning_content": chunk.reasoning_content}, model=model)
                if chunk.content:
                    yield _frame({"content": chunk.content}, model=model)
        except Exception as exc:  # noqa: BLE001 — 流中途异常同样只能走错误帧
            logger.warning(
                "openai compat: stream failed: %s: %s", type(exc).__name__, exc
            )
            yield _sse(
                {
                    "error": {
                        "message": "upstream inference failed",
                        "type": "upstream_error",
                        "code": "upstream_failed",
                    }
                }
            )
            return
        finally:
            reset_llm_session_id(_token)

        yield _frame({}, finish=finish, model=model)
        yield _frame(
            {}, usage=_usage_block(total_input, total_output, total_cached), model=model
        )
        yield b"data: [DONE]\n\n"

    return StreamingResponse(
        _generate(),
        media_type="text/event-stream",
        headers={
            "Cache-Control": "no-cache",
            "Connection": "keep-alive",
            "X-Accel-Buffering": "no",
        },
    )
