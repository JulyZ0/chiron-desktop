from __future__ import annotations

import asyncio
import logging
import random
import uuid
from dataclasses import dataclass, field
from typing import TYPE_CHECKING, Any, cast

from app.agent import tool_outcome
from app.tools.context import to_tenant_int

if TYPE_CHECKING:
    from app.agent.checkpoint import RunCheckpoint

logger = logging.getLogger(__name__)

RECONCILE_INTERVAL_SECONDS = 60.0
RECONCILE_BATCH_LIMIT = 20
STALE_AFTER_SECONDS = 6 * 60

UNKNOWN_RESULT = tool_outcome.with_tag(
    "本次调用已开始、但结果未知（进程中断）。你可能已经产生了副作用，因此**没有**自动重放。"
    "如确需执行，请重新发起调用。",
    tool_outcome.OUTCOME_UNKNOWN,
)

NOT_STARTED_RESULT = tool_outcome.with_tag(
    "本次调用**没有开始执行**（进程中断发生在派发之前），没有产生任何副作用。"
    "如需继续，请重新发起调用。",
    tool_outcome.OUTCOME_NOT_STARTED,
)


@dataclass
class ResumeState:

    messages: list[dict[str, Any]] = field(default_factory=list)
    turn_index: int = 0
    tool_steps: int = 0
    input_tokens: int = 0
    output_tokens: int = 0
    cached_tokens: int = 0
    wall_seconds: int = 0
    turn_ids: tuple[str, ...] = ()
    turn_ids_truncated: bool = False
    done_tools: tuple[str, ...] = ()
    replay_pending: tuple[str, ...] = ()
    window: str = ""
    reason: str = ""


async def load_resume_state(
    *, tenant_id: int, session_id: str, run_token: str = ""
) -> ResumeState | None:
    if not session_id:
        return None

    from app.agent import checkpoint as ckpt

    snapshot = await ckpt.load(tenant_id=tenant_id, session_id=session_id)
    awaiting_token = ""
    awaiting_generation = 0
    if snapshot is None and run_token:
        found = await ckpt.load_awaiting(tenant_id=tenant_id, session_id=session_id)
        if found:
            snapshot = found["checkpoint"]
            awaiting_token = str(found["run_token"] or "")
            awaiting_generation = int(found.get("generation") or 0)
    if not snapshot:
        return None

    window = ckpt.resume_window(snapshot)
    if window == "abandoned":
        if awaiting_token:
            await ckpt.release_awaiting(
                tenant_id=tenant_id, session_id=session_id, run_token=awaiting_token,
                generation=awaiting_generation,
            )
        else:
            await ckpt.mark(
                tenant_id=tenant_id, session_id=session_id, status=ckpt.STATUS_ABANDONED
            )
        logger.warning(
            "checkpoint window exceeded (session=%s) — marked abandoned; "
            "the user can retry the whole turn",
            session_id,
        )
        return None

    messages = [m for m in (snapshot.get("messages") or []) if isinstance(m, dict)]
    if not messages:
        if awaiting_token:
            await ckpt.release_awaiting(
                tenant_id=tenant_id, session_id=session_id, run_token=awaiting_token,
                generation=awaiting_generation,
            )
        logger.warning("checkpoint for session=%s is unusable (empty) — falling back", session_id)
        return None

    if awaiting_token:
        if not await ckpt.claim_awaiting(
            tenant_id=tenant_id, session_id=session_id, new_run_token=run_token,
            expected_run_token=awaiting_token, expected_generation=awaiting_generation,
        ):
            logger.info(
                "awaiting checkpoint not claimed (session=%s) — another run took it over",
                session_id,
            )
            return None

    done = tuple(str(item) for item in (snapshot.get("done_tools") or []))
    pending_rows = await ckpt.pending_tool_calls(session_id=session_id)
    pending = tuple(
        str(row.get("id") or "")
        for row in pending_rows
        if row.get("id") and str(row.get("id")) not in done
    )

    usage = snapshot.get("usage")
    usage_map = usage if isinstance(usage, dict) else {}
    raw_turn_ids = snapshot.get("turn_ids")
    turn_ids = tuple(
        str(item)
        for item in (raw_turn_ids if isinstance(raw_turn_ids, list) else [])
        if str(item or "").strip()
    )

    return ResumeState(
        messages=messages,
        turn_index=int(snapshot.get("turn_index") or 0),
        tool_steps=_usage_int(usage_map, "tool_steps"),
        input_tokens=_usage_int(usage_map, "input_tokens"),
        output_tokens=_usage_int(usage_map, "output_tokens"),
        cached_tokens=_usage_int(usage_map, "cached_tokens"),
        wall_seconds=_usage_int(usage_map, "wall_seconds"),
        turn_ids=turn_ids,
        turn_ids_truncated=bool(snapshot.get("turn_ids_truncated")),
        done_tools=done,
        replay_pending=tuple(item for item in pending if item),
        window=window,
    )


def _usage_int(usage_map: dict[str, Any], key: str) -> int:
    try:
        return max(0, int(usage_map.get(key) or 0))
    except (TypeError, ValueError):
        return 0


def merge_user_message(
    messages: list[dict[str, Any]], content: str
) -> list[dict[str, Any]]:
    text = (content or "").strip()
    if not text:
        return messages
    for msg in reversed(messages[-3:]):
        if msg.get("role") == "user" and str(msg.get("content", "")).strip() == text:
            return messages
    return [*messages, {"role": "user", "content": content}]


def with_replay_pending(
    messages: list[dict[str, Any]],
    pending_ids: tuple[str, ...],
    *,
    all_call_ids: tuple[str, ...] = (),
) -> list[dict[str, Any]]:
    wanted = [pid for pid in pending_ids if pid]
    have = {
        str(msg.get("tool_call_id") or "")
        for msg in messages
        if msg.get("role") == "tool"
    }
    missing = [pid for pid in wanted if pid not in have]
    started = set(wanted)
    never_started = [
        pid for pid in (all_call_ids or ()) if pid and pid not in started and pid not in have
    ]
    if not missing and not never_started:
        return messages
    out = list(messages)
    for pid in missing:
        out.append({"role": "tool", "tool_call_id": pid, "content": UNKNOWN_RESULT})
    for pid in never_started:
        out.append({"role": "tool", "tool_call_id": pid, "content": NOT_STARTED_RESULT})
    return out




def _metrics() -> Any:
    try:
        from app.observability import metrics

        return metrics
    except Exception:  # noqa: BLE001 — 指标不可用不该影响接管
        return None


def _count(outcome: str) -> None:
    metrics = _metrics()
    if metrics is None:
        return
    try:
        metrics.RUN_RECONCILE_TOTAL.labels(outcome=outcome).inc()
    except Exception:  # noqa: BLE001
        pass


def _parse_snapshot(raw: Any) -> dict[str, Any] | None:
    if not raw:
        return None
    if isinstance(raw, dict):
        parsed: Any = dict(raw)
    else:
        try:
            import json as _json

            parsed = _json.loads(raw)
        except (TypeError, ValueError):
            return None
        if not isinstance(parsed, dict):
            return None

    from app.agent import checkpoint as ckpt

    supported = ckpt.SNAPSHOT_SCHEMA_VERSION
    version = parsed.get("schema_version")
    version = supported if version is None else version
    if not isinstance(version, int) or version > supported:
        logger.warning(
            "reconciler: 拒绝未知快照 schema 版本 %r（本引擎支持到 %d）—— 放弃续跑，不触碰该快照",
            version,
            supported,
        )
        return None
    return cast("dict[str, Any]", parsed)


async def _lock_is_held(session_id: str) -> bool:
    try:
        from app.redis_client import get_redis

        redis = await get_redis()
        if redis is None:
            return True
        raw = await redis.get(f"agent:run-lock:{session_id}")
        return raw is not None
    except Exception as exc:  # noqa: BLE001
        logger.warning("reconciler: lock check failed (session=%s): %s", session_id, exc)
        return True


def rebuild_task(
    *,
    tenant_id: int,
    session_id: str,
    snapshot: dict[str, Any],
    run_token: str,
) -> Any | None:
    from app.agent.runtime import AgentTask

    meta = snapshot.get("task_meta")
    if not isinstance(meta, dict) or not meta:
        return None
    llm_config = meta.get("llm_config")
    if not isinstance(llm_config, dict):
        return None

    return AgentTask(
        id=f"resume_{uuid.uuid4().hex[:8]}",
        tenant_id=tenant_id,
        user_id=str(meta.get("user_id") or ""),
        session_id=session_id,
        content="",
        system_prompt=str(meta.get("system_prompt") or ""),
        llm_config=dict(llm_config),
        workbench_context=dict(meta.get("workbench_context") or {}),
        max_turns=int(meta.get("max_turns") or 0) or 5,
        subagent_depth=int(meta.get("subagent_depth") or 0),
        run_token=run_token,
    )


def _auto_resume_enabled() -> bool:
    try:
        from app.config import settings

        return bool(getattr(settings, "run_auto_resume_enabled", True))
    except Exception:  # noqa: BLE001
        return False


async def sweep_once(
    *, limit: int = RECONCILE_BATCH_LIMIT, runner: Any | None = None
) -> dict[str, int]:
    from app.agent import checkpoint as ckpt

    stats = {
        "scanned": 0,
        "resumed": 0,
        "revived": 0,
        "abandoned": 0,
        "skipped_alive": 0,
        "contended": 0,
        "released": 0,
        "failed": 0,
        "pending_expired": 0,
        "awaiting_abandoned": 0,
    }

    try:
        from app.agent import interactions as pending_interactions

        stats["pending_expired"] = await pending_interactions.expire_stale()
    except Exception as exc:  # noqa: BLE001 — 回收失败不影响 run 巡检
        logger.warning("reconciler: 介入现场过期回收失败: %s", exc)

    try:
        stats["awaiting_abandoned"] = await ckpt.abandon_stale_awaiting()
    except Exception as exc:  # noqa: BLE001 — 同上，不影响 run 巡检
        logger.warning("reconciler: 挂起现场收口失败: %s", exc)

    pool = ckpt._pool()  # noqa: SLF001 — 与 checkpoint 同一池来源（同模块族）
    if pool is None:
        return stats

    try:
        rows = await pool.fetch(
            """
            SELECT session_id, tenant_id, status, checkpoint, run_token,
                   COALESCE((checkpoint->>'generation')::int, 0) AS generation
              FROM agent_runs
             WHERE status IN ('running', 'checkpointed', 'resuming')
               -- G20：子会话（sub:<父>:<run>）**不归巡检续跑**。
               -- 子 Agent 现在有自己的 run 行，但它的生命周期由父 run 负责：父侧收尾后
               -- 这行只是历史残留。若在这里被接管，就会在没有父上下文、没有父预算的
               -- 情况下带着写权限继续动工作区 —— 那是幽灵运行，比"不续跑"危险得多。
               AND session_id NOT LIKE 'sub:%'
               AND COALESCE(checkpoint_at, updated_at, created_at)
                   < now() - make_interval(secs => $1::int)
             ORDER BY COALESCE(checkpoint_at, updated_at, created_at) ASC
             LIMIT $2
            """,
            int(STALE_AFTER_SECONDS),
            max(1, int(limit)),
        )
    except Exception as exc:  # noqa: BLE001
        logger.warning("reconciler: scan failed: %s", exc)
        return stats

    for row in rows or []:
        stats["scanned"] += 1
        session_id = str(row["session_id"] or "")
        tenant_id = to_tenant_int(row["tenant_id"])
        if not session_id:
            continue
        scanned_token = str(row["run_token"] or "")
        scanned_generation = int(row.get("generation") or 0)
        if str(row["status"]) == ckpt.STATUS_RESUMING:
            marked = await ckpt.mark(
                tenant_id=tenant_id,
                session_id=session_id,
                status=ckpt.STATUS_ABANDONED,
                run_token=scanned_token,
                generation=scanned_generation,
            )
            if marked:
                stats["abandoned"] += 1
                _count("abandoned")
            logger.warning(
                "reconciler: session=%s 停在 resuming（交接进程已死）→ abandoned", session_id
            )
            continue
        try:
            if await _lock_is_held(session_id):
                stats["skipped_alive"] += 1
                _count("skipped_alive")
                continue

            parsed = _parse_snapshot(row["checkpoint"])
            window = ckpt.resume_window(cast("RunCheckpoint", parsed)) if parsed else "abandoned"

            if window == "abandoned":
                marked = await ckpt.mark(
                    tenant_id=tenant_id,
                    session_id=session_id,
                    status=ckpt.STATUS_ABANDONED,
                    run_token=scanned_token,
                    generation=scanned_generation,
                )
                if marked:
                    stats["abandoned"] += 1
                    _count("abandoned")
                logger.warning(
                    "reconciler: session=%s 快照已超冷窗口 → abandoned（可见）", session_id
                )
                continue

            if window == "hot" and runner is not None and _auto_resume_enabled() and parsed:
                new_token = uuid.uuid4().hex
                claimed = await ckpt.claim(
                    tenant_id=tenant_id,
                    session_id=session_id,
                    expected_run_token=scanned_token,
                    expected_generation=scanned_generation,
                    new_run_token=new_token,
                )
                if claimed:
                    task = rebuild_task(
                        tenant_id=tenant_id,
                        session_id=session_id,
                        snapshot=parsed,
                        run_token=new_token,
                    )
                    if task is not None:
                        logger.info(
                            "reconciler: session=%s 接管并续跑（hot window, turn=%s）",
                            session_id,
                            parsed.get("turn_index"),
                        )
                        landed = False
                        try:
                            await runner(task)
                            landed = True
                        except Exception as exc:  # noqa: BLE001 — 单个续跑失败不影响其余行
                            stats["failed"] += 1
                            _count("failed")
                            logger.warning("reconciler: session=%s 续跑抛错: %s", session_id, exc)
                        released = await ckpt.mark(
                            tenant_id=tenant_id,
                            session_id=session_id,
                            status=ckpt.STATUS_CHECKPOINTED,
                            run_token=new_token,
                            generation=scanned_generation + 1,
                        )
                        if released:
                            stats["released"] += 1
                            _count("released")
                            logger.warning(
                                "reconciler: session=%s 续跑未落地 → 退回 checkpointed（下轮可重试）",
                                session_id,
                            )
                        elif landed:
                            stats["resumed"] += 1
                            _count("resumed")
                        continue
                    logger.warning(
                        "reconciler: session=%s 快照缺 task_meta，无法自动续跑 → 标记可续跑",
                        session_id,
                    )
                    released = await ckpt.mark(
                        tenant_id=tenant_id,
                        session_id=session_id,
                        status=ckpt.STATUS_CHECKPOINTED,
                        run_token=new_token,
                        generation=scanned_generation + 1,
                    )
                    if released:
                        stats["revived"] += 1
                        _count("revived")
                    continue
                stats["contended"] += 1
                _count("contended")
                continue

            if str(row["status"]) == ckpt.STATUS_RUNNING and parsed is not None:
                marked = await ckpt.mark(
                    tenant_id=tenant_id,
                    session_id=session_id,
                    status=ckpt.STATUS_CHECKPOINTED,
                    run_token=scanned_token,
                    generation=scanned_generation,
                )
                if marked:
                    stats["revived"] += 1
                    _count("revived")
                continue
            if str(row["status"]) == ckpt.STATUS_CHECKPOINTED:
                stats["revived"] += 1
                _count("revived")
            logger.info(
                "reconciler: session=%s 旧主已不在 → 标记为可续跑（等用户重试）", session_id
            )
        except Exception as exc:  # noqa: BLE001 — 单行失败不影响其余
            stats["failed"] += 1
            logger.warning("reconciler: session=%s failed: %s", session_id, exc)

    if stats["scanned"]:
        logger.info("reconciler sweep: %s", stats)
    return stats


async def start_reconciler(
    *, interval: float = RECONCILE_INTERVAL_SECONDS, runner: Any | None = None
) -> asyncio.Task[None] | None:
    from app.config import settings

    if not getattr(settings, "run_reconciler_enabled", True):
        logger.info("run reconciler disabled by settings")
        return None

    async def _loop() -> None:
        await asyncio.sleep(random.uniform(0, min(interval, 10.0)) if interval > 0 else 0)
        while True:
            try:
                await sweep_once(runner=runner)
            except asyncio.CancelledError:
                raise
            except Exception as exc:  # noqa: BLE001 — 巡检失败不该杀死任务
                logger.warning("reconciler sweep failed: %s", exc)
            if interval <= 0:
                return
            await asyncio.sleep(interval + random.uniform(0, interval * 0.1))

    task = asyncio.create_task(_loop(), name="run-reconciler")
    logger.info(
        "run reconciler started (interval=%ss, auto_resume=%s)", interval, runner is not None
    )
    return task
