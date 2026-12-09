from __future__ import annotations

import logging
from dataclasses import dataclass, field
from typing import Any

from app.memory.layers import SummaryEntry
from app.tools.context import to_tenant_int

logger = logging.getLogger(__name__)

DEFAULT_LIMIT = 200


@dataclass
class BackfillResult:

    considered: int = 0
    filled: int = 0
    failed: int = 0
    dry_run: bool = True
    errors: list[str] = field(default_factory=list)


async def backfill_summary_vectors(
    *,
    pool: Any,
    embedder: Any,
    limit: int = DEFAULT_LIMIT,
    dry_run: bool = True,
) -> BackfillResult:
    result = BackfillResult(dry_run=dry_run)
    rows = await pool.fetch(
        """
        SELECT id, tenant_id, user_id, session_id, content, topics
          FROM memory_summaries
         WHERE embedding IS NULL
         ORDER BY created_at ASC
         LIMIT $1
        """,
        int(limit),
    )
    result.considered = len(rows)
    if dry_run or not rows:
        return result

    from app.memory.vector_backend import active_embedding_model

    for row in rows:
        entry = SummaryEntry(
            id=str(row["id"]),
            tenant_id=to_tenant_int(row["tenant_id"]),
            user_id=str(row["user_id"]),
            session_id=str(row["session_id"] or ""),
            content=str(row["content"] or ""),
            topics=_topics_of(row["topics"]),
        )
        try:
            vector = await embedder(entry.embed_text)
        except Exception as exc:  # noqa: BLE001 — 嵌入失败按这条失败处理，继续下一条
            result.failed += 1
            result.errors.append(f"embed {entry.id}: {exc}")
            continue
        if not vector:
            result.failed += 1
            result.errors.append(f"embed {entry.id}: empty vector")
            continue
        try:
            await pool.execute(
                """
                UPDATE memory_summaries
                   SET embedding = $1, embedding_model = $2, embedding_dim = $3
                 WHERE id = $4 AND embedding IS NULL
                """,
                list(vector),
                active_embedding_model(),
                len(vector),
                entry.id,
            )
            result.filled += 1
        except Exception as exc:  # noqa: BLE001
            result.failed += 1
            result.errors.append(f"update {entry.id}: {exc}")

    if result.failed:
        logger.warning(
            "summary vector backfill: %d filled, %d failed（前 3 条：%s）",
            result.filled,
            result.failed,
            "; ".join(result.errors[:3]),
        )
    return result


def _topics_of(raw: Any) -> list[str]:
    if raw is None:
        return []
    if isinstance(raw, list):
        return [str(t) for t in raw]
    if isinstance(raw, str):
        import json

        try:
            parsed = json.loads(raw)
        except (TypeError, ValueError):
            return []
        return [str(t) for t in parsed] if isinstance(parsed, list) else []
    return []
