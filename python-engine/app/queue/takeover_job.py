from __future__ import annotations

import json
import logging
import time
import uuid
from dataclasses import dataclass, field
from datetime import UTC, datetime
from typing import Any

from app.agent import takeover as l0

logger = logging.getLogger(__name__)

LEASE_NAME = "engine:takeover:lease"
LEASE_TTL_SECONDS = 300

SEGMENT_KEY_PREFIX = "engine:takeover:segment:"
SEGMENT_TTL_SECONDS = 30 * 60

PRESENCE_KEY_PREFIX = "engine:takeover:presence:"
PRESENCE_TTL_SECONDS = 15 * 60

AUDIT_FILE = "takeover_audit.jsonl"

TAKEOVER_PROMPT = """\
【Super-agent 定时巡检】这是系统的自动巡检，不是用户的新指令。

请按以下顺序处理：
1. 读本会话的任务板与会话记录，判断哪些工作**用户已经要求过、但尚未完成**。
2. 只推进这些工作。不新增范围、不重构、不做未经请求的改动。
3. 若没有可推进的工作，直接回复"无事可做"并结束本轮。不要为了显得有用而编造任务。
4. 需要用户确认的操作会挂起等待，不要试图绕过。

推进时请简要说明：做了什么、还剩什么。
"""


@dataclass
class RunOutcome:

    ok: bool = False
    tokens: int = 0
    error: str = ""
    progressed: bool = False


@dataclass
class TickResult:

    considered: int = 0
    started: int = 0
    skipped: dict[str, int] = field(default_factory=dict)
    failed: int = 0
    skipped_global: str = ""

    def skip(self, reason: str) -> None:
        self.skipped[reason] = self.skipped.get(reason, 0) + 1




def lease_key() -> str:
    from app.redis_keys import rkey

    return rkey(LEASE_NAME)


def segment_key(session_id: str) -> str:
    from app.redis_keys import rkey

    return rkey(f"{SEGMENT_KEY_PREFIX}{session_id}")


def presence_key(user_id: str) -> str:
    from app.redis_keys import rkey

    return rkey(f"{PRESENCE_KEY_PREFIX}{user_id}")


async def _acquire_lease(redis: Any, *, ttl: int = LEASE_TTL_SECONDS) -> bool:
    if redis is None:
        return False
    try:
        return bool(await redis.set(lease_key(), uuid.uuid4().hex, nx=True, ex=ttl))
    except Exception as exc:  # noqa: BLE001 - 抢不到/出故障都按"本拍不跑"
        logger.debug("takeover: lease acquire failed (%s)", exc)
        return False


async def _release_lease(redis: Any) -> None:
    if redis is None:
        return
    try:
        await redis.delete(lease_key())
    except Exception as exc:  # noqa: BLE001 - 释放失败最多让它多占一个 TTL
        logger.debug("takeover: lease release failed (%s)", exc)




async def begin_segment(redis: Any, *, session_id: str, takeover_id: str) -> bool:
    if redis is None:
        return False
    try:
        await redis.set(
            segment_key(session_id),
            json.dumps({"takeover_id": takeover_id, "started_at": time.time()}),
            ex=SEGMENT_TTL_SECONDS,
        )
        return True
    except Exception as exc:  # noqa: BLE001
        logger.warning("takeover: begin segment failed (session=%s): %s", session_id, exc)
        return False


async def end_segment(redis: Any, *, session_id: str) -> None:
    if redis is None:
        return
    try:
        await redis.delete(segment_key(session_id))
    except Exception as exc:  # noqa: BLE001
        logger.warning("takeover: end segment failed (session=%s): %s", session_id, exc)


async def segment_snapshot(redis: Any, *, session_id: str) -> dict[str, Any] | None:
    if redis is None:
        return None
    try:
        raw = await redis.get(segment_key(session_id))
    except Exception:  # noqa: BLE001
        return None
    if not raw:
        return None
    try:
        data = json.loads(raw)
    except (TypeError, ValueError):
        return {"takeover_id": "", "started_at": 0.0}
    return data if isinstance(data, dict) else None


async def mark_presence(redis: Any, *, user_id: str, now: float | None = None) -> bool:
    if redis is None or not user_id:
        return False
    try:
        await redis.set(
            presence_key(user_id),
            str(now if now is not None else time.time()),
            ex=PRESENCE_TTL_SECONDS,
        )
        return True
    except Exception as exc:  # noqa: BLE001
        logger.debug("takeover: presence write failed (%s)", exc)
        return False


async def read_presence(redis: Any, *, user_id: str) -> float | None:
    if redis is None or not user_id:
        return None
    try:
        raw = await redis.get(presence_key(user_id))
    except Exception:  # noqa: BLE001
        return None
    if not raw:
        return None
    try:
        return float(raw)
    except (TypeError, ValueError):
        return None




def _epoch(value: Any) -> float | None:
    if value is None:
        return None
    if isinstance(value, (int, float)):
        return float(value)
    if isinstance(value, datetime):
        aware = value if value.tzinfo is not None else value.replace(tzinfo=UTC)
        return aware.timestamp()
    return None


def _row_int(row: dict[str, Any], key: str, default: int = 0) -> int:
    try:
        return int(row.get(key) or 0)
    except (TypeError, ValueError):
        return default


def _today(now: float) -> str:
    return datetime.fromtimestamp(now, UTC).date().isoformat()


async def _last_message_at(pool: Any, *, session_id: str) -> float | None:
    if pool is None or not session_id:
        return None
    try:
        row = await pool.fetchrow(
            "SELECT max(created_at) AS last FROM unified_messages WHERE session_id = $1",
            session_id,
        )
    except Exception as exc:  # noqa: BLE001
        logger.debug("takeover: last message lookup failed (%s): %s", session_id, exc)
        return None
    if row is None:
        return None
    return _epoch(row["last"])


async def _has_pending_work(pool: Any, *, tenant_id: int, session_id: str) -> bool:
    from app.agent import taskboard

    try:
        board = await taskboard.load()
        counts = taskboard.summarize(list(board.get("todos") or []))
        if counts.get("pending", 0) > 0 or counts.get("in_progress", 0) > 0:
            return True
    except Exception as exc:  # noqa: BLE001
        logger.debug("takeover: taskboard read failed (%s): %s", session_id, exc)

    try:
        from app.agent import checkpoint

        snap = await checkpoint.load(tenant_id=tenant_id, session_id=session_id)
        if snap:
            if snap.get("pending") or snap.get("replay_pending"):
                return True
            return False
    except Exception as exc:  # noqa: BLE001
        logger.debug("takeover: checkpoint read failed (%s): %s", session_id, exc)

    return False


async def _collect(
    *,
    redis: Any,
    pool: Any,
    row: dict[str, Any],
    now: float,
    idle_minutes: int,
    taskboard_fn: Any = None,
    last_message_fn: Any = None,
) -> l0.Signal:
    session_id = str(row.get("session_id") or "")
    tenant_id = _row_int(row, "tenant_id")
    user_id = str(row.get("user_id") or "")

    has_active_run = True
    if redis is not None:
        try:
            has_active_run = (await redis.get(f"agent:run-lock:{session_id}")) is not None
        except Exception as exc:  # noqa: BLE001
            logger.debug("takeover: lock probe failed (%s): %s", session_id, exc)

    presence_at = await read_presence(redis, user_id=user_id)

    if last_message_fn is None:
        last_message_fn = _last_message_at
    last_message_at = await last_message_fn(pool, session_id=session_id)

    if taskboard_fn is None:
        taskboard_fn = _has_pending_work
    has_pending_work = await taskboard_fn(pool, tenant_id=tenant_id, session_id=session_id)

    used = _row_int(row, "tokens_used_today")
    if str(row.get("budget_day") or "") != _today(now):
        used = 0

    return l0.Signal(
        now=now,
        user_enabled=bool(row.get("user_enabled")),
        session_enabled=bool(row.get("enabled")),
        schedule_kind=str(row.get("schedule_kind") or l0.KIND_INTERVAL),
        once_at=_epoch(row.get("once_at")),
        interval_seconds=_row_int(row, "interval_seconds"),
        last_run_at=_epoch(row.get("last_run_at")),
        cooldown_until=_epoch(row.get("cooldown_until")),
        melt_state=str(row.get("melt_state") or ""),
        consecutive_failures=_row_int(row, "consecutive_failures"),
        tokens_used_today=used,
        daily_token_budget=_row_int(row, "daily_token_budget"),
        has_active_run=has_active_run,
        presence_at=presence_at,
        last_message_at=last_message_at,
        idle_minutes=idle_minutes,
        has_pending_work=has_pending_work,
    )




def _audit(entry: dict[str, Any]) -> None:
    try:
        from app.audit_log import utc_timestamp
        from app.paths import log_dir as resolve_log_dir

        configured = ""
        data_root = ""
        try:
            from app.config import settings

            configured = getattr(settings, "log_dir", "")
            data_root = getattr(settings, "data_dir", "")
        except Exception:  # noqa: BLE001 — 配置不可读则用默认目录
            pass

        log_dir = resolve_log_dir(configured, data_root)

        log_dir.mkdir(parents=True, exist_ok=True)
        payload = {"ts": utc_timestamp(), **entry}
        with (log_dir / AUDIT_FILE).open("a", encoding="utf-8") as handle:
            handle.write(json.dumps(payload, ensure_ascii=False) + "\n")
    except Exception:  # noqa: BLE001 — 审计失败不影响巡检
        logger.warning("takeover audit log write failed", exc_info=True)




class _TokenTally:

    def __init__(self) -> None:
        self.done_input = 0
        self.done_output = 0
        self.done_cached = 0
        self.fallback_input = 0
        self.fallback_output = 0
        self.fallback_cached = 0
        self._by_model: dict[str, list[int]] = {}
        self._turn_model = ""

    @staticmethod
    def _int(value: Any) -> int:
        try:
            return max(int(value or 0), 0)
        except (TypeError, ValueError):
            return 0

    def observe(self, event_type: str, event: Any) -> None:
        model = str(getattr(event, "model", "") or "").strip()
        if model and event_type != "usage":
            self._turn_model = model
        if event_type == "usage":
            inp = self._int(getattr(event, "input_tokens", 0))
            out = self._int(getattr(event, "output_tokens", 0))
            cached = self._int(getattr(event, "cached_tokens", 0))
            self.fallback_input += inp
            self.fallback_output += out
            self.fallback_cached += cached
            if inp or out or cached:
                slot = self._by_model.setdefault(model, [0, 0, 0])
                slot[0] += inp
                slot[1] += out
                slot[2] += cached
        elif event_type == "done":
            self.done_input += self._int(getattr(event, "input_tokens", 0))
            self.done_output += self._int(getattr(event, "output_tokens", 0))
            self.done_cached += self._int(getattr(event, "cached_tokens", 0))

    @property
    def has_done(self) -> bool:
        return bool(self.done_input or self.done_output or self.done_cached)

    def totals(self) -> tuple[int, int]:
        if self.has_done:
            return self.done_input, self.done_output
        return self.fallback_input, self.fallback_output

    def tokens(self) -> int:
        inp, out = self.totals()
        return inp + out

    def entries(self) -> list[dict[str, Any]]:
        inp, out = self.totals()
        cached = self.done_cached if self.has_done else self.fallback_cached
        if not inp and not out and not cached and not self._by_model:
            return []

        def _single() -> list[dict[str, Any]]:
            return [
                {
                    "model": self._turn_model,
                    "input_tokens": inp,
                    "output_tokens": out,
                    "cached_tokens": cached,
                }
            ]

        keys = sorted(self._by_model)
        if not keys:
            return _single()

        sum_in = sum(self._by_model[k][0] for k in keys)
        sum_out = sum(self._by_model[k][1] for k in keys)
        sum_cached = sum(self._by_model[k][2] for k in keys)
        gap_in = inp - sum_in
        gap_out = out - sum_out
        gap_cached = cached - sum_cached
        if gap_in < 0 or gap_out < 0 or gap_cached < 0:
            return _single()

        rows: list[dict[str, Any]] = [
            {
                "model": k,
                "input_tokens": self._by_model[k][0],
                "output_tokens": self._by_model[k][1],
                "cached_tokens": self._by_model[k][2],
            }
            for k in keys
        ]
        if gap_in or gap_out or gap_cached:
            merged = False
            for row in rows:
                if row["model"] == self._turn_model:
                    row["input_tokens"] += gap_in
                    row["output_tokens"] += gap_out
                    row["cached_tokens"] += gap_cached
                    merged = True
                    break
            if not merged:
                rows.append(
                    {
                        "model": self._turn_model,
                        "input_tokens": gap_in,
                        "output_tokens": gap_out,
                        "cached_tokens": gap_cached,
                    }
                )
        return rows


async def _report_usage(
    *,
    session_id: str,
    turn_id: str,
    entries: list[dict[str, Any]],
    provider: str = "",
) -> bool:
    if not session_id or not turn_id or not entries:
        return False
    try:
        from app.config import settings

        addr = (settings.gateway_internal_url or "").strip()
        token = settings.internal_token or ""
    except Exception as exc:  # noqa: BLE001 — 配置不可读就不上报
        logger.debug("usage report: settings unavailable: %s", exc)
        return False
    if not addr:
        logger.debug("usage report skipped: no gateway address configured")
        return False

    payload = {
        "session_id": session_id,
        "turn_id": turn_id,
        "provider": provider,
        "entries": entries,
    }
    try:
        import httpx

        headers = {"X-Internal-Token": token} if token else {}
        async with httpx.AsyncClient(timeout=5.0) as client:
            resp = await client.post(
                addr.rstrip("/") + "/v1/internal/usage-events",
                json=payload,
                headers=headers,
            )
        if resp.status_code >= 400:
            logger.warning(
                "usage report rejected session=%s turn=%s: HTTP %s %s",
                session_id,
                turn_id,
                resp.status_code,
                resp.text[:200],
            )
            return False
        return True
    except Exception as exc:  # noqa: BLE001 — 见 docstring
        logger.warning(
            "usage report failed session=%s turn=%s: %s", session_id, turn_id, exc
        )
        return False


async def _default_runner(row: dict[str, Any]) -> RunOutcome:
    session_id = str(row.get("session_id") or "")
    tenant_id = _row_int(row, "tenant_id")

    from app.agent import checkpoint

    meta = await checkpoint.load_recent_task_meta(
        tenant_id=tenant_id, session_id=session_id
    )
    if not meta:
        return RunOutcome(ok=False, error="no task_meta snapshot; cannot rebuild run context")
    llm_config = meta.get("llm_config")
    if not isinstance(llm_config, dict):
        return RunOutcome(ok=False, error="snapshot has no llm_config")

    configured = l0.safe_tools_mode(row.get("tools_mode"))
    snapshot_mode = str(llm_config.get("tools_mode") or "")
    mode = configured
    if snapshot_mode and snapshot_mode != configured:
        order = {"ask": 0, "auto": 1, "yolo": 2}
        if order.get(l0.safe_tools_mode(snapshot_mode), 1) < order.get(configured, 1):
            mode = l0.safe_tools_mode(snapshot_mode)
    llm_config = {**llm_config, "tools_mode": mode}

    from app.agent.runtime import AgentTask
    from app.main import get_gateway
    from app.tools.context import set_tool_context

    gateway = await get_gateway()
    if gateway is None:
        return RunOutcome(ok=False, error="LLM gateway unavailable")

    from app.agent.event_sink import EventSink
    from app.agent.runtime import AgentRuntime
    from app.main import _session_cache
    from app.memory.service import get_service as get_memory_service

    set_tool_context(
        event_sink=EventSink(session_id=session_id),
        session_id=session_id,
        user_id=str(row.get("user_id") or ""),
        tenant_id=str(tenant_id),
        unattended=True,
        takeover=True,
    )

    task = AgentTask(
        id=f"takeover_{uuid.uuid4().hex[:8]}",
        tenant_id=tenant_id,
        user_id=str(row.get("user_id") or ""),
        session_id=session_id,
        content=TAKEOVER_PROMPT,
        system_prompt=str(meta.get("system_prompt") or ""),
        llm_config=llm_config,
        workbench_context=dict(meta.get("workbench_context") or {}),
        max_turns=int(meta.get("max_turns") or 0) or 5,
        subagent_depth=0,
        run_token=uuid.uuid4().hex,
    )

    runtime = AgentRuntime(
        gateway=gateway,
        session_store=_session_cache,
        memory=get_memory_service(),
        unattended=True,
    )

    tally = _TokenTally()
    progressed = False
    try:
        async for ev in runtime.run(task):
            ev_type = str(getattr(ev, "type", "") or "")
            tally.observe(ev_type, ev)
            if ev_type in ("tool_call", "todo_updated"):
                progressed = True
    except Exception as exc:  # noqa: BLE001 - 单次 run 失败不能打散循环
        await _report_usage(
            session_id=session_id,
            turn_id=task.id,
            entries=tally.entries(),
        )
        return RunOutcome(ok=False, tokens=tally.tokens(), error=str(exc)[:300])
    finally:
        try:
            set_tool_context(unattended=False, takeover=False)
        except Exception:  # noqa: BLE001
            pass

    await _report_usage(
        session_id=session_id,
        turn_id=task.id,
        entries=tally.entries(),
    )

    return RunOutcome(ok=True, tokens=tally.tokens(), progressed=progressed)


async def _record(pool: Any, *, row: dict[str, Any], decision: l0.Decision, outcome: RunOutcome | None, now: float) -> None:
    if pool is None:
        return
    takeover_id = str(row.get("id") or "")
    if not takeover_id:
        return

    failures = _row_int(row, "consecutive_failures")
    used = _row_int(row, "tokens_used_today")
    if str(row.get("budget_day") or "") != _today(now):
        used = 0
    budget = _row_int(row, "daily_token_budget")

    verdict = decision.reason.value if decision.reason else "ran"
    last_run_at = _epoch(row.get("last_run_at"))

    if outcome is not None:
        used += outcome.tokens
        if outcome.ok:
            failures = 0
            last_run_at = now
            verdict = "ran" if outcome.progressed else "idle_run"
        else:
            failures += 1
            verdict = "failed"
    elif not decision.benign:
        failures += 1

    melt = l0.should_melt(
        consecutive_failures=failures, tokens_used_today=used, daily_token_budget=budget
    )

    enabled = bool(row.get("enabled"))
    if outcome is not None and str(row.get("schedule_kind")) == l0.KIND_ONCE:
        enabled = False

    try:
        await pool.execute(
            """
            UPDATE superagent_takeovers
               SET enabled = $2,
                   tokens_used_today = $3,
                   budget_day = $4,
                   last_run_at = COALESCE($5, last_run_at),
                   last_verdict = $6,
                   last_reason = $7,
                   consecutive_failures = $8,
                   melt_state = $9,
                   updated_at = now()
             WHERE id = $1
            """,
            takeover_id,
            enabled,
            used,
            _today(now),
            datetime.fromtimestamp(last_run_at, UTC).replace(tzinfo=None)
            if last_run_at
            else None,
            verdict,
            decision.detail,
            failures,
            melt,
        )
    except Exception as exc:  # noqa: BLE001 - 记账失败是旁路
        logger.warning("takeover: record failed (id=%s): %s", takeover_id, exc)




async def tick(
    *,
    redis: Any,
    pool: Any = None,
    enabled: bool = False,
    now: float | None = None,
    rows: list[dict[str, Any]] | None = None,
    idle_minutes: int = 10,
    runner: Any = None,
    taskboard_fn: Any = None,
    last_message_fn: Any = None,
    record: bool = True,
) -> TickResult:
    if not enabled:
        return TickResult(skipped_global="disabled")

    if not await _acquire_lease(redis):
        return TickResult(skipped_global="lease_busy")

    started_at = now if now is not None else time.time()
    result = TickResult()
    try:
        if rows is None:
            rows = await _load_rows(pool)
        result.considered = len(rows)

        if runner is None:
            runner = _default_runner

        for row in rows:
            try:
                await _tick_one(
                    redis=redis,
                    pool=pool,
                    row=row,
                    now=started_at,
                    idle_minutes=idle_minutes,
                    runner=runner,
                    taskboard_fn=taskboard_fn,
                    last_message_fn=last_message_fn,
                    do_record=record,
                    result=result,
                )
            except Exception as exc:  # noqa: BLE001 - 单行异常不打断整轮
                result.failed += 1
                logger.warning(
                    "takeover: row failed (id=%s): %s", row.get("id"), str(exc)[:200]
                )
        return result
    finally:
        await _release_lease(redis)


async def _tick_one(
    *,
    redis: Any,
    pool: Any,
    row: dict[str, Any],
    now: float,
    idle_minutes: int,
    runner: Any,
    taskboard_fn: Any,
    last_message_fn: Any,
    do_record: bool,
    result: TickResult,
) -> None:
    signal = await _collect(
        redis=redis,
        pool=pool,
        row=row,
        now=now,
        idle_minutes=idle_minutes,
        taskboard_fn=taskboard_fn,
        last_message_fn=last_message_fn,
    )
    decision = l0.decide(signal)

    if not decision.run:
        result.skip(str(decision.reason))
        _audit(
            {
                "action": "skip",
                "takeover_id": str(row.get("id") or ""),
                "session_id": str(row.get("session_id") or ""),
                "user_id": str(row.get("user_id") or ""),
                "reason": str(decision.reason),
                "detail": decision.detail,
            }
        )
        if do_record:
            await _record(pool, row=row, decision=decision, outcome=None, now=now)
        return

    session_id = str(row.get("session_id") or "")
    takeover_id = str(row.get("id") or "")

    await begin_segment(redis, session_id=session_id, takeover_id=takeover_id)
    outcome: RunOutcome | None = None
    try:
        outcome = await runner(row)
        result.started += 1
    finally:
        await end_segment(redis, session_id=session_id)

    _audit(
        {
            "action": "run",
            "takeover_id": takeover_id,
            "session_id": session_id,
            "user_id": str(row.get("user_id") or ""),
            "ok": bool(outcome and outcome.ok),
            "tokens": int(outcome.tokens) if outcome else 0,
            "progressed": bool(outcome and outcome.progressed),
            "error": (outcome.error if outcome else "")[:300],
        }
    )
    if do_record:
        await _record(pool, row=row, decision=decision, outcome=outcome, now=now)


async def _load_rows(pool: Any) -> list[dict[str, Any]]:
    if pool is None:
        return []
    try:
        records = await pool.fetch(
            """
            SELECT t.id::text              AS id,
                   t.tenant_id             AS tenant_id,
                   t.user_id               AS user_id,
                   t.session_id            AS session_id,
                   t.enabled               AS enabled,
                   t.schedule_kind         AS schedule_kind,
                   t.once_at               AS once_at,
                   t.interval_seconds      AS interval_seconds,
                   t.tools_mode            AS tools_mode,
                   t.daily_token_budget    AS daily_token_budget,
                   t.tokens_used_today     AS tokens_used_today,
                   t.budget_day            AS budget_day,
                   t.last_run_at           AS last_run_at,
                   t.cooldown_until        AS cooldown_until,
                   t.melt_state            AS melt_state,
                   t.consecutive_failures  AS consecutive_failures,
                   COALESCE(s.enabled, false)      AS user_enabled,
                   COALESCE(s.idle_minutes, 10)    AS idle_minutes
              FROM superagent_takeovers t
              LEFT JOIN superagent_settings s
                     ON s.tenant_id = t.tenant_id AND s.user_id = t.user_id
             WHERE t.enabled = true
             ORDER BY t.tenant_id, t.user_id, t.created_at
            """
        )
    except Exception as exc:  # noqa: BLE001 - 表没建（未迁移）/DB 抖动都按"无配置"
        logger.warning("takeover: load rows failed: %s", str(exc)[:200])
        return []
    return [dict(r) for r in (records or [])]


def _setting(name: str, default: Any) -> Any:
    try:
        from app.config import settings

        return getattr(settings, name, default)
    except Exception:  # noqa: BLE001
        return default


async def takeover_loop(redis: Any, *, should_stop: Any = None) -> None:
    interval = int(_setting("superagent_takeover_tick_seconds", 60) or 60)
    interval = max(30, interval)
    logger.info("superagent takeover loop started (every %ss)", interval)
    while True:
        try:
            await _wait(interval)
            if should_stop is not None and should_stop():
                return
            if not bool(_setting("superagent_takeover_enabled", False)):
                continue
            pool = None
            try:
                from app.db import get_pool

                pool = get_pool()
            except Exception as exc:  # noqa: BLE001 - 没有 PG 就没有配置行
                logger.debug("takeover: db unavailable (%s)", exc)
            result = await tick(redis=redis, pool=pool, enabled=True)
            if result.started or result.failed:
                logger.info(
                    "superagent takeover tick: considered=%s started=%s failed=%s skipped=%s",
                    result.considered,
                    result.started,
                    result.failed,
                    result.skipped,
                )
        except Exception as exc:  # noqa: BLE001 - 接管自己不能把循环搞死
            logger.warning("superagent takeover tick failed: %s", str(exc)[:200])


async def _wait(seconds: float) -> None:
    import asyncio

    await asyncio.sleep(max(1.0, float(seconds)))
