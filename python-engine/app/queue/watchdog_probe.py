from __future__ import annotations

import logging
from dataclasses import dataclass
from typing import Any

from app.agent.watchdog import Sample, digest

logger = logging.getLogger(__name__)

SAMPLE_WINDOW = 20

MAX_TURNS = 50


@dataclass(frozen=True)
class TurnSample:

    sample: Sample
    tenant_id: int = 0
    user_id: str = ""
    session_id: str = ""


async def collect(limit: int = MAX_TURNS) -> list[TurnSample]:
    if limit <= 0:
        return []
    try:
        from app.db import get_pool

        pool = get_pool()
    except Exception as exc:  # noqa: BLE001 - 未初始化/配置缺失都按"没有可看的回合"
        logger.debug("watchdog probe: db unavailable (%s)", exc)
        return []

    try:
        rows = await pool.fetch(
            """
            SELECT t.id, t.session_id, t.status, t.user_id, s.tenant_id
            FROM turns t
            JOIN sessions s ON s.id = t.session_id
            WHERE t.status = 'running' AND t.session_id IS NOT NULL
            ORDER BY t.started_at DESC NULLS LAST
            LIMIT $1
            """,
            limit,
        )
    except Exception as exc:  # noqa: BLE001 - 迁移未执行/表不存在时同样只是"看不了"
        logger.warning("watchdog probe: turn scan failed: %s", str(exc)[:200])
        return []

    out: list[TurnSample] = []
    for row in rows or []:
        turn_id = str(row["id"] or "")
        session_id = str(row["session_id"] or "")
        if not turn_id or not session_id:
            continue
        try:
            sample = await _sample_turn(
                pool,
                turn_id=turn_id,
                session_id=session_id,
                turn_status=str(row["status"] or ""),
            )
        except Exception as exc:  # noqa: BLE001 - 单个回合读失败不该拖垮整次采集
            logger.debug("watchdog probe: turn %s skipped: %s", turn_id, str(exc)[:160])
            continue
        out.append(
            TurnSample(
                sample=sample,
                tenant_id=_as_int(row["tenant_id"]),
                user_id=str(row["user_id"] or ""),
                session_id=session_id,
            )
        )
    return out


async def _sample_turn(
    pool: Any, *, turn_id: str, session_id: str, turn_status: str
) -> Sample:
    msgs = await pool.fetch(
        """
        SELECT role, content
        FROM messages
        WHERE turn_id = $1 AND session_id = $2
        ORDER BY seq DESC NULLS LAST
        LIMIT $3
        """,
        turn_id,
        session_id,
        SAMPLE_WINDOW,
    )
    calls = await pool.fetch(
        """
        SELECT tool_name, COALESCE(input::text, '') AS args
        FROM tool_calls
        WHERE turn_id = $1 AND session_id = $2
        ORDER BY created_at DESC NULLS LAST
        LIMIT $3
        """,
        turn_id,
        session_id,
        SAMPLE_WINDOW,
    )

    ordered = list(reversed(list(msgs or [])))
    return Sample(
        turn_id=turn_id,
        turn_status=turn_status,
        content_digest=digest(
            f"{row['role']}\x1f{row['content']}" for row in ordered
        )
        if ordered
        else "",
        tool_digest=digest(
            f"{row['tool_name']}\x1f{row['args']}" for row in (calls or [])
        ),
        message_count=len(ordered),
    )


def _as_int(value: Any) -> int:
    try:
        return int(value)
    except (TypeError, ValueError):
        return 0
