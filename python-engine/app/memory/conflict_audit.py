from __future__ import annotations

import json
import logging
import uuid
from datetime import UTC, datetime
from typing import Any, Protocol, runtime_checkable

logger = logging.getLogger(__name__)

EVENT_DETECTED = "detected"
EVENT_RESOLVED = "resolved"
EVENT_DISMISSED = "dismissed"

RESOURCE_TYPE = "memory_conflict"


@runtime_checkable
class ConflictAuditor(Protocol):

    async def record(self, event: str, conflict: dict[str, Any]) -> None: ...


class NullConflictAuditor:

    async def record(self, event: str, conflict: dict[str, Any]) -> None:
        return None


class PgConflictAuditor:

    def __init__(self, pool: Any, *, clock: Any = None):
        self._pool = pool
        self._clock = clock or _utcnow_naive

    async def record(self, event: str, conflict: dict[str, Any]) -> None:
        try:
            await self._pool.execute(
                """
                INSERT INTO audit_logs
                    (id, tenant_id, user_id, action, resource_type,
                     resource_id, details, created_at)
                VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
                """,
                str(uuid.uuid4()),
                conflict.get("tenant_id"),
                conflict.get("user_id"),
                f"memory.conflict.{event}",
                RESOURCE_TYPE,
                conflict.get("conflict_id"),
                json.dumps(conflict, ensure_ascii=False, default=str),
                self._clock(),
            )
        except Exception as e:  # noqa: BLE001
            logger.warning(
                "Failed to audit memory conflict %s (%s): %s",
                conflict.get("conflict_id"),
                event,
                e,
            )


def _utcnow_naive() -> datetime:
    return datetime.now(UTC).replace(tzinfo=None)
