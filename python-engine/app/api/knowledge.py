from __future__ import annotations

import base64
import logging
import uuid
from datetime import UTC, datetime
from typing import Any

from fastapi import APIRouter, HTTPException, Query, Request
from pydantic import BaseModel

from app.config import DEFAULT_TENANT_ID
from app.db import get_pool
from app.kb_access import kb_access_allowed
from app.knowledge import blob, settings_store
from app.knowledge import status as kb_status
from app.knowledge.errors import KnowledgeError, ProviderUnavailableError
from app.knowledge.providers import registry
from app.knowledge.providers.base import (
    KNOWN_PROVIDERS,
    STATUS_DISABLED,
    STATUS_ERROR,
    is_known_provider,
)
from app.knowledge.service import answer_question, index_status, kb_enabled
from app.tools.context import to_tenant_int

logger = logging.getLogger(__name__)

router = APIRouter(prefix="/v1/kb", tags=["knowledge"])

MAX_UPLOAD_BYTES = 64 * 1024 * 1024

_TEXT_PREVIEW_SUFFIXES = {".txt", ".md", ".csv", ".json", ".html", ".htm", ".log"}

_PREVIEW_CHARS = 10000

_PREVIEW_PAGE_LIMIT = 5000

_PREVIEW_MAX_CHARS = 200_000

_ALLOWED_VISIBILITY = ("public", "private", "tenant")


def _now_naive() -> datetime:
    return datetime.now(UTC).replace(tzinfo=None)




class KnowledgeBaseCreate(BaseModel):
    name: str
    description: str = ""
    provider: str = ""
    visibility: str = "private"


class KnowledgeBaseUpdate(BaseModel):
    name: str | None = None
    description: str | None = None
    visibility: str | None = None
    index_model: str | None = None
    chat_model: str | None = None


class KBEnabledUpdate(BaseModel):

    enabled: bool


class DocumentUpload(BaseModel):
    name: str
    file_type: str = ""
    file_size_bytes: int = 0
    content: str = ""


class BuildBody(BaseModel):
    force: bool = False


REINDEX_SCOPE_FAILED = "failed"
REINDEX_SCOPE_ALL = "all"
REINDEX_SCOPE_DOC = "doc"
REINDEX_SCOPES: tuple[str, ...] = (
    REINDEX_SCOPE_FAILED,
    REINDEX_SCOPE_ALL,
    REINDEX_SCOPE_DOC,
)


class ReindexBody(BaseModel):
    scope: str = REINDEX_SCOPE_FAILED
    doc_id: str = ""


class KBQuery(BaseModel):
    query: str
    top_k: int = 5


class UserSettingsUpdate(BaseModel):
    provider: str
    cloud_api_key: str | None = None



_KB_COLUMNS = (
    "id, name, COALESCE(description, '') AS description, provider, visibility, status, enabled, "
    "document_count, total_size_bytes, config, error_message, created_at, updated_at"
)


def _row_enabled(data: dict[str, Any]) -> bool:
    value = data.get("enabled")
    return True if value is None else bool(value)


def _serialize_kb(row: Any) -> dict[str, Any]:
    data = dict(row)
    models = settings_store.kb_model_overrides(data.get("config"))
    return {
        "id": data["id"],
        "name": data["name"],
        "description": data.get("description") or "",
        "provider": data["provider"],
        "visibility": data["visibility"],
        "status": data["status"],
        "enabled": _row_enabled(data),
        "document_count": data.get("document_count", 0),
        "total_size_bytes": data.get("total_size_bytes", 0),
        "credits_consumed": data.get("credits_consumed", 0),
        "error_message": data.get("error_message") or "",
        "index_model": models.get("index_model", ""),
        "chat_model": models.get("chat_model", ""),
        "config": _maybe_json(data.get("config")),
        "created_at": _iso(data.get("created_at")),
        "updated_at": _iso(data.get("updated_at")),
    }


def _serialize_doc(row: Any) -> dict[str, Any]:
    data = dict(row)
    return {
        "id": data["id"],
        "knowledge_base_id": data["knowledge_base_id"],
        "name": data["name"],
        "file_type": data.get("file_type") or "",
        "file_size_bytes": data.get("file_size_bytes", 0),
        "page_count": data.get("page_count", 0),
        "status": data["status"],
        "pageindex_doc_id": data.get("pageindex_doc_id") or "",
        "error_message": data.get("error_message") or "",
        "metadata": _maybe_json(data.get("metadata")),
        "created_at": _iso(data.get("created_at")),
        "updated_at": _iso(data.get("updated_at")),
    }


def _iso(value: Any) -> str:
    return value.isoformat() if isinstance(value, datetime) else (str(value) if value else "")


def _maybe_json(value: Any) -> Any:
    if isinstance(value, (dict, list)):
        return value
    if isinstance(value, str) and value:
        import json

        try:
            return json.loads(value)
        except json.JSONDecodeError:
            return None
    return None




def _require_kb_access(kb_row: Any, user_id: str, tenant_id: int, *, action: str) -> None:
    if not kb_access_allowed(kb_row, user_id, tenant_id):
        raise HTTPException(
            status_code=403, detail=f"not authorized to {action} this knowledge base"
        )


async def _load_user_provider(user_id: str) -> str:
    stored = await settings_store.load(user_id)
    provider = settings_store.effective_provider_name(stored)
    if not provider:
        raise HTTPException(
            status_code=400,
            detail=(
                "知识库检索服务未就绪：内置服务未启动（KNOWLEDGE_SERVICE_URL 未配置），"
                "且尚未选择 provider（自托管 / PageIndex Cloud）。请重启应用或到「知识库设置」选择"
            ),
        )
    return provider


async def _assert_provider_matches(*, user_id: str, kb_provider: str) -> None:
    current = await _load_user_provider(user_id)
    if current != kb_provider:
        raise HTTPException(
            status_code=409,
            detail=(
                f"该知识库使用 {kb_provider}，与当前设置 {current} 不一致；"
                "请先切换设置或改用一致的知识库"
            ),
        )


async def _resolve_provider_or_error(*, user_id: str, index_ref: str = "") -> Any:
    provider, _settings, health = await registry.resolve_for_user(user_id, folder_id=index_ref)
    if provider is None or not health.ok:
        raise HTTPException(
            status_code=503, detail=health.detail or "知识库 provider 不可用"
        )
    return provider




async def list_knowledge_bases(user_id: str, tenant_id: int = 0) -> dict[str, Any]:
    try:
        pool = get_pool()
    except RuntimeError:
        return {"knowledge_bases": [], "count": 0}

    rows = await pool.fetch(
        f"""SELECT {_KB_COLUMNS}
             FROM knowledge_bases
            WHERE user_id = $1
               OR visibility = 'public'
               OR (visibility = 'tenant' AND tenant_id = $2)
            ORDER BY created_at DESC""",
        user_id,
        tenant_id or DEFAULT_TENANT_ID,
    )
    kbs = [_serialize_kb(row) for row in rows]
    return {"knowledge_bases": kbs, "count": len(kbs)}


async def create_knowledge_base(
    *,
    user_id: str,
    tenant_id: int,
    name: str,
    description: str = "",
    provider: str = "",
    visibility: str = "private",
) -> dict[str, Any]:
    if not name or not name.strip():
        raise HTTPException(status_code=400, detail="name must not be empty")
    if visibility not in _ALLOWED_VISIBILITY:
        raise HTTPException(
            status_code=400, detail="visibility must be 'public', 'private', or 'tenant'"
        )

    current_provider = await _load_user_provider(user_id)
    if provider and not is_known_provider(provider):
        raise HTTPException(
            status_code=400, detail=f"provider must be one of {KNOWN_PROVIDERS}"
        )
    if provider and provider != current_provider:
        raise HTTPException(
            status_code=409,
            detail=f"知识库 provider 必须与当前设置一致（当前为 {current_provider}）",
        )
    effective_provider = current_provider

    pool = get_pool()
    kb_id = str(uuid.uuid4())
    await pool.execute(
        """INSERT INTO knowledge_bases
               (id, tenant_id, user_id, name, description, provider, visibility, status,
                config, created_at, updated_at)
           VALUES ($1, $2, $3, $4, $5, $6, $7, $8, '{}'::jsonb, $9, $9)""",
        kb_id,
        tenant_id or DEFAULT_TENANT_ID,
        user_id,
        name.strip(),
        description,
        effective_provider,
        visibility,
        STATUS_DISABLED,
        _now_naive(),
    )
    logger.info("knowledge base created id=%s provider=%s", kb_id, effective_provider)
    return await get_knowledge_base(kb_id, user_id, tenant_id)


async def get_knowledge_base(kb_id: str, user_id: str, tenant_id: int = 0) -> dict[str, Any]:
    pool = get_pool()
    row = await pool.fetchrow(
        f"""SELECT {_KB_COLUMNS}
             FROM knowledge_bases
            WHERE id = $1
              AND (user_id = $2
                   OR visibility = 'public'
                   OR (visibility = 'tenant' AND tenant_id = $3))""",
        kb_id,
        user_id,
        tenant_id or DEFAULT_TENANT_ID,
    )
    if row is None:
        raise HTTPException(status_code=404, detail="knowledge base not found")
    return _serialize_kb(row)


async def update_knowledge_base(
    kb_id: str,
    user_id: str,
    name: str | None = None,
    description: str | None = None,
    visibility: str | None = None,
    index_model: str | None = None,
    chat_model: str | None = None,
) -> dict[str, Any]:
    pool = get_pool()
    existing = await pool.fetchrow(
        "SELECT id, user_id FROM knowledge_bases WHERE id = $1", kb_id
    )
    if existing is None:
        raise HTTPException(status_code=404, detail="knowledge base not found")
    if existing["user_id"] != user_id:
        raise HTTPException(
            status_code=403, detail="not authorized to update this knowledge base"
        )

    models_changed = index_model is not None or chat_model is not None
    if models_changed:
        try:
            models = await settings_store.save_kb_models(
                kb_id=kb_id, index_model=index_model, chat_model=chat_model
            )
        except KnowledgeError as exc:
            raise HTTPException(status_code=400, detail=str(exc)) from exc
    else:
        models = settings_store.kb_model_overrides(
            await pool.fetchval("SELECT config FROM knowledge_bases WHERE id = $1", kb_id)
        )

    updates: list[str] = []
    params: list[Any] = []
    if name is not None:
        if not name.strip():
            raise HTTPException(status_code=400, detail="name must not be empty")
        params.append(name.strip())
        updates.append(f"name = ${len(params)}")
    if description is not None:
        params.append(description)
        updates.append(f"description = ${len(params)}")
    if visibility is not None:
        if visibility not in _ALLOWED_VISIBILITY:
            raise HTTPException(
                status_code=400, detail="visibility must be 'public', 'private', or 'tenant'"
            )
        params.append(visibility)
        updates.append(f"visibility = ${len(params)}")

    if not updates:
        if not models_changed:
            raise HTTPException(status_code=400, detail="no fields to update")
        return {
            "id": kb_id,
            "updated": True,
            "index_model": models.get("index_model", ""),
            "chat_model": models.get("chat_model", ""),
        }

    params.append(kb_id)
    await pool.execute(
        f"UPDATE knowledge_bases SET {', '.join(updates)}, updated_at = NOW() WHERE id = ${len(params)}",
        *params,
    )
    return {
        "id": kb_id,
        "updated": True,
        "index_model": models.get("index_model", ""),
        "chat_model": models.get("chat_model", ""),
    }


async def set_knowledge_base_enabled(
    kb_id: str, user_id: str, enabled: bool, tenant_id: int = 0
) -> dict[str, Any]:
    pool = get_pool()
    row = await pool.fetchrow(
        "SELECT id, user_id FROM knowledge_bases WHERE id = $1", kb_id
    )
    if row is None or str(row["user_id"] or "") != user_id:
        raise HTTPException(status_code=404, detail="knowledge base not found")

    await pool.execute(
        """UPDATE knowledge_bases
              SET enabled = $2, updated_at = NOW()
            WHERE id = $1""",
        kb_id,
        bool(enabled),
    )
    logger.info("knowledge base enabled=%s id=%s", bool(enabled), kb_id)
    return {"id": kb_id, "enabled": bool(enabled)}


async def delete_knowledge_base(
    kb_id: str, user_id: str, is_admin: bool = False
) -> dict[str, Any]:
    pool = get_pool()
    kb = await pool.fetchrow(
        "SELECT id, user_id, tenant_id, provider, index_ref FROM knowledge_bases WHERE id = $1",
        kb_id,
    )
    if kb is None:
        raise HTTPException(status_code=404, detail="knowledge base not found")
    if not is_admin and kb["user_id"] != user_id:
        raise HTTPException(
            status_code=403, detail="not authorized to delete this knowledge base"
        )

    docs = await pool.fetch(
        """SELECT id, storage_key, pageindex_doc_id FROM knowledge_documents
            WHERE knowledge_base_id = $1""",
        kb_id,
    )

    if kb["provider"] == "cloud" or kb["provider"] == "selfhosted":
        try:
            provider, _st, health = await registry.resolve_for_user(
                str(kb["user_id"]), folder_id=str(kb["index_ref"] or "")
            )
        except Exception as exc:  # noqa: BLE001
            provider, health = None, None
            logger.warning("knowledge delete: provider resolve failed kb=%s: %s", kb_id, exc)
        if provider is not None and health is not None and health.ok:
            for doc in docs:
                pageindex_doc_id = str(doc["pageindex_doc_id"] or "")
                if not pageindex_doc_id:
                    continue
                try:
                    await provider.delete_document(
                        _context_for(kb), pageindex_doc_id=pageindex_doc_id
                    )
                except Exception as exc:  # noqa: BLE001
                    logger.warning(
                        "knowledge delete: provider delete failed kb=%s doc=%s: %s",
                        kb_id,
                        doc["id"],
                        exc,
                    )

    store = blob.get_blob_store()
    for doc in docs:
        storage_key = str(doc["storage_key"] or "")
        if not storage_key:
            continue
        try:
            store.delete(storage_key)
        except Exception as exc:  # noqa: BLE001
            logger.warning("knowledge delete: blob delete failed key=%s: %s", storage_key, exc)

    await pool.execute("DELETE FROM knowledge_bases WHERE id = $1", kb_id)
    logger.info("knowledge base deleted id=%s", kb_id)
    return {"id": kb_id, "deleted": True}


def _context_for(kb: Any) -> Any:
    from app.knowledge.providers.base import ProviderContext

    return ProviderContext(
        kb_id=str(kb["id"]),
        tenant_id=to_tenant_int(kb["tenant_id"]),
        user_id=str(kb["user_id"] or ""),
        index_ref=str(kb["index_ref"] or ""),
    )




async def upload_document(
    *,
    kb_id: str,
    user_id: str,
    name: str,
    file_type: str = "",
    file_size_bytes: int = 0,
    content: bytes | None = None,
) -> dict[str, Any]:
    if not name or not name.strip():
        raise HTTPException(status_code=400, detail="document name must not be empty")

    pool = get_pool()
    kb = await pool.fetchrow(
        "SELECT id, tenant_id, user_id, provider, status FROM knowledge_bases WHERE id = $1",
        kb_id,
    )
    if kb is None:
        raise HTTPException(status_code=404, detail="knowledge base not found")
    if kb["user_id"] != user_id:
        raise HTTPException(
            status_code=403, detail="not authorized to upload to this knowledge base"
        )
    await _assert_provider_matches(user_id=str(user_id), kb_provider=str(kb["provider"]))

    payload = content or b""
    if len(payload) > MAX_UPLOAD_BYTES:
        raise HTTPException(
            status_code=413,
            detail=f"文件超过上限（{MAX_UPLOAD_BYTES // (1024 * 1024)} MB）",
        )

    provider = await _resolve_provider_or_error(user_id=str(user_id))
    if not provider.supports(name):
        raise HTTPException(
            status_code=400,
            detail=f"当前 provider 不支持该文件类型（{name.rsplit('.', 1)[-1] if '.' in name else '未知'}）",
        )

    doc_id = str(uuid.uuid4())
    storage_key = blob.build_key(to_tenant_int(kb["tenant_id"]), kb_id, doc_id, name.strip())
    store = blob.get_blob_store()
    import asyncio

    try:
        await asyncio.to_thread(store.put, storage_key, payload, _content_type(name, file_type))
    except Exception as exc:  # noqa: BLE001 — 对象存储故障是 503（可重试），不是 500
        logger.error("knowledge upload: blob put failed kb=%s: %s", kb_id, exc)
        raise HTTPException(status_code=503, detail=f"原文存储不可用: {exc}") from exc

    now = _now_naive()
    await pool.execute(
        """INSERT INTO knowledge_documents
               (id, knowledge_base_id, tenant_id, user_id, name, file_type, file_size_bytes,
                storage_key, status, created_at, updated_at)
           VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'pending', $9, $9)""",
        doc_id,
        kb_id,
        to_tenant_int(kb["tenant_id"]) or DEFAULT_TENANT_ID,
        user_id,
        name.strip(),
        (file_type or name.rsplit(".", 1)[-1]).lower(),
        file_size_bytes or len(payload),
        storage_key,
        now,
    )
    await _refresh_kb_stats(pool, kb_id)
    return await _get_document_row(pool, kb_id, doc_id)


def _content_type(name: str, file_type: str) -> str:
    suffix = (file_type or name.rsplit(".", 1)[-1] or "").lower().lstrip(".")
    return {
        "pdf": "application/pdf",
        "docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
        "doc": "application/msword",
        "pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
        "txt": "text/plain",
        "md": "text/markdown",
    }.get(suffix, "application/octet-stream")


async def list_documents(kb_id: str, user_id: str, tenant_id: int = 0) -> dict[str, Any]:
    pool = get_pool()
    kb = await pool.fetchrow(
        "SELECT id, user_id, visibility, tenant_id FROM knowledge_bases WHERE id = $1", kb_id
    )
    if kb is None:
        raise HTTPException(status_code=404, detail="knowledge base not found")
    _require_kb_access(kb, user_id, tenant_id, action="view")

    rows = await pool.fetch(
        """SELECT id, knowledge_base_id, name, file_type, file_size_bytes, page_count, status,
                  pageindex_doc_id, error_message, metadata, created_at, updated_at
             FROM knowledge_documents
            WHERE knowledge_base_id = $1
            ORDER BY created_at DESC""",
        kb_id,
    )
    docs = [_serialize_doc(row) for row in rows]
    return {"documents": docs, "count": len(docs)}


async def _get_document_row(pool: Any, kb_id: str, doc_id: str) -> dict[str, Any]:
    row = await pool.fetchrow(
        """SELECT id, knowledge_base_id, name, file_type, file_size_bytes, page_count, status,
                  pageindex_doc_id, error_message, metadata, created_at, updated_at
             FROM knowledge_documents WHERE id = $1 AND knowledge_base_id = $2""",
        doc_id,
        kb_id,
    )
    if row is None:
        raise HTTPException(status_code=404, detail="document not found")
    return _serialize_doc(row)


async def _refresh_kb_stats(pool: Any, kb_id: str) -> None:
    await pool.execute(
        """UPDATE knowledge_bases
              SET document_count = (SELECT COUNT(*) FROM knowledge_documents WHERE knowledge_base_id = $1),
                  total_size_bytes = COALESCE(
                      (SELECT SUM(file_size_bytes) FROM knowledge_documents WHERE knowledge_base_id = $1), 0),
                  updated_at = NOW()
            WHERE id = $1""",
        kb_id,
    )


async def delete_document(kb_id: str, user_id: str, doc_id: str) -> dict[str, Any]:
    pool = get_pool()
    kb = await pool.fetchrow(
        "SELECT id, user_id, tenant_id, provider, index_ref FROM knowledge_bases WHERE id = $1",
        kb_id,
    )
    if kb is None:
        raise HTTPException(status_code=404, detail="knowledge base not found")
    if kb["user_id"] != user_id:
        raise HTTPException(status_code=403, detail="not authorized to delete documents")

    doc = await pool.fetchrow(
        """SELECT id, storage_key, pageindex_doc_id FROM knowledge_documents
            WHERE id = $1 AND knowledge_base_id = $2""",
        doc_id,
        kb_id,
    )
    if doc is None:
        raise HTTPException(status_code=404, detail="document not found")

    pageindex_doc_id = str(doc["pageindex_doc_id"] or "")
    if pageindex_doc_id:
        try:
            provider, _st, health = await registry.resolve_for_user(
                str(kb["user_id"]), folder_id=str(kb["index_ref"] or "")
            )
            if provider is not None and health.ok:
                await provider.delete_document(
                    _context_for(kb), pageindex_doc_id=pageindex_doc_id
                )
        except Exception as exc:  # noqa: BLE001 — 与整库删除同一条取舍
            logger.warning("knowledge delete doc: provider delete failed doc=%s: %s", doc_id, exc)

    storage_key = str(doc["storage_key"] or "")
    if storage_key:
        try:
            blob.get_blob_store().delete(storage_key)
        except Exception as exc:  # noqa: BLE001
            logger.warning("knowledge delete doc: blob delete failed key=%s: %s", storage_key, exc)

    await pool.execute(
        "DELETE FROM knowledge_documents WHERE id = $1 AND knowledge_base_id = $2", doc_id, kb_id
    )
    await _refresh_kb_stats(pool, kb_id)
    return {"id": doc_id, "knowledge_base_id": kb_id, "deleted": True}




async def _enqueue_kb_index(
    *, kb_id: str, user_id: str, tenant_id: int, force: bool = False
) -> str:
    from app.queue.producer import QueueProducer
    from app.redis_client import get_redis

    redis = await get_redis()
    try:
        producer = QueueProducer(redis)
        return await producer.enqueue(
            "kb_index",
            tenant_id=to_tenant_int(tenant_id or DEFAULT_TENANT_ID),
            payload={"kb_id": kb_id, "user_id": user_id, "force": bool(force)},
        )
    finally:
        await redis.aclose()


async def build_knowledge_base(
    kb_id: str, user_id: str, tenant_id: int = 0, force: bool = False
) -> dict[str, Any]:
    pool = get_pool()
    kb = await pool.fetchrow(
        "SELECT id, user_id, provider, status, enabled, document_count FROM knowledge_bases WHERE id = $1",
        kb_id,
    )
    if kb is None:
        raise HTTPException(status_code=404, detail="knowledge base not found")
    if kb["user_id"] != user_id:
        raise HTTPException(
            status_code=403, detail="not authorized to build this knowledge base"
        )
    if not kb_enabled(kb):
        raise HTTPException(
            status_code=409,
            detail="knowledge base is disabled; enable it before building the index",
        )
    if (kb["document_count"] or 0) == 0:
        raise HTTPException(
            status_code=400, detail="cannot build knowledge base with no documents"
        )
    await _assert_provider_matches(user_id=str(user_id), kb_provider=str(kb["provider"]))
    provider = await _resolve_provider_or_error(user_id=str(user_id))
    probe = getattr(provider, "probe", None)
    if probe is not None:
        try:
            health = await probe()
        except Exception as exc:  # noqa: BLE001 — 探测异常等价于服务不可用
            raise HTTPException(
                status_code=503, detail=f"索引服务探测失败：{exc}"
            ) from exc
        if not getattr(health, "ok", True):
            raise HTTPException(
                status_code=503,
                detail=f"索引服务不可用：{getattr(health, 'detail', '') or '未知原因'}",
            )

    previous_status = str(kb["status"] or "")
    await pool.execute(
        """UPDATE knowledge_bases
              SET status = $2, error_message = NULL, updated_at = NOW()
            WHERE id = $1""",
        kb_id,
        kb_status.STATUS_INDEXING,
    )
    try:
        task_id = await _enqueue_kb_index(
            kb_id=kb_id, user_id=user_id, tenant_id=tenant_id, force=force
        )
    except Exception:
        await pool.execute(
            "UPDATE knowledge_bases SET status = $2, updated_at = NOW() WHERE id = $1",
            kb_id,
            previous_status or kb_status.STATUS_ERROR,
        )
        raise
    return {
        "status": kb_status.STATUS_INDEXING,
        "task_id": task_id,
        "provider": kb["provider"],
        "force": bool(force),
    }


REINDEX_LOCK_TTL_SECONDS = 60


async def _acquire_reindex_lock(kb_id: str) -> tuple[bool, Any]:
    from app.redis_client import get_redis
    from app.redis_keys import rkey

    try:
        redis = await get_redis()
    except Exception as exc:  # noqa: BLE001 — 缓存故障不阻断重建
        logger.warning("reindex lock: redis unavailable (fail-open) kb=%s: %s", kb_id, exc)
        return True, None
    if redis is None:
        return True, None
    try:
        got = await redis.set(
            rkey(f"engine:kb:reindex:{kb_id}"), "1", nx=True, ex=REINDEX_LOCK_TTL_SECONDS
        )
    except Exception as exc:  # noqa: BLE001
        logger.warning("reindex lock: claim failed (fail-open) kb=%s: %s", kb_id, exc)
        return True, None
    return bool(got), redis


async def _release_reindex_lock(kb_id: str, redis: Any) -> None:
    if redis is None:
        return
    from app.redis_keys import rkey

    try:
        await redis.delete(rkey(f"engine:kb:reindex:{kb_id}"))
    except Exception:  # noqa: BLE001 — 释放失败由 TTL 兜底
        logger.debug("reindex lock: release failed kb=%s", kb_id, exc_info=True)


async def get_index_status(
    kb_id: str, user_id: str, tenant_id: int = 0
) -> dict[str, Any]:
    pool = get_pool()
    kb = await pool.fetchrow(
        "SELECT id, user_id, visibility, tenant_id FROM knowledge_bases WHERE id = $1", kb_id
    )
    if kb is None:
        raise HTTPException(status_code=404, detail="knowledge base not found")
    _require_kb_access(kb, user_id, tenant_id, action="view")

    try:
        return await index_status(kb_id=kb_id)
    except KnowledgeError as exc:
        raise HTTPException(status_code=404, detail=str(exc)) from exc


async def get_knowledge_stats(
    kb_id: str, user_id: str, tenant_id: int = 0
) -> dict[str, Any]:
    from app.knowledge import metrics

    pool = get_pool()
    kb = await pool.fetchrow(
        "SELECT id, user_id, visibility, tenant_id FROM knowledge_bases WHERE id = $1", kb_id
    )
    if kb is None:
        raise HTTPException(status_code=404, detail="knowledge base not found")
    _require_kb_access(kb, user_id, tenant_id, action="view")
    return await metrics.summary(kb_id=kb_id, user_id=user_id)


async def reindex_knowledge_base(
    kb_id: str,
    user_id: str,
    tenant_id: int = 0,
    scope: str = REINDEX_SCOPE_FAILED,
    doc_id: str = "",
) -> dict[str, Any]:
    if scope not in REINDEX_SCOPES:
        raise HTTPException(status_code=400, detail=f"scope must be one of {REINDEX_SCOPES}")
    doc_id = (doc_id or "").strip()
    if scope == REINDEX_SCOPE_DOC and not doc_id:
        raise HTTPException(status_code=400, detail="scope=doc requires doc_id")

    pool = get_pool()
    kb = await pool.fetchrow(
        """SELECT id, user_id, provider, status, enabled, document_count
             FROM knowledge_bases WHERE id = $1""",
        kb_id,
    )
    if kb is None:
        raise HTTPException(status_code=404, detail="knowledge base not found")
    if kb["user_id"] != user_id:
        raise HTTPException(
            status_code=403, detail="not authorized to reindex this knowledge base"
        )
    if not kb_enabled(kb):
        raise HTTPException(
            status_code=409,
            detail="knowledge base is disabled; enable it before reindexing",
        )
    if (kb["document_count"] or 0) == 0:
        raise HTTPException(
            status_code=400, detail="cannot reindex knowledge base with no documents"
        )
    if scope == REINDEX_SCOPE_DOC:
        target = await pool.fetchrow(
            """SELECT id FROM knowledge_documents
                WHERE id = $1 AND knowledge_base_id = $2""",
            doc_id,
            kb_id,
        )
        if target is None:
            raise HTTPException(
                status_code=404, detail="document not found in this knowledge base"
            )
    await _assert_provider_matches(user_id=str(user_id), kb_provider=str(kb["provider"]))
    await _resolve_provider_or_error(user_id=str(user_id))

    previous_status = str(kb["status"] or "")
    if previous_status == kb_status.STATUS_INDEXING:
        return {
            "status": kb_status.STATUS_INDEXING,
            "enqueued": False,
            "reason": "already indexing",
            "scope": scope,
            "count": 0,
            "task_id": "",
        }

    counts = await pool.fetchrow(
        """SELECT COUNT(*) FILTER (WHERE status = 'error') AS failed,
                  COUNT(*) FILTER (WHERE status <> 'ready') AS not_ready
             FROM knowledge_documents WHERE knowledge_base_id = $1""",
        kb_id,
    )
    failed_count = int((counts or {}).get("failed", 0) or 0)
    not_ready = int((counts or {}).get("not_ready", 0) or 0)
    if scope == REINDEX_SCOPE_FAILED and failed_count == 0 and not_ready == 0:
        return {
            "status": previous_status or kb_status.STATUS_READY,
            "enqueued": False,
            "reason": "no failed documents",
            "scope": scope,
            "count": 0,
            "task_id": "",
        }

    acquired, redis = await _acquire_reindex_lock(kb_id)
    if not acquired:
        raise HTTPException(
            status_code=409,
            detail="a reindex request for this knowledge base is already in flight",
        )
    try:
        if scope == REINDEX_SCOPE_FAILED:
            await pool.execute(
                """UPDATE knowledge_documents
                      SET status = 'pending', error_message = NULL, updated_at = NOW()
                    WHERE knowledge_base_id = $1 AND status = 'error'""",
                kb_id,
            )
        elif scope == REINDEX_SCOPE_DOC:
            await pool.execute(
                """UPDATE knowledge_documents
                      SET status = 'pending', error_message = NULL, updated_at = NOW()
                    WHERE id = $1 AND knowledge_base_id = $2""",
                doc_id,
                kb_id,
            )
        await pool.execute(
            """UPDATE knowledge_bases
                  SET status = $2, error_message = NULL, updated_at = NOW()
                WHERE id = $1""",
            kb_id,
            kb_status.STATUS_INDEXING,
        )
        try:
            task_id = await _enqueue_kb_index(
                kb_id=kb_id,
                user_id=user_id,
                tenant_id=tenant_id,
                force=scope == REINDEX_SCOPE_ALL,
            )
        except Exception as exc:  # noqa: BLE001 — 投递失败必须回滚状态，否则界面永远"索引中"
            await pool.execute(
                """UPDATE knowledge_bases SET status = $2, updated_at = NOW() WHERE id = $1""",
                kb_id,
                previous_status or kb_status.STATUS_ERROR,
            )
            logger.error("reindex: enqueue failed kb=%s: %s", kb_id, exc)
            raise HTTPException(status_code=503, detail=f"索引任务投递失败: {exc}") from exc
    finally:
        await _release_reindex_lock(kb_id, redis)

    logger.info(
        "reindex enqueued kb=%s scope=%s doc=%s task=%s failed=%d",
        kb_id,
        scope,
        doc_id,
        task_id,
        failed_count,
    )
    if scope == REINDEX_SCOPE_ALL:
        count = int(kb["document_count"] or 0)
    elif scope == REINDEX_SCOPE_DOC:
        count = 1
    else:
        count = max(failed_count, 0)
    return {
        "status": kb_status.STATUS_INDEXING,
        "enqueued": True,
        "scope": scope,
        "count": count,
        "not_ready": not_ready,
        "task_id": task_id,
        "provider": kb["provider"],
        **({"doc_id": doc_id} if scope == REINDEX_SCOPE_DOC else {}),
    }


async def query_knowledge_base(
    *, kb_id: str, user_id: str, query: str, tenant_id: int = 0, top_k: int = 5
) -> dict[str, Any]:
    if not query or not query.strip():
        raise HTTPException(status_code=400, detail="query must not be empty")

    pool = get_pool()
    kb = await pool.fetchrow(
        "SELECT id, user_id, visibility, tenant_id, provider FROM knowledge_bases WHERE id = $1",
        kb_id,
    )
    if kb is None:
        raise HTTPException(status_code=404, detail="knowledge base not found")
    _require_kb_access(kb, user_id, tenant_id, action="query")
    await _assert_provider_matches(user_id=str(user_id), kb_provider=str(kb["provider"]))

    try:
        result, provider_name = await answer_question(
            kb_id=kb_id,
            user_id=user_id,
            question=query.strip(),
            caller_user_id=str(user_id),
            caller_tenant_id=int(tenant_id or 0),
        )
    except ProviderUnavailableError as exc:
        raise HTTPException(status_code=503, detail=str(exc)) from exc
    except KnowledgeError as exc:
        raise HTTPException(status_code=502, detail=str(exc)) from exc

    return {
        "provider": provider_name,
        "answer": result.answer,
        "citations": [
            {
                "doc_name": c.doc_name,
                "page": c.page,
                "block_id": c.block_id,
                "snippet": c.snippet,
                "doc_id": c.doc_id,
                "kb_id": c.kb_id or kb_id,
            }
            for c in result.citations
        ],
    }


async def preview_document(
    kb_id: str,
    doc_id: str,
    user_id: str,
    tenant_id: int = 0,
    *,
    offset: int | None = None,
    limit: int | None = None,
) -> dict[str, Any]:
    pool = get_pool()
    kb = await pool.fetchrow(
        "SELECT id, user_id, visibility, tenant_id FROM knowledge_bases WHERE id = $1", kb_id
    )
    if kb is None:
        raise HTTPException(status_code=404, detail="knowledge base not found")
    _require_kb_access(kb, user_id, tenant_id, action="preview")

    row = await pool.fetchrow(
        """SELECT id, knowledge_base_id, name, file_type, file_size_bytes, page_count, status,
                  pageindex_doc_id, error_message, metadata, storage_key, created_at, updated_at
             FROM knowledge_documents WHERE id = $1 AND knowledge_base_id = $2""",
        doc_id,
        kb_id,
    )
    if row is None:
        raise HTTPException(status_code=404, detail="document not found")

    doc = _serialize_doc(row)
    doc["content"] = ""
    doc["preview_note"] = ""
    doc["preview_truncated"] = False
    doc["offset"] = 0
    doc["next_offset"] = 0
    doc["eof"] = True
    doc["total_chars"] = 0
    suffix = f".{(row['file_type'] or '').lower().lstrip('.')}"
    if not row["storage_key"]:
        doc["preview_note"] = "该文档没有本机原文副本，无法内联预览。"
        return {"data": doc}

    try:
        import asyncio

        raw = await asyncio.to_thread(blob.get_blob_store().get, str(row["storage_key"]))
    except Exception as exc:  # noqa: BLE001 — 预览失败不该 500
        logger.warning("knowledge preview: read failed doc=%s: %s", doc_id, exc)
        doc["preview_note"] = f"读取原文失败：{exc}"
        return {"data": doc}

    paged = offset is not None or limit is not None
    hard_cap = _PREVIEW_MAX_CHARS if paged else _PREVIEW_CHARS
    text, note = await asyncio.to_thread(_preview_text, suffix, raw, hard_cap)
    doc["preview_note"] = note
    doc.update(_preview_window(text, offset, limit, hard_cap=hard_cap))
    return {"data": doc}


def _preview_window(
    text: str, offset: int | None, limit: int | None, *, hard_cap: int
) -> dict[str, Any]:
    total = len(text)
    if offset is None and limit is None:
        start = 0
        size = hard_cap
    else:
        start = 0 if offset is None else max(0, int(offset))
        size = (
            _PREVIEW_PAGE_LIMIT
            if limit is None
            else max(1, min(int(limit), _PREVIEW_PAGE_LIMIT))
        )

    start = min(start, total)
    end = min(start + size, total)
    content = text[start:end]
    at_cap = total >= hard_cap
    eof = not content or (end >= total and not at_cap)
    return {
        "content": content,
        "offset": start,
        "next_offset": end,
        "eof": eof,
        "total_chars": total,
        "preview_truncated": at_cap,
    }


def _preview_text(
    suffix: str, raw: bytes, max_chars: int = _PREVIEW_CHARS
) -> tuple[str, str]:
    if suffix in _TEXT_PREVIEW_SUFFIXES:
        return raw[: max_chars * 4].decode("utf-8", errors="replace")[:max_chars], ""

    if suffix != ".pdf":
        return "", f"该文件类型（{suffix.lstrip('.') or '未知'}）暂不支持文本预览，可下载查看。"

    try:
        from app.media.pdf_text import extract_text as extract_pdf_text

        text = extract_pdf_text(raw, max_chars=max_chars)
    except Exception as exc:  # noqa: BLE001 — 解析失败按"提取不出"处理
        logger.warning("knowledge preview: pdf extract failed: %s", exc)
        return "", f"PDF 文本提取失败：{exc}"

    if not text.strip():
        return "", "PDF 未提取到文本（可能是扫描件，需要 OCR 才能预览）。"
    return text, ""


async def admin_list_knowledge_bases() -> dict[str, Any]:
    try:
        pool = get_pool()
    except RuntimeError:
        return {"knowledge_bases": [], "count": 0}

    rows = await pool.fetch(
        f"""SELECT {_KB_COLUMNS}
             FROM knowledge_bases
            WHERE visibility = 'public'
            ORDER BY created_at DESC""",
    )
    kbs = [_serialize_kb(row) for row in rows]
    return {"knowledge_bases": kbs, "count": len(kbs)}




async def get_user_settings(user_id: str) -> dict[str, Any]:
    stored = await settings_store.load(user_id)
    system_health = registry.selfhosted_health()
    effective = settings_store.effective_provider_name(stored)
    service_url = settings_store.builtin_service_url()
    return {
        "provider": effective,
        "provider_selected": bool(stored and stored.provider),
        "default_provider": settings_store.default_provider(),
        "status": stored.status if stored else STATUS_DISABLED,
        "error_message": stored.error_message if stored else "",
        "cloud_key_configured": bool(stored and stored.cloud_api_key),
        "service_url": service_url,
        "service_ready": system_health.ok,
        "providers": [
            {
                "name": "selfhosted",
                "label": "自托管（PageIndex local）",
                "available": system_health.ok,
                "status": system_health.status,
                "detail": system_health.detail,
            },
            {
                "name": "cloud",
                "label": "PageIndex Cloud",
                "available": bool(stored and stored.cloud_api_key),
                "status": stored.status if stored and stored.provider == "cloud" else STATUS_DISABLED,
                "detail": "",
            },
        ],
    }


async def put_user_settings(
    *, user_id: str, tenant_id: int, provider: str, cloud_api_key: str | None
) -> dict[str, Any]:
    if not is_known_provider(provider):
        raise HTTPException(
            status_code=400, detail=f"provider must be one of {KNOWN_PROVIDERS}"
        )
    pool = get_pool()
    mismatched = await pool.fetchval(
        "SELECT COUNT(*) FROM knowledge_bases WHERE user_id = $1 AND provider <> $2",
        user_id,
        provider,
    )
    if mismatched:
        raise HTTPException(
            status_code=409,
            detail=f"还有 {mismatched} 个知识库使用其它 provider，请先删除或重建后再切换",
        )
    try:
        saved = await settings_store.save(
            user_id=user_id, tenant_id=tenant_id, provider=provider, cloud_api_key=cloud_api_key
        )
    except ProviderUnavailableError as exc:
        raise HTTPException(status_code=503, detail=str(exc)) from exc
    except KnowledgeError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc

    return {
        "provider": saved.provider,
        "status": saved.status,
        "cloud_key_configured": bool(saved.cloud_api_key),
    }


async def verify_user_settings(user_id: str) -> dict[str, Any]:
    provider, stored, health = await registry.resolve_for_user(user_id)
    if provider is None or stored is None:
        return {"ok": False, "status": health.status, "detail": health.detail}

    result = health
    import inspect

    probe = getattr(provider, "probe", None) or getattr(provider, "verify", None)
    if health.ok and callable(probe):
        try:
            if inspect.iscoroutinefunction(probe):
                result = await probe()
            else:
                import asyncio

                result = await asyncio.to_thread(probe)
        except Exception as exc:  # noqa: BLE001
            from app.knowledge.providers.base import HealthResult

            result = HealthResult(False, STATUS_ERROR, str(exc))
    await settings_store.update_status(
        user_id=user_id, status=result.status, error_message="" if result.ok else result.detail
    )
    return {"ok": result.ok, "status": result.status, "detail": result.detail}




@router.get("")
async def list_kb(
    request: Request,
    user_id: str = Query("", alias="user_id"),
    tenant_id: int = Query(0, alias="tenant_id"),
) -> dict[str, Any]:
    if not user_id:
        raise HTTPException(status_code=401, detail="user_id required")
    return await list_knowledge_bases(user_id, tenant_id=tenant_id)


@router.post("")
async def create_kb(
    request: Request,
    body: KnowledgeBaseCreate,
    user_id: str = Query("", alias="user_id"),
    tenant_id: int = Query(0, alias="tenant_id"),
) -> dict[str, Any]:
    if not user_id:
        raise HTTPException(status_code=401, detail="user_id required")
    return await create_knowledge_base(
        user_id=user_id,
        tenant_id=tenant_id,
        name=body.name,
        description=body.description,
        provider=body.provider,
        visibility=body.visibility,
    )


@router.get("/settings")
async def get_settings_route(
    request: Request, user_id: str = Query("", alias="user_id")
) -> dict[str, Any]:
    if not user_id:
        raise HTTPException(status_code=401, detail="user_id required")
    return await get_user_settings(user_id)


@router.put("/settings")
async def put_settings_route(
    request: Request,
    body: UserSettingsUpdate,
    user_id: str = Query("", alias="user_id"),
    tenant_id: int = Query(0, alias="tenant_id"),
) -> dict[str, Any]:
    if not user_id:
        raise HTTPException(status_code=401, detail="user_id required")
    return await put_user_settings(
        user_id=user_id,
        tenant_id=tenant_id,
        provider=body.provider,
        cloud_api_key=body.cloud_api_key,
    )


@router.post("/settings/verify")
async def verify_settings_route(
    request: Request, user_id: str = Query("", alias="user_id")
) -> dict[str, Any]:
    if not user_id:
        raise HTTPException(status_code=401, detail="user_id required")
    return await verify_user_settings(user_id)


@router.get("/admin/list")
async def admin_list_kb(request: Request) -> dict[str, Any]:
    role = request.headers.get("X-User-Role", "")
    if role not in ("admin", "owner"):
        raise HTTPException(status_code=403, detail="admin role required")
    return await admin_list_knowledge_bases()


@router.get("/{kb_id}")
async def get_kb(
    kb_id: str,
    request: Request,
    user_id: str = Query("", alias="user_id"),
    tenant_id: int = Query(0, alias="tenant_id"),
) -> dict[str, Any]:
    if not user_id:
        raise HTTPException(status_code=401, detail="user_id required")
    return await get_knowledge_base(kb_id, user_id, tenant_id=tenant_id)


@router.put("/{kb_id}")
async def update_kb(
    kb_id: str,
    request: Request,
    body: KnowledgeBaseUpdate,
    user_id: str = Query("", alias="user_id"),
) -> dict[str, Any]:
    if not user_id:
        raise HTTPException(status_code=401, detail="user_id required")
    return await update_knowledge_base(
        kb_id=kb_id,
        user_id=user_id,
        name=body.name,
        description=body.description,
        visibility=body.visibility,
        index_model=body.index_model,
        chat_model=body.chat_model,
    )


@router.delete("/{kb_id}")
async def delete_kb(
    kb_id: str,
    request: Request,
    user_id: str = Query("", alias="user_id"),
) -> dict[str, Any]:
    if not user_id:
        raise HTTPException(status_code=401, detail="user_id required")
    is_admin = request.headers.get("X-User-Role", "") in ("admin", "owner")
    return await delete_knowledge_base(kb_id, user_id, is_admin=is_admin)


@router.post("/{kb_id}/documents")
async def upload_doc(
    kb_id: str,
    request: Request,
    body: DocumentUpload,
    user_id: str = Query("", alias="user_id"),
) -> dict[str, Any]:
    if not user_id:
        raise HTTPException(status_code=401, detail="user_id required")
    payload: bytes | None = None
    if body.content:
        try:
            payload = base64.b64decode(body.content, validate=True)
        except Exception:
            payload = body.content.encode("utf-8")
    return await upload_document(
        kb_id=kb_id,
        user_id=user_id,
        name=body.name,
        file_type=body.file_type,
        file_size_bytes=body.file_size_bytes,
        content=payload,
    )


@router.get("/{kb_id}/documents")
async def list_docs(
    kb_id: str,
    request: Request,
    user_id: str = Query("", alias="user_id"),
    tenant_id: int = Query(0, alias="tenant_id"),
) -> dict[str, Any]:
    if not user_id:
        raise HTTPException(status_code=401, detail="user_id required")
    return await list_documents(kb_id=kb_id, user_id=user_id, tenant_id=tenant_id)


@router.delete("/{kb_id}/documents")
async def delete_doc(
    kb_id: str,
    request: Request,
    user_id: str = Query("", alias="user_id"),
    doc_id: str = Query("", alias="doc_id"),
) -> dict[str, Any]:
    if not user_id:
        raise HTTPException(status_code=401, detail="user_id required")
    if not doc_id:
        raise HTTPException(status_code=400, detail="doc_id is required")
    return await delete_document(kb_id, user_id, doc_id)


@router.post("/{kb_id}/build")
async def build_kb(
    kb_id: str,
    request: Request,
    body: BuildBody | None = None,
    user_id: str = Query("", alias="user_id"),
    tenant_id: int = Query(0, alias="tenant_id"),
) -> dict[str, Any]:
    if not user_id:
        raise HTTPException(status_code=401, detail="user_id required")
    return await build_knowledge_base(
        kb_id=kb_id,
        user_id=user_id,
        tenant_id=tenant_id,
        force=bool(body and body.force),
    )


@router.post("/{kb_id}/query")
async def query_kb(
    kb_id: str,
    request: Request,
    body: KBQuery,
    user_id: str = Query("", alias="user_id"),
    tenant_id: int = Query(0, alias="tenant_id"),
) -> dict[str, Any]:
    if not user_id:
        raise HTTPException(status_code=401, detail="user_id required")
    return await query_knowledge_base(
        kb_id=kb_id,
        user_id=user_id,
        query=body.query,
        top_k=body.top_k,
        tenant_id=tenant_id,
    )


@router.get("/{kb_id}/status")
async def get_kb_status(
    kb_id: str,
    request: Request,
    user_id: str = Query("", alias="user_id"),
    tenant_id: int = Query(0, alias="tenant_id"),
) -> dict[str, Any]:
    if not user_id:
        raise HTTPException(status_code=401, detail="user_id required")
    return await get_index_status(kb_id, user_id, tenant_id=tenant_id)


@router.get("/{kb_id}/stats")
async def get_kb_stats(
    kb_id: str,
    request: Request,
    user_id: str = Query("", alias="user_id"),
    tenant_id: int = Query(0, alias="tenant_id"),
) -> dict[str, Any]:
    if not user_id:
        raise HTTPException(status_code=401, detail="user_id required")
    return await get_knowledge_stats(kb_id, user_id, tenant_id=tenant_id)


public_router = APIRouter(prefix="/v1/knowledge", tags=["knowledge"])
public_router.add_api_route(
    "/{kb_id}/stats", get_kb_stats, methods=["GET"], name="get_knowledge_stats_public"
)


@router.post("/{kb_id}/reindex")
async def reindex_kb(
    kb_id: str,
    request: Request,
    body: ReindexBody | None = None,
    user_id: str = Query("", alias="user_id"),
    tenant_id: int = Query(0, alias="tenant_id"),
) -> dict[str, Any]:
    if not user_id:
        raise HTTPException(status_code=401, detail="user_id required")
    return await reindex_knowledge_base(
        kb_id=kb_id,
        user_id=user_id,
        tenant_id=tenant_id,
        scope=(body.scope if body else REINDEX_SCOPE_FAILED),
        doc_id=(body.doc_id if body else ""),
    )


@router.put("/{kb_id}/status")
async def set_kb_enabled(
    kb_id: str,
    body: KBEnabledUpdate,
    user_id: str = Query("", alias="user_id"),
) -> dict[str, Any]:
    if not user_id:
        raise HTTPException(status_code=401, detail="user_id required")
    return await set_knowledge_base_enabled(kb_id, user_id, body.enabled)


@router.get("/{kb_id}/documents/{doc_id}/preview")
async def preview_doc(
    kb_id: str,
    doc_id: str,
    request: Request,
    user_id: str = Query("", alias="user_id"),
    tenant_id: int = Query(0, alias="tenant_id"),
    offset: int | None = Query(None, ge=0, description="字符偏移（0 起）"),
    limit: int | None = Query(None, ge=1, description="本页字符数上限"),
) -> dict[str, Any]:
    if not user_id:
        raise HTTPException(status_code=401, detail="user_id required")
    return await preview_document(
        kb_id, doc_id, user_id, tenant_id=tenant_id, offset=offset, limit=limit
    )
