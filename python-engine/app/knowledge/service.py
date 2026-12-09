from __future__ import annotations

import json
import logging
from dataclasses import asdict
from typing import Any

from app.knowledge.errors import KnowledgeError, ProviderUnavailableError
from app.knowledge.providers import registry
from app.knowledge.providers.base import (
    AnswerResult,
    ProviderContext,
)
from app.knowledge.status import STATUS_ERROR, STATUS_INDEXING
from app.tools.context import to_tenant_int

logger = logging.getLogger(__name__)

__all__ = ["STATUS_INDEXING"]


async def _pool() -> Any:
    from app.db import get_pool

    return get_pool()


def _as_dict(value: Any) -> dict[str, Any]:
    if isinstance(value, dict):
        return value
    if isinstance(value, str) and value:
        try:
            parsed = json.loads(value)
            return parsed if isinstance(parsed, dict) else {}
        except json.JSONDecodeError:
            return {}
    return {}


def _context(kb: Any, doc_ids: tuple[str, ...] = ()) -> ProviderContext:
    return ProviderContext(
        kb_id=str(kb["id"]),
        tenant_id=to_tenant_int(kb["tenant_id"]),
        user_id=str(kb["user_id"] or ""),
        index_ref=str(kb["index_ref"] or ""),
        config=_as_dict(kb["config"]),
        doc_ids=doc_ids,
    )


async def _set_kb_status(pool: Any, kb_id: str, status: str, error_message: str = "") -> None:
    await pool.execute(
        """UPDATE knowledge_bases
              SET status = $2, error_message = $3, updated_at = NOW()
            WHERE id = $1""",
        kb_id,
        status,
        error_message or None,
    )


async def _load_kb(pool: Any, kb_id: str) -> Any:
    kb = await pool.fetchrow(
        """SELECT id, tenant_id, user_id, provider, index_ref, config, status, enabled,
                  COALESCE(visibility, '') AS visibility
             FROM knowledge_bases WHERE id = $1""",
        kb_id,
    )
    if kb is None:
        raise KnowledgeError(f"knowledge base not found: {kb_id}")
    return kb


async def index_knowledge_base(*, kb_id: str, user_id: str) -> dict[str, Any]:
    raise KnowledgeError(
        "索引由 pageindex-worker 执行（引擎不装 PageIndex SDK）；请通过 "
        "POST /v1/kb/{id}/build 投递任务"
    )


class KnowledgeBaseDisabledError(KnowledgeError):
    pass


class KnowledgeAccessDeniedError(KnowledgeError):
    pass


def _require_caller_access(kb: Any, *, caller_user_id: str, caller_tenant_id: int) -> None:
    if not str(caller_user_id or "").strip():
        raise KnowledgeAccessDeniedError("knowledge access requires a caller identity")
    from app.kb_access import kb_access_allowed

    if not kb_access_allowed(kb, str(caller_user_id).strip(), int(caller_tenant_id or 0)):
        raise KnowledgeAccessDeniedError("knowledge base is not accessible to this caller")


def kb_enabled(kb_row: Any) -> bool:
    try:
        keys = kb_row.keys()
    except AttributeError:
        return True
    if "enabled" not in keys:
        return True
    value = kb_row["enabled"]
    return True if value is None else bool(value)


def _require_enabled(kb: Any) -> None:
    if not kb_enabled(kb):
        raise KnowledgeBaseDisabledError(
            "该知识库已停用；请在知识库详情页重新启用后再检索"
        )


async def answer_question(
    *, kb_id: str, user_id: str, question: str,
    caller_user_id: str = "",
    caller_tenant_id: int = 0,
) -> tuple[AnswerResult, str]:
    from app.knowledge import metrics

    started = metrics.RetrievalTimer()
    try:
        pool = await _pool()
        kb = await _load_kb(pool, kb_id)
        _require_enabled(kb)
        _require_caller_access(kb, caller_user_id=caller_user_id, caller_tenant_id=caller_tenant_id)

        provider, _settings, health = await registry.resolve_for_user(
            user_id, folder_id=str(kb["index_ref"] or "")
        )
        if provider is None or not health.ok:
            raise ProviderUnavailableError(health.detail or "provider 不可用")

        rows = await pool.fetch(
            """SELECT pageindex_doc_id FROM knowledge_documents
                WHERE knowledge_base_id = $1 AND status = 'ready'
                  AND pageindex_doc_id IS NOT NULL""",
            kb_id,
        )
        doc_ids = tuple(str(row["pageindex_doc_id"]) for row in rows if row["pageindex_doc_id"])
        ctx = _context(kb, doc_ids)
        result = await provider.answer(ctx, question=question)
    except Exception as exc:
        await metrics.record_retrieval(
            kb_id=kb_id,
            user_id=str(user_id or ""),
            latency_ms=started.elapsed_ms,
            error=exc,
        )
        raise

    citations = list(result.citations or [])
    answer = str(result.answer or "").strip()
    await metrics.record_retrieval(
        kb_id=kb_id,
        user_id=str(user_id or ""),
        hits=len(citations),
        zero_hit=not citations and not answer,
        latency_ms=started.elapsed_ms,
    )
    return result, provider.name


def serialize_answer(result: AnswerResult) -> dict[str, Any]:
    return {
        "answer": result.answer,
        "citations": [asdict(c) for c in result.citations],
    }


_STATUS_DOC_COLUMNS = (
    "id, name, status, page_count, error_message, file_size_bytes, updated_at"
)


async def index_status(*, kb_id: str) -> dict[str, Any]:
    from app.knowledge.progress import aggregate

    pool = await _pool()
    kb = await pool.fetchrow(
        """SELECT id, status, error_message, COALESCE(provider, '') AS provider,
                  (NOW() - updated_at) > interval '120 seconds' AS stale
             FROM knowledge_bases WHERE id = $1""",
        kb_id,
    )
    if kb is None:
        raise KnowledgeError(f"knowledge base not found: {kb_id}")
    rows = await pool.fetch(
        f"""SELECT {_STATUS_DOC_COLUMNS}
             FROM knowledge_documents
            WHERE knowledge_base_id = $1
            ORDER BY created_at""",
        kb_id,
    )
    result = aggregate(
        kb_id=kb_id,
        kb_status=str(kb["status"] or ""),
        kb_error=str(kb["error_message"] or ""),
        documents=list(rows),
    )
    if str(kb["provider"] or "") == "cloud":
        result["worker_alive"] = None
    else:
        alive = await _kb_worker_alive()
        result["worker_alive"] = alive
        if result.get("status") == STATUS_INDEXING and kb["stale"] and alive is False:
            result["status"] = STATUS_ERROR
            result["active"] = False
            result["error_message"] = (
                "索引执行器未运行（pageindex-worker 没有心跳），索引任务已中断；"
                "请重启知识库服务后点「重试」。"
            )
    return result


_worker_alive_at: float = 0.0
_worker_alive_value: bool | None = None


async def _kb_worker_alive() -> bool | None:
    import time

    global _worker_alive_at, _worker_alive_value

    now = time.monotonic()
    if now - _worker_alive_at < 10.0:
        return _worker_alive_value
    value: bool | None
    try:
        from app.redis_client import get_redis

        redis = await get_redis()
        value = False
        async for _ in redis.scan_iter(match="*engine:kb:worker:hb:*", count=100):
            value = True
            break
    except Exception:  # noqa: BLE001 — 状态端点的增强信息，查不到不判死
        value = None
    _worker_alive_at, _worker_alive_value = now, value
    return value
