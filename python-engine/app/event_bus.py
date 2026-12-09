from __future__ import annotations

import logging
import uuid
from typing import Any

from app.config import settings

logger = logging.getLogger(__name__)


async def emit_event(event_type: str, payload: dict[str, Any], tenant_id: int = 0) -> bool:
    from app import crash_forensics

    crash_forensics.record_event(
        "event",
        type=event_type,
        session=payload.get("session_id"),
        tenant=tenant_id or payload.get("tenant_id"),
    )

    if not settings.internal_token:
        logger.debug("emit_event skipped: internal_token not configured")
        return False

    tenant = tenant_id or payload.get("tenant_id", "default")
    body = {
        "id": uuid.uuid4().hex[:16],
        "tenant_id": tenant,
        "type": event_type,
        "payload": payload,
    }

    from app.http_client import shared_client

    url = f"{settings.gateway_internal_url.rstrip('/')}/v1/internal/webhook-event"
    headers = {
        "X-Internal-Token": settings.internal_token,
        "Content-Type": "application/json",
    }

    try:
        async with shared_client(timeout=5.0) as client:
            resp = await client.post(url, json=body, headers=headers)
            if resp.is_success:
                logger.debug("webhook event emitted: %s", event_type)
                return True
            logger.warning(
                "webhook event failed: type=%s status=%s body=%s",
                event_type, resp.status_code, resp.text[:200],
            )
            return False
    except Exception as e:
        logger.warning("webhook event transport error: type=%s error=%s", event_type, e)
        return False




async def emit_agent_start(session_id: str, user_id: str, tenant_id: int, **extra: Any) -> bool:
    payload = {
        "session_id": session_id,
        "user_id": user_id,
        "tenant_id": tenant_id,
        **extra,
    }
    return await emit_event("agent.start", payload, tenant_id=tenant_id)


async def emit_agent_complete(
    session_id: str, user_id: str, tenant_id: int,
    tokens_used: int = 0, duration_ms: int = 0, **extra: Any,
) -> bool:
    payload = {
        "session_id": session_id,
        "user_id": user_id,
        "tenant_id": tenant_id,
        "tokens_used": tokens_used,
        "duration_ms": duration_ms,
        **extra,
    }
    return await emit_event("agent.complete", payload, tenant_id=tenant_id)


async def emit_agent_error(
    session_id: str, user_id: str, tenant_id: int,
    error: str, **extra: Any,
) -> bool:
    payload = {
        "session_id": session_id,
        "user_id": user_id,
        "tenant_id": tenant_id,
        "error": error[:2000],
        **extra,
    }
    return await emit_event("agent.error", payload, tenant_id=tenant_id)


async def emit_knowledge_ingest(
    kb_id: str, doc_id: str, doc_name: str, tenant_id: int, **extra: Any,
) -> bool:
    payload = {
        "kb_id": kb_id,
        "doc_id": doc_id,
        "doc_name": doc_name,
        "tenant_id": tenant_id,
        **extra,
    }
    return await emit_event("knowledge.ingest", payload, tenant_id=tenant_id)


async def emit_knowledge_ingest_error(
    kb_id: str, doc_id: str, doc_name: str, tenant_id: int, error: str, **extra: Any,
) -> bool:
    payload = {
        "kb_id": kb_id,
        "doc_id": doc_id,
        "doc_name": doc_name,
        "tenant_id": tenant_id,
        "error": error[:2000],
        **extra,
    }
    return await emit_event("knowledge.ingest_error", payload, tenant_id=tenant_id)
