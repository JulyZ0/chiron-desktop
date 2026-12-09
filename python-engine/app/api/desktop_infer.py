from __future__ import annotations

import logging
import time
from typing import Any, Literal, Self

from fastapi import APIRouter, HTTPException, Request
from pydantic import BaseModel, Field, model_validator

from app.redis_keys import rkey

logger = logging.getLogger(__name__)

router = APIRouter(tags=["desktop"])

IDEMPOTENCY_TTL_SECONDS = 60

USAGE_TTL_SECONDS = 40 * 24 * 3600

_INFLIGHT = "pending"

MAX_TOTAL_CHARS = 2_000_000

MAX_OUTPUT_TOKENS = 4096


class DesktopInferMessage(BaseModel):

    role: Literal["user"] = "user"
    content: str


class DesktopInferRequest(BaseModel):

    model: str = Field(min_length=1, max_length=200)
    messages: list[DesktopInferMessage] = Field(min_length=1, max_length=200)
    max_tokens: int = Field(default=1024, ge=1, le=MAX_OUTPUT_TOKENS)
    temperature: float = Field(default=0.7, ge=0.0, le=2.0)
    response_format: dict[str, Any] | None = None
    request_id: str = Field(default="", max_length=128)

    @model_validator(mode="after")
    def _enforce_total_chars(self) -> Self:
        total = sum(len(m.content) for m in self.messages)
        if total > MAX_TOTAL_CHARS:
            raise ValueError(
                f"messages too large: {total} chars > {MAX_TOTAL_CHARS}"
            )
        return self


class DesktopInferUsage(BaseModel):

    input_tokens: int = 0
    output_tokens: int = 0
    cached_tokens: int = 0


class DesktopInferResponse(BaseModel):
    content: str
    usage: DesktopInferUsage
    provider: str = ""
    model: str = ""




def _idem_key(tenant_id: int, request_id: str) -> str:
    return rkey(f"desktop:infer:idem:{tenant_id}:{request_id}")


def _usage_key(tenant_id: int, day: str) -> str:
    return rkey(f"desktop:infer:usage:{tenant_id}:{day}")


async def _redis_or_none() -> Any:
    try:
        from app.main import get_redis

        return await get_redis()
    except Exception as exc:  # noqa: BLE001 — 未初始化 / 连接失败同样降级
        logger.warning(
            "desktop infer: redis unavailable, idempotency and usage are skipped: %s: %s",
            type(exc).__name__,
            exc,
        )
        return None


async def _begin_request(
    redis: Any, tenant_id: int, request_id: str
) -> tuple[str, DesktopInferResponse | None]:
    key = _idem_key(tenant_id, request_id)
    try:
        claimed = await redis.set(key, _INFLIGHT, nx=True, ex=IDEMPOTENCY_TTL_SECONDS)
    except Exception as exc:  # noqa: BLE001 — 写不进去就当作没启用（fail-open）
        logger.warning(
            "desktop infer: idempotency claim failed (fail-open) request_id=%s: %s: %s",
            request_id,
            type(exc).__name__,
            exc,
        )
        return "unavailable", None
    if claimed:
        return "claimed", None

    try:
        raw = await redis.get(key)
    except Exception as exc:  # noqa: BLE001 — 读失败不能让用户白白被拒
        logger.warning(
            "desktop infer: idempotency read failed (fail-open) request_id=%s: %s: %s",
            request_id,
            type(exc).__name__,
            exc,
        )
        return "unavailable", None
    if not raw or raw == _INFLIGHT:
        return "pending", None
    try:
        return "replay", DesktopInferResponse.model_validate_json(raw)
    except Exception:  # noqa: BLE001 — 脏数据（旧格式/半截写入）当作“未完成”，本次请求继续
        logger.warning(
            "desktop infer: unreadable idempotency payload, treating as pending "
            "request_id=%s",
            request_id,
        )
        return "unavailable", None


async def _remember_response(redis: Any, tenant_id: int, request_id: str, resp: DesktopInferResponse) -> None:
    try:
        await redis.set(
            _idem_key(tenant_id, request_id),
            resp.model_dump_json(),
            ex=IDEMPOTENCY_TTL_SECONDS,
        )
    except Exception as exc:  # noqa: BLE001 — 去重失效不影响本次结果
        logger.warning(
            "desktop infer: idempotency store failed request_id=%s: %s: %s",
            request_id,
            type(exc).__name__,
            exc,
        )


async def _release_request_id(redis: Any, tenant_id: int, request_id: str) -> None:
    try:
        await redis.delete(_idem_key(tenant_id, request_id))
    except Exception as exc:  # noqa: BLE001 — 删不掉就等 60s 自然过期
        logger.warning(
            "desktop infer: idempotency release failed request_id=%s: %s: %s",
            request_id,
            type(exc).__name__,
            exc,
        )


async def _record_usage(redis: Any, tenant_id: int, usage: DesktopInferUsage) -> None:
    key = _usage_key(tenant_id, time.strftime("%Y-%m-%d", time.gmtime()))
    try:
        await redis.hincrby(key, "requests", 1)
        await redis.hincrby(key, "input_tokens", usage.input_tokens)
        await redis.hincrby(key, "output_tokens", usage.output_tokens)
        await redis.hincrby(key, "cached_tokens", usage.cached_tokens)
        await redis.expire(key, USAGE_TTL_SECONDS)
    except Exception as exc:  # noqa: BLE001 — 用量是账本，但记不上不能连坐本次响应
        logger.warning(
            "desktop infer: usage record failed tenant=%s: %s: %s",
            tenant_id,
            type(exc).__name__,
            exc,
        )


async def _run_inference(
    body: DesktopInferRequest, messages: list[dict[str, Any]], tenant_id: int
) -> DesktopInferResponse:
    from app.main import get_gateway

    try:
        gateway = await get_gateway()
    except RuntimeError:
        logger.warning(
            "desktop infer: engine gateway unavailable (request_id=%s)",
            body.request_id or "-",
        )
        raise HTTPException(status_code=502, detail="upstream inference failed") from None

    token = None
    if body.request_id:
        from app.providers.session_context import set_llm_session_id

        token = set_llm_session_id(body.request_id)

    try:
        resp = await gateway.chat(
            messages,
            body.model,
            tenant_id=tenant_id,
            max_tokens=body.max_tokens,
            temperature=body.temperature,
            response_format=body.response_format,
        )
    except Exception as exc:  # noqa: BLE001 — 上游任何异常都归一到 502（细节只进日志）
        logger.warning(
            "desktop infer: upstream failure (request_id=%s): %s: %s",
            body.request_id or "-",
            type(exc).__name__,
            exc,
        )
        raise HTTPException(status_code=502, detail="upstream inference failed") from None
    finally:
        if token is not None:
            from app.providers.session_context import reset_llm_session_id

            reset_llm_session_id(token)

    if resp.finish_reason == "error":
        logger.warning(
            "desktop infer: provider error (request_id=%s, provider=%s): %s",
            body.request_id or "-",
            resp.provider or "-",
            resp.message or "-",
        )
        raise HTTPException(status_code=502, detail="upstream inference failed")

    return DesktopInferResponse(
        content=resp.content or "",
        usage=DesktopInferUsage(
            input_tokens=resp.input_tokens,
            output_tokens=resp.output_tokens,
            cached_tokens=resp.cached_tokens,
        ),
        provider=resp.provider or "",
        model=resp.model or body.model,
    )


@router.post("/v1/desktop/infer")
async def desktop_infer(
    body: DesktopInferRequest, request: Request
) -> DesktopInferResponse:
    tenant_id = int(getattr(request.state, "tenant_id", 0) or 0)
    messages: list[dict[str, Any]] = [
        {"role": m.role, "content": m.content} for m in body.messages
    ]
    total_chars = sum(len(m.content) for m in body.messages)
    logger.info(
        "desktop infer: request_id=%s model=%s messages=%d chars=%d max_tokens=%d "
        "response_format=%s tenant=%s",
        body.request_id or "-",
        body.model,
        len(messages),
        total_chars,
        body.max_tokens,
        "yes" if body.response_format else "no",
        tenant_id,
    )

    redis = await _redis_or_none()
    idempotent = bool(body.request_id) and redis is not None
    if idempotent:
        state, prior = await _begin_request(redis, tenant_id, body.request_id)
        if state == "replay" and prior is not None:
            logger.info(
                "desktop infer: idempotent replay request_id=%s tenant=%s",
                body.request_id,
                tenant_id,
            )
            return prior
        if state == "pending":
            logger.info(
                "desktop infer: duplicate in-flight request_id=%s tenant=%s",
                body.request_id,
                tenant_id,
            )
            raise HTTPException(status_code=409, detail="duplicate request in progress")
        if state == "unavailable":
            idempotent = False

    try:
        result = await _run_inference(body, messages, tenant_id)
    except Exception:
        if idempotent:
            await _release_request_id(redis, tenant_id, body.request_id)
        raise
    except BaseException:
        raise

    if idempotent:
        await _remember_response(redis, tenant_id, body.request_id, result)
    if redis is not None:
        await _record_usage(redis, tenant_id, result.usage)
    return result
