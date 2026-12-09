from __future__ import annotations

import logging
from typing import Any

from fastapi import APIRouter, HTTPException
from pydantic import BaseModel, Field

from app.context.branch_condense import DEFAULT_KEEP_TAIL, condense_messages
from app.db import get_pool

logger = logging.getLogger(__name__)
router = APIRouter(tags=["context"])

MAX_SOURCE_MESSAGES = 400

SOURCE_HEAD_SQL = """
SELECT role, content
  FROM (SELECT role, content, created_at, id
          FROM messages
         WHERE session_id = $1::varchar
         ORDER BY created_at, id
         LIMIT LEAST($3, $2) OFFSET GREATEST($2 - $3, 0)) g
 ORDER BY created_at DESC, id DESC
"""

SOURCE_FUTURE_SQL = """
SELECT role, content
  FROM messages
 WHERE session_id = $1::varchar
 ORDER BY created_at, id
 OFFSET $2
 LIMIT $3
"""


class CondenseRequest(BaseModel):
    session_id: str = Field(..., min_length=1, description="源会话：读它的历史来压缩")
    from_index: int = Field(..., gt=0, description="分叉点：保留到源会话的第几条消息（含）")
    keep_tail: int = Field(
        DEFAULT_KEEP_TAIL, ge=0, description="最近多少条留原文（它们不进压缩区）"
    )
    include_future: bool = Field(
        False, description="是否把被裁掉的后段也压成一句'后续走向'（默认否）"
    )
    target_session_id: str = Field(
        "", description="摘要将写往的会话（仅用于日志与追溯，本端点不写库）"
    )


@router.post("/v1/context/condense")
async def condense_context(body: CondenseRequest) -> dict[str, Any]:
    try:
        pool = get_pool()
    except RuntimeError as exc:
        logger.error("condense unavailable, db not initialized: %s", exc)
        raise HTTPException(status_code=503, detail="database unavailable") from exc

    try:
        head_rows = await pool.fetch(
            SOURCE_HEAD_SQL, body.session_id, body.from_index, MAX_SOURCE_MESSAGES
        )
    except Exception as exc:  # noqa: BLE001 - 查询失败（含非法 id）都按 400 处理
        logger.warning("condense source query failed: session=%s error=%s", body.session_id, exc)
        raise HTTPException(status_code=400, detail="cannot read source session") from exc

    source = [dict(row) for row in reversed(head_rows)]

    future: list[dict[str, Any]] = []
    if body.include_future:
        try:
            future_rows = await pool.fetch(
                SOURCE_FUTURE_SQL, body.session_id, body.from_index, MAX_SOURCE_MESSAGES
            )
            future = [dict(row) for row in future_rows]
        except Exception as exc:  # noqa: BLE001 - 后段只是锦上添花，读不到就退回纯前段摘要
            logger.warning(
                "condense future query failed: session=%s error=%s", body.session_id, exc
            )

    gateway = None
    try:
        from app.main import get_gateway

        gateway = await get_gateway()
    except Exception as exc:  # noqa: BLE001 - 拿不到 gateway 就走提取式降级，不失败
        logger.warning("condense: gateway unavailable, will degrade: %s", exc)

    result = await condense_messages(
        messages=source,
        gateway=gateway,
        keep_tail=body.keep_tail,
        include_future=body.include_future,
        future_messages=future,
    )
    logger.info(
        "condense done: src=%s target=%s from_index=%s keep_tail=%s condensed=%s degraded=%s chars=%d",
        body.session_id,
        body.target_session_id,
        body.from_index,
        body.keep_tail,
        result.condensed,
        result.degraded,
        len(result.summary),
    )
    return {
        "summary": result.summary,
        "condensed": result.condensed,
        "degraded": result.degraded,
        "reason": result.reason,
        "source_messages": result.source_messages,
        "usage": result.usage,
    }
