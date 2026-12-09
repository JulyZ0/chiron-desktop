from __future__ import annotations

import calendar
import json
import logging
import time
import uuid
from typing import Any, TypedDict, cast

from app.tools.context import to_tenant_int

logger = logging.getLogger(__name__)

HOT_RESUME_WINDOW_SECONDS = 3600
COLD_RESUME_WINDOW_SECONDS = 24 * 3600

STATUS_RUNNING = "running"
STATUS_CHECKPOINTED = "checkpointed"
STATUS_RESUMING = "resuming"
STATUS_COMPLETED = "completed"
STATUS_FAILED = "failed"
STATUS_CANCELLED = "cancelled"
STATUS_ABANDONED = "abandoned"

STATUS_AWAITING_INPUT = "awaiting_input"

ACTIVE_STATUSES: tuple[str, ...] = (STATUS_RUNNING, STATUS_CHECKPOINTED, STATUS_RESUMING)

SNAPSHOT_MESSAGES_MAX_BYTES = 256 * 1024
SNAPSHOT_MAX_TAIL_MESSAGES = 40

SNAPSHOT_SCHEMA_VERSION = 1
SNAPSHOT_MIN_TAIL_MESSAGES = 4

MAX_TRACKED_TURN_IDS = 512


class RunCheckpoint(TypedDict, total=False):

    schema_version: int
    turn_index: int
    messages: list[dict[str, Any]]
    done_tools: list[str]
    replay_pending: list[str]
    pending: dict[str, Any]
    turn_id: str
    turn_ids: list[str]
    turn_ids_truncated: bool
    usage: dict[str, int]
    last_event_id: str
    instance_id: str
    generation: int
    saved_at: str
    task_meta: dict[str, Any]


def _pool() -> Any:
    from app.db import get_pool

    return get_pool()


def _generation_for(run_token: str, generation: int) -> int:
    from app import run_registry

    if generation > 0:
        return generation
    if not run_token:
        return 0
    current = run_registry.current_run_fence()
    if current is not None and current.run_token == run_token:
        return current.generation
    fence = run_registry.resolve_run_fence(run_token)
    return fence.generation if fence is not None else 0


def _generation_sql() -> str:
    return "COALESCE((checkpoint->>'generation')::int, 0)"


def merge_turn_ids(
    existing: Any,
    current: str,
    *,
    already_truncated: bool = False,
) -> tuple[list[str], bool]:
    out: list[str] = []
    for item in list(existing or []):
        value = str(item or "").strip()
        if value and value not in out:
            out.append(value)
    value = str(current or "").strip()
    if value and value not in out:
        out.append(value)
    truncated = bool(already_truncated)
    if len(out) > MAX_TRACKED_TURN_IDS:
        out = out[-MAX_TRACKED_TURN_IDS:]
        truncated = True
    return out, truncated


def build_snapshot(
    *,
    messages: list[dict[str, Any]],
    turn_index: int,
    turn_id: str = "",
    turn_ids: list[str] | None = None,
    turn_ids_truncated: bool = False,
    done_tools: list[str] | None = None,
    replay_pending: list[str] | None = None,
    usage: dict[str, int] | None = None,
    last_event_id: str = "",
    instance_id: str = "",
    generation: int = 0,
    task_meta: dict[str, Any] | None = None,
    max_tail_messages: int = SNAPSHOT_MAX_TAIL_MESSAGES,
    min_tail_messages: int = SNAPSHOT_MIN_TAIL_MESSAGES,
) -> RunCheckpoint:
    limit = max(min_tail_messages, max_tail_messages)
    tail: list[dict[str, Any]] = []
    used = 0
    for message in reversed(messages):
        size = len(json.dumps(message, ensure_ascii=False).encode("utf-8"))
        if tail and (len(tail) >= limit or used + size > SNAPSHOT_MESSAGES_MAX_BYTES):
            break
        tail.append(message)
        used += size
    tail.reverse()
    if not tail:
        tail = messages[-min_tail_messages:]

    return RunCheckpoint(
        schema_version=SNAPSHOT_SCHEMA_VERSION,
        turn_index=turn_index,
        messages=tail,
        done_tools=list(done_tools or []),
        replay_pending=list(replay_pending or []),
        usage=dict(usage or {}),
        turn_id=turn_id,
        turn_ids=list(turn_ids or []),
        turn_ids_truncated=bool(turn_ids_truncated),
        last_event_id=last_event_id,
        instance_id=instance_id,
        generation=generation,
        saved_at=time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        task_meta=dict(task_meta or {}),
    )


async def save(
    *,
    tenant_id: int,
    session_id: str,
    checkpoint: RunCheckpoint,
    run_token: str = "",
    instance_id: str = "",
    generation: int = 0,
) -> bool:
    if not session_id:
        return False

    payload = json.dumps(checkpoint, ensure_ascii=False)
    now_token = run_token or uuid.uuid4().hex
    now_generation = _generation_for(run_token, generation)
    if run_token and now_generation < 1:
        return False
    if run_token:
        payload_obj: dict[str, Any] = dict(checkpoint)
        payload_obj["generation"] = now_generation
        payload = json.dumps(payload_obj, ensure_ascii=False)
    try:
        pool = _pool()
        if pool is None:
            return False

        updated = await pool.execute(
            """
            UPDATE agent_runs
               SET checkpoint = $3::jsonb,
                   checkpoint_at = now(),
                   turn_id = $4,
                   run_token = COALESCE(NULLIF($5, ''), run_token),
                   instance_id = COALESCE(NULLIF($6, ''), instance_id),
                   updated_at = now()
             WHERE session_id = $1
               AND ($2 = 0 OR tenant_id = $2)
               AND status IN ('running', 'checkpointed', 'resuming')
               AND ($5 = '' OR (run_token = $5 AND COALESCE((checkpoint->>'generation')::int, 0) = $7))
            """,
            session_id,
            to_tenant_int(tenant_id),
            payload,
            str(checkpoint.get("turn_id", "") or ""),
            now_token,
            instance_id,
            now_generation,
        )
        if _rowcount(updated) > 0:
            return True
        if run_token:
            return False

        await pool.execute(
            """
            INSERT INTO agent_runs
                (id, tenant_id, session_id, turn_id, run_token, status,
                 checkpoint, checkpoint_at, instance_id, created_at, updated_at)
            VALUES ($1, $2, $3, $4, $5, 'running', $6::jsonb, now(), $7, now(), now())
            """,
            uuid.uuid4().hex,
            to_tenant_int(tenant_id),
            session_id,
            str(checkpoint.get("turn_id", "") or "") or None,
            now_token,
            payload,
            instance_id or None,
        )
        return True
    except Exception as exc:  # noqa: BLE001 — 落盘失败不改变对话行为
        logger.warning("checkpoint save failed (session=%s): %s", session_id, exc)
        return False


async def load(*, tenant_id: int, session_id: str) -> RunCheckpoint | None:
    if not session_id:
        return None
    try:
        pool = _pool()
        if pool is None:
            return None
        row = await pool.fetchrow(
            """
            SELECT checkpoint, checkpoint_at, status
              FROM agent_runs
             WHERE session_id = $1 AND ($2 = 0 OR tenant_id = $2)
               AND status IN ('running', 'checkpointed', 'resuming')
             ORDER BY updated_at DESC
             LIMIT 1
            """,
            session_id,
            to_tenant_int(tenant_id),
        )
        if row is None:
            return None
        raw = row["checkpoint"]
        if raw is None:
            return None
        parsed = json.loads(raw) if isinstance(raw, str) else dict(raw)
        return cast(RunCheckpoint, parsed)
    except Exception as exc:  # noqa: BLE001
        logger.warning("checkpoint load failed (session=%s): %s", session_id, exc)
        return None


async def mark(
    *,
    tenant_id: int,
    session_id: str,
    status: str,
    run_token: str = "",
    generation: int = 0,
) -> bool:
    if not session_id:
        return False
    if generation < 0:
        return False
    now_generation = _generation_for(run_token, generation)
    try:
        pool = _pool()
        if pool is None:
            return False
        result = await pool.execute(
            """
            UPDATE agent_runs
               SET status = $3, updated_at = now()
             WHERE session_id = $1 AND ($2 = 0 OR tenant_id = $2)
               AND ($4 = '' OR (run_token = $4 AND COALESCE((checkpoint->>'generation')::int, 0) = $5))
               AND status IN ('running', 'checkpointed', 'resuming')
            """,
            session_id,
            to_tenant_int(tenant_id),
            status,
            run_token or "",
            now_generation,
        )
        return _rowcount(result) > 0
    except Exception as exc:  # noqa: BLE001
        logger.warning("checkpoint mark failed (session=%s): %s", session_id, exc)
        return False


async def claim(
    *,
    tenant_id: int,
    session_id: str,
    expected_run_token: str,
    expected_generation: int = 0,
    new_run_token: str,
) -> bool:
    if not session_id or not expected_run_token or not new_run_token:
        return False
    if expected_generation < 0:
        return False
    new_generation = expected_generation + 1
    try:
        pool = _pool()
        if pool is None:
            return False
        result = await pool.execute(
            """
            UPDATE agent_runs
               SET status = $5,
                   run_token = $6,
                   checkpoint = jsonb_set(
                       COALESCE(checkpoint, '{}'::jsonb), '{generation}', to_jsonb($7::int), true
                   ),
                   updated_at = now()
             WHERE session_id = $1
               AND ($2 = 0 OR tenant_id = $2)
               AND status IN ('running', 'checkpointed')
               AND run_token = $3
               AND COALESCE((checkpoint->>'generation')::int, 0) = $4
            """,
            session_id,
            to_tenant_int(tenant_id),
            expected_run_token,
            expected_generation,
            STATUS_RESUMING,
            new_run_token,
            new_generation,
        )
        if _rowcount(result) < 1:
            return False
        from app import run_registry

        run_registry.bind_run_fence(new_run_token, new_generation)
        return True
    except Exception as exc:  # noqa: BLE001
        logger.warning("checkpoint claim failed (session=%s): %s", session_id, exc)
        return False


async def claim_new(
    *, tenant_id: int, session_id: str, run_token: str, generation: int
) -> bool:
    if not session_id or not run_token or generation < 1:
        return False
    try:
        pool = _pool()
        if pool is None:
            return False
        result = await pool.execute(
            """
            INSERT INTO agent_runs
                (id, tenant_id, session_id, run_token, status, checkpoint,
                 instance_id, created_at, updated_at)
            VALUES ($1, $2, $3, $4, 'running', jsonb_build_object('generation', $5::int),
                    NULL, now(), now())
            ON CONFLICT (session_id) WHERE status IN ('running', 'checkpointed', 'resuming')
            DO UPDATE SET run_token = agent_runs.run_token, updated_at = agent_runs.updated_at
             WHERE agent_runs.run_token = $4
               AND COALESCE((agent_runs.checkpoint->>'generation')::int, 0) = $5
            """,
            uuid.uuid4().hex,
            to_tenant_int(tenant_id),
            session_id,
            run_token,
            generation,
        )
        if _rowcount(result) < 1:
            return False
        from app import run_registry

        run_registry.bind_run_fence(run_token, generation)
        return True
    except Exception as exc:  # noqa: BLE001
        logger.warning("checkpoint initial claim failed (session=%s): %s", session_id, exc)
        return False


async def active_row(*, tenant_id: int, session_id: str) -> dict[str, Any] | None:
    if not session_id:
        return None
    try:
        pool = _pool()
        if pool is None:
            return None
        row = await pool.fetchrow(
            """
            SELECT status, run_token,
                   COALESCE((checkpoint->>'generation')::int, 0) AS generation
              FROM agent_runs
             WHERE session_id = $1 AND ($2 = 0 OR tenant_id = $2)
               AND status IN ('running', 'checkpointed', 'resuming')
             ORDER BY updated_at DESC
             LIMIT 1
            """,
            session_id,
            to_tenant_int(tenant_id),
        )
        if row is None:
            return None
        return {
            "status": str(row.get("status") or ""),
            "run_token": str(row.get("run_token") or ""),
            "generation": int(row.get("generation") or 0),
        }
    except Exception as exc:  # noqa: BLE001
        logger.warning("active run row read failed (session=%s): %s", session_id, exc)
        return None


async def adopt(
    *,
    tenant_id: int,
    session_id: str,
    expected_run_token: str,
    expected_generation: int,
    new_run_token: str,
    new_generation: int,
) -> bool:
    if not session_id or not new_run_token:
        return False
    if expected_generation < 0 or new_generation < 1:
        return False
    try:
        pool = _pool()
        if pool is None:
            return False
        result = await pool.execute(
            """
            UPDATE agent_runs
               SET status = 'running',
                   run_token = $5,
                   checkpoint = jsonb_set(
                       COALESCE(checkpoint, '{}'::jsonb), '{generation}', to_jsonb($6::int), true
                   ),
                   updated_at = now()
             WHERE session_id = $1
               AND ($2 = 0 OR tenant_id = $2)
               AND status IN ('running', 'checkpointed', 'resuming')
               -- COALESCE 而不是 `run_token = $3`：迁移前的活跃行 token 可能是 NULL，
               -- 而 `NULL = ''` 在 SQL 里是 NULL（不成立）⇒ 那行永远匹配不上、
               -- 永远接管不了，正是本函数要消灭的那种"永久卡死"。空串与 NULL 在这里
               -- 语义相同，都是"这行没有归属凭据"。
               AND COALESCE(run_token, '') = $3
               AND COALESCE((checkpoint->>'generation')::int, 0) = $4
            """,
            session_id,
            to_tenant_int(tenant_id),
            expected_run_token,
            expected_generation,
            new_run_token,
            new_generation,
        )
        if _rowcount(result) < 1:
            return False
        from app import run_registry

        run_registry.bind_run_fence(new_run_token, new_generation)
        return True
    except Exception as exc:  # noqa: BLE001
        logger.warning("checkpoint adopt failed (session=%s): %s", session_id, exc)
        return False


async def load_recent_task_meta(
    *, tenant_id: int, session_id: str
) -> dict[str, Any]:
    if not session_id:
        return {}
    try:
        pool = _pool()
        if pool is None:
            return {}
        row = await pool.fetchrow(
            """
            SELECT checkpoint -> 'task_meta' AS task_meta
              FROM agent_runs
             WHERE session_id = $1 AND ($2 = 0 OR tenant_id = $2)
               AND checkpoint IS NOT NULL
             ORDER BY updated_at DESC
             LIMIT 1
            """,
            session_id,
            to_tenant_int(tenant_id),
        )
        if row is None or row["task_meta"] is None:
            return {}
        raw = row["task_meta"]
        parsed = json.loads(raw) if isinstance(raw, str) else dict(raw)
        return parsed if isinstance(parsed, dict) else {}
    except Exception as exc:  # noqa: BLE001
        logger.warning("recent task_meta load failed (session=%s): %s", session_id, exc)
        return {}


async def load_awaiting(
    *, tenant_id: int, session_id: str
) -> dict[str, Any] | None:
    if not session_id:
        return None
    try:
        pool = _pool()
        if pool is None:
            return None
        row = await pool.fetchrow(
            """
            SELECT checkpoint, run_token,
                   COALESCE((checkpoint->>'generation')::int, 0) AS generation
              FROM agent_runs
             WHERE session_id = $1 AND ($2 = 0 OR tenant_id = $2)
               AND status = 'awaiting_input'
             ORDER BY updated_at DESC
             LIMIT 1
            """,
            session_id,
            to_tenant_int(tenant_id),
        )
        if row is None or row["checkpoint"] is None:
            return None
        raw = row["checkpoint"]
        parsed = json.loads(raw) if isinstance(raw, str) else dict(raw)
        if not isinstance(parsed, dict):
            return None
        return {
            "checkpoint": cast(RunCheckpoint, parsed),
            "run_token": str(row["run_token"] or ""),
            "generation": int(
                row.get("generation")
                if row.get("generation") is not None
                else parsed.get("generation") or 0
            ),
        }
    except Exception as exc:  # noqa: BLE001
        logger.warning("awaiting-input load failed (session=%s): %s", session_id, exc)
        return None


async def claim_awaiting(
    *,
    tenant_id: int,
    session_id: str,
    expected_run_token: str = "",
    expected_generation: int = 0,
    new_run_token: str,
) -> bool:
    if not session_id or not expected_run_token or not new_run_token or expected_generation < 0:
        return False
    new_generation = expected_generation + 1
    try:
        pool = _pool()
        if pool is None:
            return False
        result = await pool.execute(
            """
            UPDATE agent_runs
               SET status = 'resuming', run_token = $5,
                   checkpoint = jsonb_set(
                       COALESCE(checkpoint, '{}'::jsonb), '{generation}', to_jsonb($6::int), true
                   ),
                   updated_at = now()
             WHERE session_id = $1 AND ($2 = 0 OR tenant_id = $2)
               AND status = 'awaiting_input'
               AND run_token = $3
               AND COALESCE((checkpoint->>'generation')::int, 0) = $4
            """,
            session_id,
            to_tenant_int(tenant_id),
            expected_run_token,
            expected_generation,
            new_run_token,
            new_generation,
        )
        if _rowcount(result) < 1:
            return False
        from app import run_registry

        run_registry.bind_run_fence(new_run_token, new_generation)
        return True
    except Exception as exc:  # noqa: BLE001 — 唯一索引冲突是**预期**结果，不是故障
        logger.info("awaiting-input claim rejected (session=%s): %s", session_id, str(exc)[:160])
        return False


async def release_awaiting(
    *, tenant_id: int, session_id: str, run_token: str = "", generation: int = 0
) -> bool:
    if not session_id:
        return False
    now_generation = _generation_for(run_token, generation)
    if run_token and now_generation < 1:
        return False
    try:
        pool = _pool()
        if pool is None:
            return False
        result = await pool.execute(
            """
            UPDATE agent_runs
               SET status = 'abandoned', updated_at = now()
             WHERE session_id = $1 AND ($2 = 0 OR tenant_id = $2)
               AND status = 'awaiting_input'
               AND ($3 = '' OR (run_token = $3 AND COALESCE((checkpoint->>'generation')::int, 0) = $4))
            """,
            session_id,
            to_tenant_int(tenant_id),
            run_token or "",
            now_generation,
        )
        return _rowcount(result) > 0
    except Exception as exc:  # noqa: BLE001
        logger.warning("awaiting-input release failed (session=%s): %s", session_id, exc)
        return False


async def abandon_stale_awaiting(*, limit: int = 50) -> int:
    try:
        pool = _pool()
        if pool is None:
            return 0
        result = await pool.execute(
            """
            UPDATE agent_runs r
               SET status = 'abandoned', updated_at = now()
             WHERE r.status = 'awaiting_input'
               AND r.session_id IN (
                       SELECT r2.session_id FROM agent_runs r2
                        WHERE r2.status = 'awaiting_input'
                          AND NOT EXISTS (
                                  SELECT 1 FROM pending_interactions p
                                   WHERE p.session_id = r2.session_id
                                     AND p.status IN ('pending', 'answered')
                                     AND p.expires_at > now()
                              )
                        ORDER BY r2.updated_at ASC
                        LIMIT $1
                   )
            """,
            max(1, int(limit)),
        )
    except Exception as exc:  # noqa: BLE001
        logger.warning("stale awaiting-input sweep failed: %s", exc)
        return 0
    return _rowcount(result)


async def pending_tool_calls(
    *, session_id: str, limit: int = 50
) -> list[dict[str, Any]]:
    if not session_id:
        return []
    try:
        pool = _pool()
        if pool is None:
            return []
        rows = await pool.fetch(
            """
            SELECT id, tool_name, turn_id
              FROM tool_calls
             WHERE session_id = $1
               AND COALESCE(output, '') = ''
             ORDER BY created_at DESC
             LIMIT $2
            """,
            session_id,
            max(1, int(limit)),
        )
    except Exception as exc:  # noqa: BLE001 — 判定失败按"没有待重放"处理（不阻断续跑）
        logger.warning("pending tool calls lookup failed (session=%s): %s", session_id, exc)
        return []

    out: list[dict[str, Any]] = []
    for row in rows or []:
        try:
            out.append(
                {
                    "id": str(row["id"]),
                    "tool_name": str(row["tool_name"] or ""),
                    "turn_id": str(row["turn_id"] or ""),
                }
            )
        except (KeyError, TypeError):
            continue
    return out


def resume_window(checkpoint: RunCheckpoint) -> str:
    saved_at = str(checkpoint.get("saved_at", "") or "")
    if not saved_at:
        return "cold"
    try:
        saved = calendar.timegm(time.strptime(saved_at, "%Y-%m-%dT%H:%M:%SZ"))
    except ValueError:
        return "cold"
    age = time.time() - saved
    if age <= HOT_RESUME_WINDOW_SECONDS:
        return "hot"
    if age <= COLD_RESUME_WINDOW_SECONDS:
        return "cold"
    return "abandoned"


def _rowcount(result: Any) -> int:
    text = str(result or "")
    if text.startswith("INSERT "):
        parts = text.split()
        return int(parts[-1]) if len(parts) >= 3 else 0
    if text.startswith("UPDATE "):
        try:
            return int(text.split(" ", 1)[1])
        except (IndexError, ValueError):
            return 0
    return 0
