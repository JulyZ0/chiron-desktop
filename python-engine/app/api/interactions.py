from __future__ import annotations

import json
import logging
from typing import Any

from fastapi import APIRouter, Body, Query

from app.subagent.outcome import RETRYABLE_CODES
from app.tools.context import to_tenant_int

logger = logging.getLogger(__name__)

router = APIRouter(tags=["agent-interactions"])

MAX_LIST_LIMIT = 50



def _with_retryable(payload: dict[str, Any], *, retryable: bool | None = None) -> dict[str, Any]:
    code = str(payload.get("error_code") or "").strip()
    if not code:
        return payload
    decided = retryable if retryable is not None else code in RETRYABLE_CODES
    return {**payload, "retryable": decided}


def _identity(
    query_tenant: int, query_user: str, body: dict[str, Any] | None = None
) -> tuple[int, str]:
    src = body if isinstance(body, dict) else {}
    tenant = to_tenant_int(query_tenant or src.get("tenant_id") or 0)
    user = str(query_user or src.get("user_id") or "")
    return tenant, user


@router.get("/v1/agent/sessions/{session_id}/interactions")
async def list_session_interactions(
    session_id: str,
    tenant_id: int = Query(0, alias="tenant_id"),
    user_id: str = Query("", alias="user_id"),
    limit: int = Query(20, ge=1, le=MAX_LIST_LIMIT),
) -> dict[str, Any]:
    from app.agent import interactions

    if not user_id:
        return _with_retryable(
            {"ok": False, "error_code": "unauthorized", "error": "user_id is required"}
        )
    rows = await interactions.list_open(
        tenant_id=tenant_id, user_id=user_id, session_id=session_id, limit=limit
    )
    items = [
        {
            "id": row.get("id"),
            "kind": row.get("kind"),
            "status": row.get("status"),
            "tool_name": row.get("tool_name"),
            "tool_call_id": row.get("tool_call_id"),
            "request": row.get("request") or {},
            "decision": row.get("decision") or {},
            "reason": row.get("reason") or "",
            "created_at": row.get("created_at"),
            "expires_at": row.get("expires_at"),
        }
        for row in rows
    ]
    return {"ok": True, "session_id": session_id, "count": len(items), "items": items}


@router.get("/v1/agent/interactions")
async def list_user_interactions(
    tenant_id: int = Query(0, alias="tenant_id"),
    user_id: str = Query("", alias="user_id"),
    limit: int = Query(20, ge=1, le=MAX_LIST_LIMIT),
) -> dict[str, Any]:
    from app.agent import interactions

    if not user_id:
        return _with_retryable(
            {"ok": False, "error_code": "unauthorized", "error": "user_id is required"}
        )
    rows = await interactions.list_open_for_user(
        tenant_id=tenant_id, user_id=user_id, limit=limit
    )
    items = [
        {
            "id": row.get("id"),
            "session_id": row.get("session_id"),
            "kind": row.get("kind"),
            "status": row.get("status"),
            "tool_name": row.get("tool_name"),
            "tool_call_id": row.get("tool_call_id"),
            "request": row.get("request") or {},
            "decision": row.get("decision") or {},
            "reason": row.get("reason") or "",
            "created_at": row.get("created_at"),
            "expires_at": row.get("expires_at"),
        }
        for row in rows
    ]
    return {"ok": True, "count": len(items), "items": items}


@router.post("/v1/agent/interactions/{interaction_id}/resolve")
async def resolve_interaction(
    interaction_id: str,
    body: dict[str, Any] = Body(default_factory=dict),
    tenant_id: int = Query(0, alias="tenant_id"),
    user_id: str = Query("", alias="user_id"),
) -> dict[str, Any]:
    from app.agent import interactions
    from app.agent.runtime import parse_approval_payload

    tenant, user = _identity(tenant_id, user_id, body)
    if not user:
        return _with_retryable(
            {"ok": False, "error_code": "unauthorized", "error": "user_id is required"}
        )
    session_id = str(body.get("session_id") or "")
    if not session_id:
        return _with_retryable(
            {
                "ok": False,
                "error_code": "invalid_request",
                "error": "session_id is required (it identifies which run to resume)",
            }
        )
    response = body.get("response")
    if not isinstance(response, dict) or not response:
        return _with_retryable(
            {"ok": False, "error_code": "invalid_request", "error": "response is required"}
        )

    row = await interactions.peek(
        interaction_id=interaction_id, tenant_id=tenant, user_id=user
    )
    if row is None:
        return _with_retryable(
            {"ok": False, "error_code": "not_found", "error": "interaction not found"}
        )
    if str(row.get("session_id") or "") != session_id:
        return _with_retryable(
            {"ok": False, "error_code": "invalid_request", "error": "session_id mismatch"}
        )
    status = str(row.get("status") or "")
    if status != interactions.STATUS_PENDING:
        return _with_retryable(
            {
                "ok": False,
                "error_code": "stale",
                "error": f"interaction is no longer pending (status={status})",
                "status": status,
            }
        )

    kind = str(row.get("kind") or "")
    if kind == interactions.KIND_BUDGET:
        return await _resolve_budget(
            row=row,
            interaction_id=interaction_id,
            response=response,
            tenant=tenant,
            user=user,
        )
    if kind == interactions.KIND_APPROVAL:
        decision = parse_approval_payload(
            approved=response.get("approved"),
            decision=response.get("decision"),
            arguments=response.get("arguments"),
            reason=response.get("reason"),
        )
        if isinstance(decision, str):
            return _with_retryable(
                {"ok": False, "error_code": "invalid_decision", "error": decision}
            )
        payload: dict[str, Any] = json.loads(decision.to_json())
    elif kind == interactions.KIND_QUESTION:
        answer = response.get("answer")
        if isinstance(answer, str) and answer.strip():
            payload = {"answer": answer}
            reason = str(response.get("reason") or "")
            if reason:
                payload["reason"] = reason
        elif response.get("declined") is True:
            payload = {"declined": True, "reason": str(response.get("reason") or "")}
        else:
            return _with_retryable(
                {
                    "ok": False,
                    "error_code": "invalid_decision",
                    "error": "answer is required (or set declined=true)",
                }
            )
    else:
        logger.error("pending interaction has unknown kind=%r (id=%s)", kind, interaction_id)
        return _with_retryable(
            {"ok": False, "error_code": "storage_error", "error": "unknown interaction kind"}
        )

    resolved = await interactions.resolve(
        interaction_id=interaction_id,
        tenant_id=tenant,
        user_id=user,
        decision=payload,
        reason=str(payload.get("reason") or response.get("reason") or ""),
    )
    if resolved is None:
        return _with_retryable(
            {
                "ok": False,
                "error_code": "stale",
                "error": "interaction is no longer answerable (answered, consumed or expired)",
            }
        )
    return {
        "ok": True,
        "data": {
            "id": resolved.get("id"),
            "kind": resolved.get("kind"),
            "session_id": resolved.get("session_id"),
            "tool_name": resolved.get("tool_name"),
            "status": interactions.STATUS_ANSWERED,
            "decision": resolved.get("decision") or {},
        },
    }


async def _resolve_budget(
    *, row: dict[str, Any], interaction_id: str, response: dict[str, Any], tenant: int, user: str
) -> dict[str, Any]:
    from app.agent import interactions
    from app.observability.metrics import SUBAGENT_LINE_PAUSE
    from app.subagent.line_ledger import MAX_CAP_TOKENS, get_line_ledger

    if not tenant:
        return _with_retryable(
            {
                "ok": False,
                "error_code": "invalid_request",
                "error": "tenant_id is required to raise a line budget",
            }
        )

    request = row.get("request") or {}
    root = str(request.get("root_run_id") or "")
    if not root:
        logger.error("budget ticket %s has no root_run_id in request", interaction_id)
        return _with_retryable(
            {
                "ok": False,
                "error_code": "storage_error",
                "error": "budget ticket is missing its lineage id",
            }
        )

    raw_cap = response.get("cap_tokens")
    if isinstance(raw_cap, bool) or not isinstance(raw_cap, int):
        return _with_retryable(
            {
                "ok": False,
                "error_code": "invalid_decision",
                "error": "cap_tokens is required and must be an integer",
            }
        )
    if not 1 <= raw_cap <= MAX_CAP_TOKENS:
        return _with_retryable(
            {
                "ok": False,
                "error_code": "invalid_decision",
                "error": f"cap_tokens must be between 1 and {MAX_CAP_TOKENS}",
            }
        )

    raised = await get_line_ledger().raise_cap_and_resume(
        root, tenant, cap_tokens=raw_cap, updated_by=user
    )
    if not raised:
        SUBAGENT_LINE_PAUSE.labels(outcome="raise_failed").inc()
        logger.error(
            "line budget raise not written (root=%s tenant=%s cap=%s)：ticket stays open",
            root, tenant, raw_cap,
        )
        return _with_retryable(
            {
                "ok": False,
                "error_code": "storage_error",
                "error": "could not update the line budget; the request is still open",
            },
            retryable=True,
        )

    decision = {"cap_tokens": raw_cap, "root_run_id": root}
    reason = str(response.get("reason") or "")
    closed = await interactions.settle(
        interaction_id=interaction_id,
        decision=decision,
        reason=reason,
        decided_by=user,
        tenant_id=tenant,
        user_id=user,
    )
    if not closed:
        logger.warning("budget ticket %s raised cap but was not closed by this reply", interaction_id)
    SUBAGENT_LINE_PAUSE.labels(outcome="raised").inc()
    logger.info(
        "subagent line budget raised: root=%s tenant=%s cap=%s by=%s", root, tenant, raw_cap, user
    )
    return {
        "ok": True,
        "data": {
            "id": row.get("id"),
            "kind": row.get("kind"),
            "session_id": row.get("session_id"),
            "tool_name": row.get("tool_name"),
            "status": interactions.STATUS_CONSUMED if closed else row.get("status"),
            "decision": decision,
            "root_run_id": root,
        },
    }
