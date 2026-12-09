from __future__ import annotations

import asyncio
import hmac
import logging
import os
from typing import Any

from fastapi import FastAPI, Header, HTTPException
from pydantic import BaseModel, Field

from app.adapter import (
    Adapter,
    PageIndexError,
    RequestContext,
    UnsupportedDocumentError,
    sdk_version,
)
from app.config import Config

logger = logging.getLogger(__name__)

SERVICE_VERSION = "1"
INDEX_SCHEMA_VERSION = 1

app = FastAPI(title="pageindex-search", docs_url=None, openapi_url=None, redoc_url=None)

_cfg: Config | None = None
_sem: asyncio.Semaphore | None = None
_redis_client: Any = None


def _answer_sem() -> asyncio.Semaphore:
    global _sem
    if _sem is None:
        _sem = asyncio.Semaphore(max(1, int(os.getenv("PAGEINDEX_MAX_CONCURRENCY") or 4)))
    return _sem


async def _redis() -> Any:
    global _redis_client
    if _redis_client is None:
        import redis.asyncio as aioredis

        _redis_client = aioredis.from_url(config().redis_url)
    return _redis_client


def config() -> Config:
    global _cfg
    if _cfg is None:
        _cfg = Config.from_env()
    return _cfg


def _require_internal_token(provided: str | None) -> None:
    expected = config().internal_token
    if not expected:
        raise HTTPException(status_code=503, detail="INTERNAL_TOKEN 未配置，服务拒绝工作")
    if not provided or not hmac.compare_digest(provided, expected):
        raise HTTPException(status_code=401, detail="invalid internal token")


class ContextBody(BaseModel):

    mode: str = "selfhosted"
    kb_id: str
    tenant_id: str = ""
    user_id: str = ""
    doc_ids: list[str] = Field(default_factory=list)
    index_ref: str = ""
    user_folder_id: str = ""
    api_key: str = ""
    llm: dict[str, Any] = Field(default_factory=dict)
    models: dict[str, str] = Field(default_factory=dict)

    def to_ctx(self) -> RequestContext:
        if self.mode not in ("selfhosted", "cloud"):
            raise HTTPException(status_code=400, detail=f"未知 mode: {self.mode!r}")
        return RequestContext(
            kb_id=self.kb_id,
            tenant_id=self.tenant_id,
            user_id=self.user_id,
            doc_ids=tuple(d for d in self.doc_ids if d),
            index_ref=self.index_ref,
            user_folder_id=self.user_folder_id,
            api_key=self.api_key,
            llm=dict(self.llm or {}),
        )


class AnswerBody(ContextBody):
    question: str


class DeleteBody(ContextBody):
    pageindex_doc_id: str


async def _adapter(body: ContextBody) -> tuple[Adapter, RequestContext]:
    from app import models as models_mod

    resolved = await models_mod.resolve(config())
    resolved = models_mod.apply_overrides(resolved, body.models)
    ctx = body.to_ctx()
    return Adapter(mode=ctx_mode(body), cfg=config(), models=resolved), ctx


def ctx_mode(body: ContextBody) -> str:
    return body.mode


async def _worker_alive() -> bool | None:
    async def _scan() -> bool:
        client = await _redis()
        async for _ in client.scan_iter(match="*engine:kb:worker:hb:*", count=100):
            return True
        return False

    try:
        return await asyncio.wait_for(_scan(), timeout=1.0)
    except Exception:  # noqa: BLE001 — 指标/健康辅助信息，取不到 ≠ 服务挂了
        return None


@app.get("/healthz")
async def healthz() -> dict[str, Any]:
    from app import models as models_mod

    resolved = await models_mod.resolve(config())
    health = Adapter(mode="selfhosted", cfg=config(), models=resolved).health(resolved)
    return {
        **health,
        "worker_alive": await _worker_alive(),
        "engine": sdk_version(),
        "service": "pageindex-search",
        "version": SERVICE_VERSION,
        "schema": INDEX_SCHEMA_VERSION,
    }


@app.get("/metrics")
async def metrics() -> Any:
    from fastapi.responses import PlainTextResponse

    from app.runtime import rkey

    depth = workers = processed = failed = 0
    try:
        client = await _redis()
        info = await client.xinfo_stream(config().kb_stream)
        depth = int(info.get("length", 0) or 0)
        workers = len([k async for k in client.scan_iter(match="*engine:kb:worker:hb:*")])
        stats = await client.hgetall(rkey("engine:kb:stats"))
        processed = int(stats.get(b"processed", 0) or 0)
        failed = int(stats.get(b"failed", 0) or 0)
    except Exception:  # noqa: BLE001
        pass
    body = "\n".join(
        [
            "# HELP kb_queue_depth Pending kb_index tasks",
            "# TYPE kb_queue_depth gauge",
            f"kb_queue_depth {depth}",
            "kb_workers_alive " + str(workers),
            f"kb_processed_total {processed}",
            f"kb_failed_total {failed}",
        ]
    )
    return PlainTextResponse(body + "\n")


@app.post("/v1/answer")
async def answer(
    body: AnswerBody, x_internal_token: str | None = Header(default=None)
) -> dict[str, Any]:
    _require_internal_token(x_internal_token)
    adapter, ctx = await _adapter(body)
    if not body.question.strip():
        raise HTTPException(status_code=400, detail="question 不能为空")
    try:
        async with _answer_sem():
            result = await asyncio.to_thread(adapter.answer, ctx, body.question.strip())
    except PageIndexError as exc:
        logger.warning("answer failed: ctx=%s err=%s", ctx.redacted(), exc)
        raise HTTPException(status_code=502, detail=str(exc)) from exc
    return {
        "answer": result.answer,
        "citations": result.citations,
        "engine": sdk_version(),
    }


@app.post("/v1/prepare")
async def prepare(
    body: ContextBody, x_internal_token: str | None = Header(default=None)
) -> dict[str, Any]:
    _require_internal_token(x_internal_token)
    adapter, ctx = await _adapter(body)
    try:
        if body.mode == "cloud":
            kb_folder, user_folder = await asyncio.to_thread(adapter.ensure_kb_folder, ctx)
            return {"index_ref": kb_folder, "user_folder_id": user_folder, "engine": sdk_version()}
    except PageIndexError as exc:
        raise HTTPException(status_code=502, detail=str(exc)) from exc
    return {"index_ref": adapter.storage_path(ctx), "user_folder_id": "", "engine": sdk_version()}


@app.post("/v1/delete")
async def delete(
    body: DeleteBody, x_internal_token: str | None = Header(default=None)
) -> dict[str, Any]:
    _require_internal_token(x_internal_token)
    ctx = body.to_ctx()
    await asyncio.to_thread(
        Adapter(mode=ctx_mode(body), cfg=config()).delete_document,
        ctx,
        body.pageindex_doc_id,
    )
    return {"deleted": body.pageindex_doc_id}


@app.post("/v1/supports")
async def supports(
    body: ContextBody, x_internal_token: str | None = Header(default=None), filename: str = ""
) -> dict[str, Any]:
    _require_internal_token(x_internal_token)
    adapter, _ctx = await _adapter(body)
    try:
        return {"supported": adapter.supports(filename)}
    except UnsupportedDocumentError as exc:  # pragma: no cover - supports 不抛
        return {"supported": False, "detail": str(exc)}
