from __future__ import annotations

import hashlib
import json
import logging
import re
import uuid
from dataclasses import dataclass
from typing import Any

logger = logging.getLogger(__name__)

MESSAGE_CONTENT_MAX_CHARS = 256_000

ARCHIVE_THRESHOLD_BYTES = 4 * 1024 * 1024

ARCHIVE_INLINE_CHARS = 64_000

DEFAULT_HISTORY_LIMIT = 500
_SOURCE_DIGEST_RE = re.compile(r"[0-9a-f]{64}\Z")


@dataclass(frozen=True)
class ProjectionClaim:
    claim_id: str
    session_id: str
    tenant_id: int
    source_digest: str
    message_revision: int
    folds: list[dict[str, Any]]


def _truncate(text: str, limit: int = MESSAGE_CONTENT_MAX_CHARS) -> str:
    if len(text) <= limit:
        return text
    return text[:limit] + f"\n[... truncated at {limit} chars, original {len(text)}]"


def _rowcount(status: Any) -> int:
    parts = str(status or "").split()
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


def _coerce_tenant(tenant_id: Any) -> int:
    if isinstance(tenant_id, bool):
        return 0
    if isinstance(tenant_id, int):
        return tenant_id if tenant_id > 0 else 0
    try:
        value = int(str(tenant_id).strip())
    except (TypeError, ValueError):
        return 0
    return value if value > 0 else 0


async def _session_belongs_to_tenant(session_id: str, tenant_id: int) -> bool:
    from app.db import get_pool

    try:
        pool = get_pool()
        if pool is None:
            return False
        row = await pool.fetchrow(
            "SELECT 1 AS ok FROM sessions WHERE id = $1 AND tenant_id = $2",
            session_id,
            tenant_id,
        )
        return row is not None
    except Exception as exc:  # noqa: BLE001 — 校验失败按不通过处理
        logger.warning("history_writer: session ownership check failed (%s): %s", session_id, exc)
        return False


async def _drop_existing_tool_calls(
    pool: Any, session_id: str, payload: list[tuple[Any, ...]]
) -> list[tuple[Any, ...]]:
    ids = [row[3] for row in payload if row[3]]
    if not ids:
        return payload
    try:
        rows = await pool.fetch(
            "SELECT tool_call_id FROM messages WHERE session_id = $1 AND tool_call_id = ANY($2::text[])",
            session_id,
            ids,
        )
        seen = {r["tool_call_id"] for r in rows}
    except Exception as exc:  # noqa: BLE001 — 去重失败时宁可多写（历史完整优先）
        logger.warning("history_writer: dedupe lookup failed (%s): %s", session_id, exc)
        return payload
    if not seen:
        return payload
    return [row for row in payload if not row[3] or row[3] not in seen]


async def _archive_result(content: str) -> str:
    import asyncio

    from app.media.store import get_store

    ref = f"arc_{uuid.uuid4().hex[:12]}"
    data = content.encode("utf-8")
    await asyncio.to_thread(get_store().write_at, f"archives/{ref}.txt", data)
    return ref


async def persist_messages(
    session_id: str,
    tenant_id: Any,
    messages: list[dict[str, Any]],
    *,
    turn_id: str = "",
    roles: set[str] | None = None,
) -> int:
    tenant_id = _coerce_tenant(tenant_id)
    if not session_id or tenant_id <= 0 or not messages:
        return 0

    from app.db import get_pool

    from app.middleware.privacy_middleware import is_no_retention

    if is_no_retention():
        logger.debug("history_writer: skip persist under no_retention (session=%s)", session_id)
        return 0

    selected = [
        m
        for m in messages
        if (m.get("role") or "") != "system"
        and (roles is None or (m.get("role") or "") in roles)
    ]
    if not selected:
        return 0

    try:
        if not await _session_belongs_to_tenant(session_id, tenant_id):
            logger.warning(
                "history_writer: refuse to persist, session not owned (session=%s tenant=%s)",
                session_id,
                tenant_id,
            )
            return 0

        pool = get_pool()
        if pool is None:
            return 0

        payload: list[tuple[str, str, str | None, str | None, str | None, str | None, str]] = []
        archives: list[tuple[str, int, str, str]] = []
        for m in selected:
            raw = str(m.get("content") or "")
            role = m.get("role") or "user"
            encoded = len(raw.encode("utf-8"))
            blob_ref: str | None = None
            if encoded > ARCHIVE_THRESHOLD_BYTES:
                try:
                    blob_ref = await _archive_result(raw)
                    content = raw[:ARCHIVE_INLINE_CHARS] + (
                        f"\n[... archived in full, {encoded} bytes, ref={blob_ref}]"
                    )
                    archives.append(
                        (
                            blob_ref,
                            encoded,
                            f"archives/{blob_ref}.txt",
                            hashlib.sha256(raw.encode("utf-8")).hexdigest(),
                        )
                    )
                except Exception as exc:  # noqa: BLE001 — 归档失败退回截断
                    logger.warning(
                        "history_writer: archive failed, falling back to truncation "
                        "(session=%s bytes=%d): %s",
                        session_id,
                        encoded,
                        exc,
                    )
                    content = _truncate(raw)
            else:
                content = raw
            payload.append(
                (
                    role,
                    content,
                    _tool_calls_json(m),
                    str(m.get("tool_call_id") or "") or None,
                    turn_id or None,
                    blob_ref,
                    str(m.get("source") or ""),
                )
            )

        if roles is not None and roles == {"tool"}:
            payload = await _drop_existing_tool_calls(pool, session_id, payload)

        kept = {row[5] for row in payload if row[5]}
        archives = [a for a in archives if a[0] in kept]

        inserted = 0
        async with pool.acquire() as conn:
            async with conn.transaction():
                for ref, byte_size, storage_key, digest in archives:
                    await conn.execute(
                        "INSERT INTO message_archives "
                        "(ref, session_id, byte_size, storage_key, sha256) "
                        "VALUES ($1, $2, $3, $4, $5) "
                        "ON CONFLICT (ref) DO NOTHING",
                        ref,
                        session_id,
                        byte_size,
                        storage_key,
                        digest,
                    )
                for role, content, tool_calls, tool_call_id, tid, blob_ref, src in payload:
                    await conn.execute(
                        "INSERT INTO messages "
                        "(id, session_id, role, content, tool_calls, tool_call_id, "
                        "turn_id, blob_ref, source, created_at) "
                        "VALUES (gen_random_uuid()::text, $1, $2, $3, $4::jsonb, $5, $6, $7, $8, NOW())",
                        session_id,
                        role,
                        content,
                        tool_calls,
                        tool_call_id,
                        tid,
                        blob_ref,
                        src,
                    )
                    inserted += 1
        return inserted
    except Exception as exc:  # noqa: BLE001 — 写历史失败不阻断对话
        logger.warning("history_writer: persist failed (session=%s): %s", session_id, exc)
        return 0


async def persist_folds(session_id: str, tenant_id: Any, folds: list[dict[str, Any]]) -> int:
    if not folds or not session_id:
        return 0

    tid = _coerce_tenant(tenant_id)
    if tid is None:
        return 0

    from app.db import get_pool

    from app.middleware.privacy_middleware import is_no_retention

    if is_no_retention():
        return 0

    try:
        if not await _session_belongs_to_tenant(session_id, tid):
            logger.warning(
                "history_writer: refuse to persist folds, session not owned (session=%s tenant=%s)",
                session_id,
                tid,
            )
            return 0

        pool = get_pool()
        if pool is None:
            return 0

        written = 0
        conflicts = 0
        async with pool.acquire() as conn:
            async with conn.transaction():
                for fold in folds:
                    ids = fold.get("covered_ids") or []
                    status = await conn.execute(
                        "INSERT INTO session_folds "
                        "(id, session_id, covered_from, covered_to, digest, "
                        "digest_model, digest_prompt, body_suffix, lineage) "
                        "VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) "
                        "ON CONFLICT (session_id, covered_from, covered_to) DO NOTHING",
                        str(uuid.uuid4()),
                        session_id,
                        int(fold["covered_from"]),
                        int(fold["covered_to"]),
                        str(fold.get("digest") or f"[{len(ids)} message(s) folded]"),
                        str(fold.get("digest_model") or ""),
                        str(fold.get("digest_prompt") or "prune"),
                        int(fold.get("body_suffix") or 0),
                        (
                            json.dumps(
                                fold["lineage"],
                                ensure_ascii=False,
                                sort_keys=True,
                                separators=(",", ":"),
                            )
                            if isinstance(fold.get("lineage"), dict)
                            else None
                        ),
                    )
                    if _rowcount(status) > 0:
                        written += 1
                    else:
                        conflicts += 1
                        logger.warning(
                            "history_writer: fold conflict, kept existing digest "
                            "(session=%s range=[%s,%s) model=%s)",
                            session_id,
                            fold["covered_from"],
                            fold["covered_to"],
                            fold.get("digest_model") or "",
                        )
        logger.info(
            "history_writer: folds persisted (session=%s written=%d conflicts=%d)",
            session_id,
            written,
            conflicts,
        )
        return written
    except Exception as exc:  # noqa: BLE001 — 索引写不进去不该让整轮对话失败
        logger.warning("history_writer: persist folds failed (session=%s): %s", session_id, exc)
        return 0


def _decode_fold_rows(rows: list[Any]) -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    for row in rows:
        lineage = row["lineage"]
        if isinstance(lineage, str):
            try:
                lineage = json.loads(lineage)
            except (TypeError, ValueError):
                lineage = None
        out.append(
            {
                "covered_from": int(row["covered_from"]),
                "covered_to": int(row["covered_to"]),
                "digest": row["digest"] or "",
                "digest_model": row["digest_model"] or "",
                "body_suffix": int(row["body_suffix"] or 0),
                "lineage": lineage if isinstance(lineage, dict) else None,
            }
        )
    return out


async def load_folds(session_id: str, tenant_id: Any) -> list[dict[str, Any]]:
    tenant_id = _coerce_tenant(tenant_id)
    if not session_id or tenant_id <= 0:
        return []

    from app.db import get_pool

    try:
        if not await _session_belongs_to_tenant(session_id, tenant_id):
            logger.warning(
                "history_writer: refuse to load folds, session not owned "
                "(session=%s tenant=%s)",
                session_id,
                tenant_id,
            )
            return []

        pool = get_pool()
        if pool is None:
            return []

        rows = await pool.fetch(
            "SELECT covered_from, covered_to, digest, digest_model, body_suffix, lineage "
            "FROM session_folds WHERE session_id = $1 "
            "ORDER BY covered_from ASC",
            session_id,
        )
    except Exception as exc:  # noqa: BLE001 — 索引读失败按「无折叠」处理
        logger.warning("history_writer: load folds failed (session=%s): %s", session_id, exc)
        return []

    return _decode_fold_rows(rows)


def _runtime_projection_message(message: dict[str, Any]) -> dict[str, Any]:
    from app.agent.message_codec import make_message

    extra = {key: message[key] for key in ("id", "seq") if message.get(key) is not None}
    return make_message(
        role=str(message.get("role") or "user"),
        content=str(message.get("content") or ""),
        tool_call_id=str(message.get("tool_call_id") or ""),
        tool_calls=message.get("tool_calls"),
        **extra,
    )


async def claim_fold_projection(
    session_id: str,
    tenant_id: Any,
    messages: list[dict[str, Any]],
    *,
    expected_source_digest: str,
) -> ProjectionClaim | None:
    from app.agent.compaction import projection_source_digest

    tid = _coerce_tenant(tenant_id)
    if (
        not session_id
        or tid <= 0
        or not messages
        or not _SOURCE_DIGEST_RE.fullmatch(expected_source_digest)
        or projection_source_digest(messages) != expected_source_digest
    ):
        return None

    from app.db import get_pool
    from app.middleware.privacy_middleware import is_no_retention

    if is_no_retention():
        return None

    try:
        pool = get_pool()
        if pool is None:
            return None
        async with pool.acquire() as conn:
            async with conn.transaction():
                session = await conn.fetchrow(
                    "SELECT message_revision FROM sessions "
                    "WHERE id = $1 AND tenant_id = $2 FOR SHARE",
                    session_id,
                    tid,
                )
                if session is None:
                    return None
                revision = int(session["message_revision"])
                rows = await conn.fetch(
                    "SELECT role, content, COALESCE(tool_calls::text, ''), "
                    "COALESCE(turn_id::text, ''), COALESCE(tool_call_id, ''), id, seq "
                    "FROM messages WHERE session_id = $1 "
                    "ORDER BY seq DESC LIMIT $2",
                    session_id,
                    DEFAULT_HISTORY_LIMIT,
                )
                durable = await _decode_message_rows(conn, session_id, rows)
                system = [m for m in messages if m.get("role") == "system"]
                current_source = system + [
                    _runtime_projection_message(message) for message in durable
                ]
                expected_source = system + [
                    _runtime_projection_message(message)
                    for message in messages
                    if message.get("role") != "system"
                ]
                if projection_source_digest(current_source) != projection_source_digest(
                    expected_source
                ):
                    return None
                fold_rows = await conn.fetch(
                    "SELECT covered_from, covered_to, digest, digest_model, body_suffix, lineage "
                    "FROM session_folds WHERE session_id = $1 ORDER BY covered_from ASC",
                    session_id,
                )
                folds = _decode_fold_rows(fold_rows)
                if not folds:
                    return None
                claim_id = str(uuid.uuid4())
                claimed = await conn.fetchrow(
                    "INSERT INTO session_projection_claims "
                    "(id, session_id, source_digest, message_revision) "
                    "VALUES ($1, $2, $3, $4) "
                    "ON CONFLICT (session_id, source_digest) DO NOTHING RETURNING id",
                    claim_id,
                    session_id,
                    expected_source_digest,
                    revision,
                )
                if claimed is None:
                    return None
                return ProjectionClaim(
                    claim_id=str(claimed["id"]),
                    session_id=session_id,
                    tenant_id=tid,
                    source_digest=expected_source_digest,
                    message_revision=revision,
                    folds=folds,
                )
    except Exception as exc:  # noqa: BLE001 — projection is optional; CAS failure is a refusal
        logger.warning("history_writer: projection claim failed (session=%s): %s", session_id, exc)
        return None


async def complete_fold_projection(
    claim: ProjectionClaim, *, projection_digest: str
) -> bool:
    if not _SOURCE_DIGEST_RE.fullmatch(projection_digest):
        return False

    from app.db import get_pool

    try:
        pool = get_pool()
        if pool is None:
            return False
        async with pool.acquire() as conn:
            async with conn.transaction():
                session = await conn.fetchrow(
                    "SELECT message_revision FROM sessions "
                    "WHERE id = $1 AND tenant_id = $2 FOR UPDATE",
                    claim.session_id,
                    claim.tenant_id,
                )
                if session is None or int(session["message_revision"]) != claim.message_revision:
                    return False
                status = await conn.execute(
                    "UPDATE session_projection_claims "
                    "SET status = 'installed', projection_digest = $6, installed_at = NOW() "
                    "WHERE id = $1 AND session_id = $2 AND source_digest = $3 "
                    "AND message_revision = $4 AND status = 'claimed' "
                    "AND EXISTS (SELECT 1 FROM sessions s WHERE s.id = $2 "
                    "AND s.tenant_id = $5 AND s.message_revision = $4)",
                    claim.claim_id,
                    claim.session_id,
                    claim.source_digest,
                    claim.message_revision,
                    claim.tenant_id,
                    projection_digest,
                )
                return _rowcount(status) > 0
    except Exception as exc:  # noqa: BLE001 — never install after an unverifiable CAS
        logger.warning(
            "history_writer: projection completion failed (session=%s claim=%s): %s",
            claim.session_id,
            claim.claim_id,
            exc,
        )
        return False


async def abort_fold_projection(claim: ProjectionClaim) -> None:
    from app.db import get_pool

    try:
        pool = get_pool()
        if pool is None:
            return
        await pool.execute(
            "DELETE FROM session_projection_claims c "
            "WHERE c.id = $1 AND c.session_id = $2 "
            "AND c.status IN ('claimed', 'installed') "
            "AND EXISTS (SELECT 1 FROM sessions s WHERE s.id = $2 AND s.tenant_id = $3)",
            claim.claim_id,
            claim.session_id,
            claim.tenant_id,
        )
    except Exception as exc:  # noqa: BLE001 — stale claimed rows fail closed on future attempts
        logger.warning(
            "history_writer: projection abort failed (session=%s claim=%s): %s",
            claim.session_id,
            claim.claim_id,
            exc,
        )


async def load_message_content(
    session_id: str,
    tenant_id: Any,
    message_id: str,
    *,
    offset: int = 0,
    limit: int = 8000,
) -> tuple[str, int] | None:
    tenant_id = _coerce_tenant(tenant_id)
    if not session_id or not message_id or tenant_id <= 0:
        return None

    from app.db import get_pool

    try:
        if not await _session_belongs_to_tenant(session_id, tenant_id):
            logger.warning(
                "history_writer: refuse to recall, session not owned (session=%s tenant=%s)",
                session_id,
                tenant_id,
            )
            return None

        pool = get_pool()
        if pool is None:
            return None

        row = await pool.fetchrow(
            "SELECT m.content, a.storage_key "
            "FROM messages m "
            "LEFT JOIN message_archives a ON a.ref = m.blob_ref "
            "WHERE m.id = $1 AND m.session_id = $2",
            message_id,
            session_id,
        )
    except Exception as exc:  # noqa: BLE001 — 读失败按"取不回"处理
        logger.warning("history_writer: recall failed (id=%s): %s", message_id, exc)
        return None

    if row is None:
        return None
    content = row["content"] or ""
    storage_key = row["storage_key"]
    if storage_key:
        import asyncio

        from app.media.store import get_store

        try:
            data = await asyncio.to_thread(get_store().read_at, storage_key)
        except Exception as exc:  # noqa: BLE001 — 归档读失败退回截断体
            logger.warning(
                "history_writer: archive read failed (id=%s key=%s): %s",
                message_id,
                storage_key,
                exc,
            )
            data = None
        if data is not None:
            content = data.decode("utf-8", errors="replace")
    total = len(content)
    if limit and limit > 0:
        return content[offset : offset + limit], total
    return content[offset:], total


async def _decode_message_rows(
    pool: Any, session_id: str, rows: list[Any]
) -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    for row in reversed(rows):
        msg: dict[str, Any] = {"role": row["role"], "content": row["content"]}
        if row["id"]:
            msg["id"] = row["id"]
        if row["seq"] is not None:
            msg["seq"] = row["seq"]
        raw_calls = row[2]
        if raw_calls:
            import json

            try:
                calls = json.loads(raw_calls)
            except (TypeError, ValueError):
                calls = None
            if isinstance(calls, list) and calls:
                normalized = _normalize_stored_tool_calls(calls)
                if normalized:
                    msg["tool_calls"] = normalized
        if row[3]:
            msg["turn_id"] = row[3]
        if row[4]:
            msg["tool_call_id"] = row[4]
        out.append(msg)
    if not out:
        return []

    await _backfill_tool_call_names(pool, session_id, out)
    return out


async def load_messages(
    session_id: str, tenant_id: Any, *, limit: int = DEFAULT_HISTORY_LIMIT
) -> list[dict[str, Any]]:
    tenant_id = _coerce_tenant(tenant_id)
    if not session_id or tenant_id <= 0:
        return []

    from app.db import get_pool

    try:
        if not await _session_belongs_to_tenant(session_id, tenant_id):
            logger.warning(
                "history_writer: refuse to load, session not owned (session=%s tenant=%s)",
                session_id,
                tenant_id,
            )
            return []

        pool = get_pool()
        if pool is None:
            return []

        rows = await pool.fetch(
            "SELECT role, content, COALESCE(tool_calls::text, ''), "
            "COALESCE(turn_id::text, ''), COALESCE(tool_call_id, ''), id, seq "
            "FROM messages WHERE session_id = $1 "
            "ORDER BY seq DESC LIMIT $2",
            session_id,
            limit,
        )
    except Exception as exc:  # noqa: BLE001 — 读失败按"无历史"处理
        logger.warning("history_writer: load failed (session=%s): %s", session_id, exc)
        return []

    return await _decode_message_rows(pool, session_id, rows)


def _normalize_stored_tool_calls(calls: list[Any]) -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    for item in calls:
        if isinstance(item, str):
            if item:
                out.append({"id": item, "name": "", "arguments": ""})
            continue
        if isinstance(item, dict):
            if not item.get("id"):
                continue
            fn = item.get("function")
            if isinstance(fn, dict):
                out.append(
                    {
                        "id": str(item["id"]),
                        "name": str(fn.get("name") or ""),
                        "arguments": str(fn.get("arguments") or ""),
                    }
                )
            else:
                out.append(
                    {
                        "id": str(item["id"]),
                        "name": str(item.get("name") or ""),
                        "arguments": str(item.get("arguments") or ""),
                    }
                )
    return out


async def _backfill_tool_call_names(
    pool: Any, session_id: str, messages: list[dict[str, Any]]
) -> None:
    ids = [
        str(tc.get("id"))
        for m in messages
        for tc in (m.get("tool_calls") or [])
        if tc.get("id")
    ]
    if not ids:
        return
    try:
        rows = await pool.fetch(
            "SELECT id, tool_name, COALESCE(input::text, '') "
            "FROM tool_calls WHERE session_id = $1 AND id = ANY($2::text[])",
            session_id,
            ids,
        )
        meta = {r["id"]: (r["tool_name"], r["input"]) for r in rows}
    except Exception as exc:  # noqa: BLE001 — 回填失败不阻断，名字留空
        logger.warning("history_writer: tool name backfill failed (%s): %s", session_id, exc)
        return
    if not meta:
        return
    for m in messages:
        for tc in m.get("tool_calls") or []:
            known = meta.get(str(tc.get("id")))
            if not known:
                continue
            if not tc.get("name"):
                tc["name"] = known[0] or ""
            if not tc.get("arguments"):
                tc["arguments"] = known[1] or ""


def _tool_calls_json(message: dict[str, Any]) -> str | None:
    calls = message.get("tool_calls")
    if not calls:
        return None
    import json

    try:
        return json.dumps(calls, ensure_ascii=False)
    except (TypeError, ValueError):
        return None
