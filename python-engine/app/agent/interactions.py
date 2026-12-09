from __future__ import annotations

import json
import logging
import uuid
from typing import Any

from app.tools.context import to_tenant_int

logger = logging.getLogger(__name__)

KIND_APPROVAL = "approval"
KIND_QUESTION = "question"
KIND_BUDGET = "budget"
VALID_KINDS: frozenset[str] = frozenset({KIND_APPROVAL, KIND_QUESTION, KIND_BUDGET})

STATUS_PENDING = "pending"
STATUS_ANSWERED = "answered"
STATUS_CONSUMED = "consumed"
STATUS_EXPIRED = "expired"

OPEN_STATUSES: tuple[str, ...] = (STATUS_PENDING, STATUS_ANSWERED)

TTL_SECONDS = 24 * 3600


def _pool() -> Any:
    from app.db import get_pool

    return get_pool()


def _rowcount(result: Any) -> int:
    parts = str(result or "").split()
    if len(parts) >= 2 and parts[0] in ("UPDATE", "DELETE"):
        try:
            return int(parts[1])
        except ValueError:
            return 0
    if len(parts) == 3 and parts[0] == "INSERT":
        try:
            return int(parts[2])
        except ValueError:
            return 0
    return 0


def _decode(raw: Any) -> dict[str, Any]:
    if raw is None:
        return {}
    if isinstance(raw, (str, bytes, bytearray)):
        try:
            parsed = json.loads(bytes(raw).decode() if isinstance(raw, (bytes, bytearray)) else raw)
        except (json.JSONDecodeError, TypeError, UnicodeDecodeError):
            return {}
        return parsed if isinstance(parsed, dict) else {}
    if isinstance(raw, dict):
        return dict(raw)
    return {}


async def create(
    *,
    tenant_id: int,
    user_id: str,
    session_id: str,
    kind: str,
    tool_call_id: str,
    tool_name: str = "",
    args_hash: str = "",
    request: dict[str, Any] | None = None,
    run_token: str = "",
    turn_id: str = "",
    ttl_seconds: int = TTL_SECONDS,
) -> str:
    from app.observability.metrics import INTERACTION_CREATE_FAILED

    def _fail(reason: str, msg: str, *args: Any) -> str:
        INTERACTION_CREATE_FAILED.labels(reason=reason).inc()
        logger.warning(msg, *args)
        return ""

    if kind not in VALID_KINDS:
        INTERACTION_CREATE_FAILED.labels(reason="unknown_kind").inc()
        logger.error("pending interaction rejected: unknown kind=%r", kind)
        return ""
    if not session_id or not tool_call_id:
        return _fail(
            "missing_keys",
            "pending interaction rejected: session_id/tool_call_id required (kind=%s)",
            kind,
        )
    try:
        pool = _pool()
        if pool is None:
            return _fail(
                "no_pool", "pending interaction create skipped: no PostgreSQL pool (kind=%s)", kind
            )
        row = await pool.fetchrow(
            """
            INSERT INTO pending_interactions
                (id, tenant_id, user_id, session_id, run_id, turn_id, kind,
                 tool_call_id, tool_name, args_hash, request, status,
                 created_at, updated_at, expires_at)
            VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb,
                    'pending', now(), now(), now() + make_interval(secs => $12::double precision))
            ON CONFLICT (session_id, tool_call_id)
                WHERE status IN ('pending', 'answered')
            DO UPDATE
               SET request = EXCLUDED.request,
                   args_hash = EXCLUDED.args_hash,
                   tool_name = EXCLUDED.tool_name,
                   run_id = EXCLUDED.run_id,
                   turn_id = EXCLUDED.turn_id,
                   updated_at = now(),
                   expires_at = now() + make_interval(secs => $12::double precision)
             WHERE pending_interactions.status = 'pending'
            RETURNING id
            """,
            uuid.uuid4().hex,
            to_tenant_int(tenant_id),
            user_id or None,
            session_id,
            run_token or None,
            turn_id or None,
            kind,
            tool_call_id,
            tool_name or "",
            args_hash or "",
            json.dumps(request or {}, ensure_ascii=False),
            float(max(60, int(ttl_seconds or TTL_SECONDS))),
        )
        if row is None:
            return _fail(
                "conflict_answered",
                "pending interaction not written: an answered ticket already holds this slot "
                "(session=%s kind=%s tool_call_id=%s)",
                session_id,
                kind,
                tool_call_id,
            )
        interaction_id = str(row["id"])
        await _publish_pending_event(
            interaction_id=interaction_id,
            tenant_id=to_tenant_int(tenant_id),
            user_id=user_id or "",
            session_id=session_id,
            kind=kind,
            request=request,
        )
        return interaction_id
    except Exception as exc:  # noqa: BLE001 — 持久通道失败不改变对话行为（回落 M6 的即时拒绝）
        return _fail(
            "storage_error",
            "pending interaction create failed (session=%s): %s",
            session_id,
            exc,
        )


async def resolve(
    *,
    interaction_id: str,
    tenant_id: int,
    user_id: str,
    decision: dict[str, Any],
    reason: str = "",
) -> dict[str, Any] | None:
    if not interaction_id:
        return None
    try:
        pool = _pool()
        if pool is None:
            return None
        row = await pool.fetchrow(
            """
            UPDATE pending_interactions
               SET status = 'answered',
                   decision = $4::jsonb,
                   reason = $5,
                   decided_by = $3,
                   updated_at = now()
             WHERE id = $1
               AND ($2 = 0 OR tenant_id = $2)
               AND user_id = $3
               AND status = 'pending'
               AND expires_at > now()
            RETURNING id, kind, session_id, run_id, turn_id,
                      tool_call_id, tool_name, args_hash, request, decision
            """,
            interaction_id,
            to_tenant_int(tenant_id),
            user_id or "",
            json.dumps(decision or {}, ensure_ascii=False),
            (reason or "")[:2000],
        )
    except Exception as exc:  # noqa: BLE001
        logger.warning("pending interaction resolve failed (id=%s): %s", interaction_id, exc)
        return None
    if row is None:
        return None
    out = {str(k): row[k] for k in row.keys()}
    out["request"] = _decode(out.get("request"))
    out["decision"] = _decode(out.get("decision"))
    return out


async def peek(
    *, interaction_id: str, tenant_id: int, user_id: str
) -> dict[str, Any] | None:
    if not interaction_id or not user_id:
        return None
    try:
        pool = _pool()
        if pool is None:
            return None
        row = await pool.fetchrow(
            """
            SELECT id, kind, status, session_id, tool_name, args_hash, request
              FROM pending_interactions
             WHERE id = $1
               AND ($2 = 0 OR tenant_id = $2)
               AND user_id = $3
            """,
            interaction_id,
            to_tenant_int(tenant_id),
            user_id,
        )
    except Exception as exc:  # noqa: BLE001
        logger.warning("pending interaction peek failed (id=%s): %s", interaction_id, exc)
        return None
    if row is None:
        return None
    out = {str(k): row[k] for k in row.keys()}
    out["request"] = _decode(out.get("request"))
    return out


async def consume_grant(
    *,
    tenant_id: int,
    session_id: str,
    kind: str,
    tool_name: str,
    args_hash: str,
) -> dict[str, Any] | None:
    if not session_id or not args_hash or kind not in VALID_KINDS:
        return None
    try:
        pool = _pool()
        if pool is None:
            return None
        row = await pool.fetchrow(
            """
            UPDATE pending_interactions
               SET status = 'consumed', updated_at = now()
             WHERE id = (
                       SELECT id FROM pending_interactions
                        WHERE session_id = $1
                          AND ($2 = 0 OR tenant_id = $2)
                          AND kind = $3
                          AND tool_name = $4
                          AND args_hash = $5
                          AND status = 'answered'
                          AND expires_at > now()
                        ORDER BY created_at DESC
                        LIMIT 1
                   )
               AND status = 'answered'
            RETURNING id, decision, reason, decided_by
            """,
            session_id,
            to_tenant_int(tenant_id),
            kind,
            tool_name or "",
            args_hash,
        )
    except Exception as exc:  # noqa: BLE001 — 取不到授权 = 没批过，调用方按"未获批准"处理
        logger.warning("grant consume failed (session=%s): %s", session_id, exc)
        return None
    if row is None:
        return None
    out = {str(k): row[k] for k in row.keys()}
    out["decision"] = _decode(out.get("decision"))
    return out


async def settle(
    *,
    interaction_id: str,
    decision: dict[str, Any],
    reason: str = "",
    decided_by: str = "",
    tenant_id: int = 0,
    user_id: str = "",
) -> bool:
    if not interaction_id:
        return False
    try:
        pool = _pool()
        if pool is None:
            return False
        result = await pool.execute(
            """
            UPDATE pending_interactions
               SET status = 'consumed',
                   decision = $2::jsonb,
                   reason = $3,
                   decided_by = COALESCE(NULLIF($4, ''), decided_by),
                   updated_at = now()
             WHERE id = $1
               AND status IN ('pending', 'answered')
               AND ($5 = 0 OR tenant_id = $5)
               AND ($6 = '' OR user_id = $6)
            """,
            interaction_id,
            json.dumps(decision or {}, ensure_ascii=False),
            (reason or "")[:2000],
            decided_by or "",
            to_tenant_int(tenant_id),
            user_id or "",
        )
    except Exception as exc:  # noqa: BLE001 — 收尾失败不影响这一轮已经拿到的答复
        logger.warning("pending interaction settle failed (id=%s): %s", interaction_id, exc)
        return False
    return _rowcount(result) > 0


async def list_open(
    *, tenant_id: int, user_id: str, session_id: str, limit: int = 20
) -> list[dict[str, Any]]:
    if not session_id:
        return []
    try:
        pool = _pool()
        if pool is None:
            return []
        rows = await pool.fetch(
            """
            SELECT id, kind, status, run_id, turn_id, tool_call_id, tool_name,
                   args_hash, request, decision, reason, created_at, updated_at, expires_at
              FROM pending_interactions
             WHERE session_id = $1
               AND ($2 = 0 OR tenant_id = $2)
               AND user_id = $3
               AND status IN ('pending', 'answered')
             ORDER BY created_at ASC
             LIMIT $4
            """,
            session_id,
            to_tenant_int(tenant_id),
            user_id or "",
            max(1, int(limit)),
        )
    except Exception as exc:  # noqa: BLE001
        logger.warning("pending interaction list failed (session=%s): %s", session_id, exc)
        return []
    out: list[dict[str, Any]] = []
    for row in rows or []:
        item = {str(k): row[k] for k in row.keys()}
        item["request"] = _decode(item.get("request"))
        item["decision"] = _decode(item.get("decision"))
        out.append(item)
    return out


async def list_open_for_user(
    *, tenant_id: int, user_id: str, limit: int = 20
) -> list[dict[str, Any]]:
    if not user_id:
        return []
    try:
        pool = _pool()
        if pool is None:
            return []
        rows = await pool.fetch(
            """
            SELECT id, tenant_id, user_id, session_id, kind, status, run_id, turn_id,
                   tool_call_id, tool_name, args_hash, request, decision, reason,
                   created_at, updated_at, expires_at
              FROM pending_interactions
             WHERE user_id = $1
               AND ($2 = 0 OR tenant_id = $2)
               AND status IN ('pending', 'answered')
             ORDER BY created_at ASC
             LIMIT $3
            """,
            user_id or "",
            to_tenant_int(tenant_id),
            max(1, int(limit)),
        )
    except Exception as exc:  # noqa: BLE001
        logger.warning("pending interaction user list failed (user=%s): %s", user_id, exc)
        return []
    out: list[dict[str, Any]] = []
    for row in rows or []:
        item = {str(k): row[k] for k in row.keys()}
        item["request"] = _decode(item.get("request"))
        item["decision"] = _decode(item.get("decision"))
        out.append(item)
    return out


INTERACTION_EVENTS_CHANNEL = "interaction:events"


async def _publish_pending_event(
    *,
    interaction_id: str,
    tenant_id: int,
    user_id: str,
    session_id: str,
    kind: str,
    request: dict[str, Any] | None,
) -> None:
    if not user_id:
        return
    question = ""
    if isinstance(request, dict):
        question = str(request.get("question") or "")
    try:
        from app.redis_client import get_redis
        from app.redis_keys import rkey

        redis = await get_redis()
        if redis is None:
            return
        await redis.publish(
            rkey(INTERACTION_EVENTS_CHANNEL),
            json.dumps(
                {
                    "type": "interaction_pending",
                    "interaction_id": interaction_id,
                    "session_id": session_id,
                    "user_id": user_id,
                    "tenant_id": tenant_id,
                    "kind": kind,
                    "title": question[:200],
                },
                ensure_ascii=False,
            ),
        )
    except Exception as exc:  # noqa: BLE001 — 广播失败绝不能影响落票
        logger.warning(
            "interaction pending event publish failed (id=%s): %s", interaction_id, exc
        )


async def expire_session(*, tenant_id: int, user_id: str, session_id: str) -> int:
    if not session_id:
        return 0
    try:
        pool = _pool()
        if pool is None:
            return 0
        result = await pool.execute(
            """
            UPDATE pending_interactions
               SET status = 'expired', updated_at = now()
             WHERE session_id = $1
               AND ($2 = 0 OR tenant_id = $2)
               AND ($3 = '' OR user_id = $3)
               AND status IN ('pending', 'answered')
            """,
            session_id,
            to_tenant_int(tenant_id),
            user_id or "",
        )
    except Exception as exc:  # noqa: BLE001
        logger.warning("pending interaction session expiry failed (session=%s): %s", session_id, exc)
        return 0
    return _rowcount(result)


async def expire_stale(*, limit: int = 50) -> int:
    try:
        pool = _pool()
        if pool is None:
            return 0
        result = await pool.execute(
            """
            UPDATE pending_interactions
               SET status = 'expired', updated_at = now()
             WHERE id IN (
                       SELECT id FROM pending_interactions
                        WHERE status IN ('pending', 'answered')
                          AND expires_at <= now()
                        ORDER BY expires_at ASC
                        LIMIT $1
                   )
            """,
            max(1, int(limit)),
        )
    except Exception as exc:  # noqa: BLE001
        logger.warning("pending interaction expiry sweep failed: %s", exc)
        return 0
    return _rowcount(result)
