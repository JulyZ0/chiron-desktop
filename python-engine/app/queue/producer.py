from __future__ import annotations

import json
import logging
import time
import uuid
from typing import Any

import redis.asyncio as aioredis

from app.observability.logging import trace_id_var
from app.queue.streams import append_task, queue_for_task
from app.redis_keys import rkey

logger = logging.getLogger(__name__)

TASK_STREAM = rkey("engine:tasks")
DLQ_STREAM = rkey("engine:tasks:dlq")

TASK_STREAM_MAXLEN = 100000
DLQ_STREAM_MAXLEN = 10000

DEFAULT_DEADLINE_SECONDS = {
    "kb_index": 6 * 3600,
    "memory_save": 900,
    "tool_job": 3600,
    "agent_followup": 1800,
}
DEFAULT_DEADLINE_SECONDS_FALLBACK = 3600


class QueueProducer:

    def __init__(self, redis: aioredis.Redis):
        self._redis = redis

    async def enqueue(
        self,
        task_type: str,
        tenant_id: int,
        payload: dict[str, Any],
        priority: int = 0,
        deadline_seconds: int | None = None,
        idempotency_key: str = "",
    ) -> str:
        task_id = uuid.uuid4().hex[:16]
        trace_id = trace_id_var.get("")

        message: dict[Any, Any] = {
            "task_id": task_id,
            "task_type": task_type,
            "tenant_id": tenant_id,
            "payload": json.dumps(payload, ensure_ascii=False),
            "created_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
            "retry_count": "0",
            "trace_id": trace_id,
            "priority": str(priority),
            "idempotency_key": idempotency_key or f"{task_type}:{task_id}",
            "deadline": time.strftime(
                "%Y-%m-%dT%H:%M:%SZ",
                time.gmtime(
                    time.time()
                    + (
                        deadline_seconds
                        if deadline_seconds is not None
                        else DEFAULT_DEADLINE_SECONDS.get(
                            task_type, DEFAULT_DEADLINE_SECONDS_FALLBACK
                        )
                    )
                ),
            ),
        }

        spec = queue_for_task(task_type)
        span = await append_task(
            self._redis,
            stream=spec.stream,
            group=spec.group,
            fields=message,
            maxlen=spec.maxlen,
        )
        logger.info(
            "Task enqueued: id=%s type=%s queue=%s stream_id=%s trimmed=%s degraded=%s",
            task_id,
            task_type,
            spec.key,
            span.message_id,
            span.trimmed,
            span.degraded,
        )
        return task_id

    async def get_depth(self) -> int:
        info = await self._redis.xinfo_stream(TASK_STREAM)
        depth: int = info.get("length", 0)
        return depth
