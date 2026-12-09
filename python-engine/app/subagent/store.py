from __future__ import annotations

import asyncio
import logging
from typing import Any

from app.observability.metrics import (
    SUBAGENT_PERSIST_FAILED,
    SUBAGENT_RUN_STARTED,
    SUBAGENT_RUN_TERMINAL,
    SUBAGENT_RUN_UNFINALIZED,
)
from app.subagent.redact import redact_payload, redact_text

logger = logging.getLogger(__name__)

_TERMINAL_STATUSES = frozenset({"completed", "failed", "cancelled", "lost", "partial"})


def _status_label(status: str) -> str:
    value = (status or "").strip().lower()
    return value if value in _TERMINAL_STATUSES else "other"

STEP_MAX_CHARS = 32 * 1024
STEP_FLUSH_SIZE = 20
SUMMARY_MAX_CHARS = 4000

STEP_INSERT_SQL = """
INSERT INTO subagent_run_steps
    (run_id, seq, kind, role, tool_name, tool_call_id, content, truncated, input_tokens, output_tokens)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (run_id, seq) DO NOTHING
"""

RUN_INSERT_SQL = """
INSERT INTO subagent_runs
    (id, root_session_id, turn_id, parent_run_id, depth, tenant_id, user_id, agent_id, profile_name,
     task, status, read_only, write_paths, started_at, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13::jsonb, now(), now())
ON CONFLICT (id) DO NOTHING
"""

RERUN_OF_SQL = "UPDATE subagent_runs SET rerun_of = $2 WHERE id = $1"

INHERITED_MESSAGES_SQL = "UPDATE subagent_runs SET inherited_messages = $2 WHERE id = $1"

RESUMED_FROM_SQL = (
    "UPDATE subagent_runs SET resumed_from = $2, resume_at_step = $3 WHERE id = $1"
)

LINEAGE_SQL = (
    "UPDATE subagent_runs SET root_run_id = $2 WHERE id = $1 AND root_run_id IS NULL"
)

ROOT_RESOLVE_SQL = """
WITH src AS (
    SELECT (SELECT root_run_id FROM subagent_runs WHERE id = $2) AS resumed_root,
           (SELECT id         FROM subagent_runs WHERE id = $2) AS resumed_row,
           (SELECT root_run_id FROM subagent_runs WHERE id = $3) AS parent_root,
           (SELECT id          FROM subagent_runs WHERE id = $3) AS parent_row
)
SELECT COALESCE(resumed_root, resumed_row, parent_root, parent_row, $1) AS root,
       CASE WHEN resumed_row IS NOT NULL AND resumed_root IS NULL
            THEN $2 ELSE NULL END AS claim_source
  FROM src
"""

LINEAGE_USAGE_SQL = """
SELECT COALESCE(sum(input_tokens + output_tokens), 0)::bigint AS tokens,
       count(*)::int                                           AS runs
  FROM subagent_runs
 WHERE root_run_id = $1 AND tenant_id = $2
"""

SESSION_USAGE_SQL = """
SELECT COALESCE(sum(t.input_tokens + t.output_tokens), 0)::bigint AS tokens,
       count(*)::int                                              AS runs
  FROM turns t
  JOIN users u ON u.id = t.user_id
 WHERE t.session_id = $1 AND u.tenant_id = $2
"""

LIFECYCLE_SQL = """
UPDATE subagent_runs
   SET retryable = COALESCE($2, retryable),
       output_bytes = COALESCE($3, output_bytes),
       validator_mode = COALESCE($4, validator_mode),
       validator_outcome = COALESCE($5, validator_outcome),
       validator_attempt = COALESCE($6, validator_attempt),
       error_code = COALESCE($7, error_code)
 WHERE id = $1
"""

REAP_STALE_SQL = """
WITH last_seen AS (
    SELECT r.id,
           COALESCE(
               (SELECT max(s.created_at) FROM subagent_run_steps s WHERE s.run_id = r.id),
               r.started_at,
               r.created_at
           ) AS seen_at
      FROM subagent_runs r
     WHERE r.status = 'running'
),
doomed AS (
    SELECT ls.id,
           (SELECT COALESCE(SUM(s.input_tokens), 0)
              FROM subagent_run_steps s WHERE s.run_id = ls.id)::bigint  AS in_tokens,
           (SELECT COALESCE(SUM(s.output_tokens), 0)
              FROM subagent_run_steps s WHERE s.run_id = ls.id)::bigint  AS out_tokens,
           (SELECT COUNT(*) FROM subagent_run_steps s WHERE s.run_id = ls.id)::int AS step_rows
      FROM last_seen ls
     WHERE ls.seen_at < now() - make_interval(hours => $1::int)
)
UPDATE subagent_runs r
   SET status = 'lost', finished_at = now(),
       error = 'unreaped: 进程未收尾（重启或超时）',
       input_tokens = d.in_tokens,
       output_tokens = d.out_tokens,
       steps = CASE WHEN d.step_rows > COALESCE(r.steps, 0) THEN d.step_rows ELSE r.steps END
  FROM doomed d
 WHERE r.id = d.id
"""

BACKFILL_LOST_USAGE_SQL = """
WITH zeroed AS (
    SELECT r.id
      FROM subagent_runs r
     WHERE r.status = 'lost'
       AND COALESCE(r.input_tokens, 0) + COALESCE(r.output_tokens, 0) = 0
),
filled AS (
    SELECT z.id,
           (SELECT COALESCE(SUM(s.input_tokens), 0)
              FROM subagent_run_steps s WHERE s.run_id = z.id)::bigint  AS in_tokens,
           (SELECT COALESCE(SUM(s.output_tokens), 0)
              FROM subagent_run_steps s WHERE s.run_id = z.id)::bigint  AS out_tokens,
           (SELECT COUNT(*) FROM subagent_run_steps s WHERE s.run_id = z.id)::int AS step_rows
      FROM zeroed z
)
UPDATE subagent_runs r
   SET input_tokens = f.in_tokens,
       output_tokens = f.out_tokens,
       steps = CASE WHEN f.step_rows > COALESCE(r.steps, 0) THEN f.step_rows ELSE r.steps END
  FROM filled f
 WHERE r.id = f.id
   AND f.in_tokens + f.out_tokens > 0
"""

RUN_FINISH_SQL = """
UPDATE subagent_runs
   SET status = $2, summary = $3, summary_format = $4, artifacts = $5::jsonb,
       input_tokens = $6, output_tokens = $7, steps = $8, cost_cents = $9,
       redacted_count = $10, error = $11, finished_at = now()
 WHERE id = $1
"""



def _update_count(result: Any) -> int:
    try:
        return int(str(result).split()[-1])
    except Exception:  # noqa: BLE001
        return 0


class SubagentRunStore:

    def __init__(self, pool: Any = None) -> None:
        self._pool = pool
        self._buffers: dict[str, list[tuple[Any, ...]]] = {}
        self._seq: dict[str, int] = {}
        self._redacted_hits: dict[str, int] = {}
        self._lock = asyncio.Lock()
        self._broken = False
        self._lineage_warned = False
        self._session_warned = False
        self._unfinalized: set[str] = set()

    @property
    def available(self) -> bool:
        return self._pool is not None and not self._broken

    def _next_seq(self, run_id: str) -> int:
        self._seq[run_id] = self._seq.get(run_id, 0) + 1
        return self._seq[run_id]

    async def start_run(
        self,
        *,
        run_id: str,
        root_session_id: str,
        turn_id: str = "",
        parent_run_id: str = "",
        rerun_of: str = "",
        depth: int = 1,
        tenant_id: int = 0,
        user_id: str = "",
        agent_id: str | None = None,
        profile_name: str = "",
        task: str = "",
        read_only: bool = False,
        write_paths: list[str] | None = None,
        inherited_messages: int = 0,
        resumed_from: str = "",
        resume_at_step: int | None = None,
    ) -> str:
        if not self.available:
            return ""
        import json

        safe_task, hits = redact_text(task)
        if hits:
            logger.info("subagent task redacted %d fragment(s)", hits)
        try:
            await self._pool.execute(
                RUN_INSERT_SQL,
                run_id,
                root_session_id,
                turn_id or None,
                parent_run_id or None,
                depth,
                tenant_id or None,
                user_id or None,
                agent_id,
                profile_name or None,
                safe_task,
                "running",
                read_only,
                json.dumps(write_paths or []),
            )
        except Exception as exc:  # noqa: BLE001
            self._degrade("start_run", exc)
            return ""
        if rerun_of:
            try:
                await self._pool.execute(RERUN_OF_SQL, run_id, rerun_of)
            except Exception as exc:  # noqa: BLE001
                logger.warning(
                    "subagent rerun_of 写入失败（run=%s, rerun_of=%s）：请执行迁移 "
                    "f3a91c2d5e08；本次运行的落库不受影响: %s",
                    run_id, rerun_of, str(exc)[:160],
                )
        if inherited_messages:
            try:
                await self._pool.execute(
                    INHERITED_MESSAGES_SQL, run_id, int(inherited_messages)
                )
            except Exception as exc:  # noqa: BLE001
                logger.warning(
                    "subagent inherited_messages 写入失败（run=%s）：请执行迁移 "
                    "0004_subagent_inherited_messages；本次运行的落库不受影响: %s",
                    run_id,
                    str(exc)[:160],
                )
        if resumed_from:
            try:
                await self._pool.execute(
                    RESUMED_FROM_SQL, run_id, resumed_from, resume_at_step
                )
            except Exception as exc:  # noqa: BLE001
                logger.warning(
                    "subagent resumed_from 写入失败（run=%s, resumed_from=%s）：请执行迁移 "
                    "0008_subagent_resume_link；本次运行的落库不受影响: %s",
                    run_id,
                    resumed_from,
                    str(exc)[:160],
                )
        root = run_id
        try:
            row = await self._pool.fetchrow(
                ROOT_RESOLVE_SQL, run_id, resumed_from, parent_run_id
            )
            root = str((row["root"] if row else "") or run_id)
            await self._pool.execute(LINEAGE_SQL, run_id, root)
            claim = (row["claim_source"] if row else None) or ""
            if claim:
                await self._pool.execute(LINEAGE_SQL, claim, root)
        except Exception as exc:  # noqa: BLE001
            logger.warning(
                "subagent root_run_id 写入失败（run=%s, resumed_from=%s, parent=%s）："
                "请执行迁移 0021_subagent_lineage_root；本次运行的落库不受影响: %s",
                run_id,
                resumed_from,
                parent_run_id,
                str(exc)[:160],
            )
        self._mark_started(run_id)
        return root

    async def add_step(
        self,
        run_id: str,
        *,
        kind: str,
        content: str = "",
        role: str = "",
        tool_name: str = "",
        tool_call_id: str = "",
        input_tokens: int = 0,
        output_tokens: int = 0,
    ) -> None:
        if not self.available:
            return
        safe, hits = redact_text(content or "")
        truncated = False
        if len(safe) > STEP_MAX_CHARS:
            safe = safe[:STEP_MAX_CHARS]
            truncated = True
        row = (
            run_id,
            self._next_seq(run_id),
            kind,
            role or None,
            tool_name or None,
            tool_call_id or None,
            safe,
            truncated,
            int(input_tokens or 0),
            int(output_tokens or 0),
        )
        async with self._lock:
            buf = self._buffers.setdefault(run_id, [])
            buf.append(row)
            should_flush = len(buf) >= STEP_FLUSH_SIZE
        if hits:
            self._redacted_hits[run_id] = self._redacted_hits.get(run_id, 0) + hits
        if should_flush:
            await self.flush_steps(run_id)

    async def flush_steps(self, run_id: str) -> None:
        if not self.available:
            return
        async with self._lock:
            rows = self._buffers.pop(run_id, [])
        if not rows:
            return
        try:
            await self._pool.executemany(STEP_INSERT_SQL, rows)
        except Exception as exc:  # noqa: BLE001
            self._degrade("flush_steps", exc)

    async def finish_run(
        self,
        run_id: str,
        *,
        status: str,
        summary: str = "",
        summary_format: str = "markdown",
        artifacts: list[dict[str, Any]] | None = None,
        input_tokens: int = 0,
        output_tokens: int = 0,
        steps: int = 0,
        cost_cents: int = 0,
        error: str = "",
    ) -> None:
        if not self.available:
            return
        import json

        await self.flush_steps(run_id)
        safe_summary, summary_hits = redact_text(summary or "")
        if len(safe_summary) > SUMMARY_MAX_CHARS:
            safe_summary = safe_summary[:SUMMARY_MAX_CHARS]
        safe_artifacts, artifact_hits = redact_payload(artifacts or [])
        safe_error, error_hits = redact_text(error or "")
        redacted = self._redacted_hits.pop(run_id, 0) + summary_hits + artifact_hits + error_hits
        try:
            await self._pool.execute(
                RUN_FINISH_SQL,
                run_id,
                status,
                safe_summary or None,
                summary_format,
                json.dumps(safe_artifacts, ensure_ascii=False),
                int(input_tokens or 0),
                int(output_tokens or 0),
                int(steps or 0),
                int(cost_cents or 0),
                int(redacted),
                safe_error or None,
            )
        except Exception as exc:  # noqa: BLE001
            self._degrade("finish_run", exc)
            return
        self._mark_finalized(run_id, status)

    async def mark_lifecycle(
        self,
        run_id: str,
        *,
        retryable: bool | None = None,
        output_bytes: int | None = None,
        validator_mode: str | None = None,
        validator_outcome: str | None = None,
        validator_attempt: int | None = None,
        error_code: str | None = None,
    ) -> None:
        if not self.available:
            return
        try:
            await self._pool.execute(
                LIFECYCLE_SQL,
                run_id,
                retryable,
                None if output_bytes is None else int(output_bytes),
                validator_mode,
                validator_outcome,
                None if validator_attempt is None else int(validator_attempt),
                error_code,
            )
        except Exception as exc:  # noqa: BLE001
            self._degrade("mark_lifecycle", exc)

    async def reap_stale_runs(self, *, max_age_hours: int) -> int:
        if not self.available or max_age_hours <= 0:
            return 0
        try:
            result = await self._pool.execute(REAP_STALE_SQL, int(max_age_hours))
        except Exception as exc:  # noqa: BLE001
            self._degrade("reap_stale_runs", exc)
            return 0
        count = _update_count(result)
        if count > 0:
            SUBAGENT_RUN_TERMINAL.labels(status="lost").inc(count)
        try:
            backfilled = _update_count(await self._pool.execute(BACKFILL_LOST_USAGE_SQL))
        except Exception as exc:  # noqa: BLE001
            self._degrade("backfill_lost_usage", exc)
            backfilled = 0
        if backfilled > 0:
            logger.warning(
                "subagent reaper: backfilled usage on %d lost run(s) from step rows", backfilled
            )
        return count

    async def lineage_usage(self, root_run_id: str, tenant_id: int) -> tuple[int, int] | None:
        if not self.available or not root_run_id or not tenant_id:
            return None
        try:
            row = await self._pool.fetchrow(LINEAGE_USAGE_SQL, root_run_id, tenant_id)
        except Exception as exc:  # noqa: BLE001
            if not self._lineage_warned:
                self._lineage_warned = True
                logger.warning(
                    "subagent lineage_usage 查询失败（此后不再重复告警）：请执行迁移 "
                    "0021_subagent_lineage_root: %s",
                    str(exc)[:160],
                )
            return None
        if row is None:
            return (0, 0)
        return int(row["tokens"] or 0), int(row["runs"] or 0)

    async def session_usage(self, session_id: str, tenant_id: int) -> tuple[int, int] | None:
        if not self.available or not session_id or not tenant_id:
            return None
        try:
            row = await self._pool.fetchrow(SESSION_USAGE_SQL, session_id, tenant_id)
        except Exception as exc:  # noqa: BLE001
            if not self._session_warned:
                self._session_warned = True
                logger.warning(
                    "subagent session_usage 查询失败（此后不再重复告警）：%s", str(exc)[:160]
                )
            return None
        if row is None:
            return None
        return int(row["tokens"] or 0), int(row["runs"] or 0)


    def _mark_started(self, run_id: str) -> None:
        SUBAGENT_RUN_STARTED.inc()
        self._unfinalized.add(run_id)
        SUBAGENT_RUN_UNFINALIZED.set(len(self._unfinalized))

    def _mark_finalized(self, run_id: str, status: str) -> None:
        SUBAGENT_RUN_TERMINAL.labels(status=_status_label(status)).inc()
        if run_id not in self._unfinalized:
            return
        self._unfinalized.discard(run_id)
        SUBAGENT_RUN_UNFINALIZED.set(len(self._unfinalized))


    def _degrade(self, where: str, exc: Exception) -> None:
        message = str(exc)
        SUBAGENT_PERSIST_FAILED.labels(component="db", op=where).inc()
        if "does not exist" in message or "UndefinedTable" in message:
            if not self._broken:
                logger.warning(
                    "subagent 运行表不可用（%s）：请执行迁移 5e244b718fd1 —— 本次运行不落库",
                    where,
                )
            self._broken = True
        else:
            logger.warning("subagent 落库失败（%s）: %s", where, message[:200])

    def pending_step_count(self, run_id: str) -> int:
        return len(self._buffers.get(run_id, []))

    def step_count(self, run_id: str) -> int:
        return self._seq.get(run_id, 0)
