from __future__ import annotations

import logging
from typing import Any

import redis.asyncio as aioredis

from app.queue.streams import ENGINE_QUEUE, QueueSpec, append_task

logger = logging.getLogger(__name__)

TASK_STREAM = ENGINE_QUEUE.stream
DLQ_STREAM = ENGINE_QUEUE.dlq


class DeadLetterQueue:

    def __init__(self, redis: aioredis.Redis, queue: QueueSpec = ENGINE_QUEUE) -> None:
        self._redis = redis
        self._q = queue

    async def list(self, count: int = 50) -> list[dict[str, Any]]:
        results = await self._redis.xrevrange(self._q.dlq, count=count)
        messages = []
        for stream_id, fields in results or []:
            msg: dict[Any, Any] = {}
            for k, v in (fields or {}).items():
                key = k.decode() if isinstance(k, bytes) else k
                val = v.decode() if isinstance(v, bytes) else v
                msg[key] = val
            msg["stream_id"] = stream_id
            messages.append(msg)
        return messages

    async def retry(self, stream_id: str) -> bool:
        results = await self._redis.xrange(self._q.dlq, min=stream_id, max=stream_id)
        if not results:
            return False

        _, fields = results[0]
        message: dict[Any, Any] = {}
        for k, v in (fields or {}).items():
            key = k.decode() if isinstance(k, bytes) else k
            val = v.decode() if isinstance(v, bytes) else v
            if key not in ("error", "stream_id"):
                message[key] = val
        message["retry_count"] = "0"

        await append_task(
            self._redis,
            stream=self._q.stream,
            group=self._q.group,
            fields=message,
            maxlen=self._q.maxlen,
        )
        await self._redis.xdel(self._q.dlq, stream_id)
        logger.info("DLQ message requeued: %s", stream_id)
        return True

    async def retry_all(self) -> int:
        messages = await self.list(count=1000)
        count = 0
        for msg in messages:
            if await self.retry(msg["stream_id"]):
                count += 1
        return count

    async def clear(self) -> int:
        messages = await self.list(count=10000)
        count = 0
        for msg in messages:
            await self._redis.xdel(self._q.dlq, msg["stream_id"])
            count += 1
        return count

    async def depth(self) -> int:
        try:
            info = await self._redis.xinfo_stream(self._q.dlq)
            return int(info.get("length", 0) or 0)
        except Exception:
            return 0
