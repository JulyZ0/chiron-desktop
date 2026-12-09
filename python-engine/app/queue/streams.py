from __future__ import annotations

import logging
from dataclasses import dataclass
from typing import Any

import redis.asyncio as aioredis

from app.observability.metrics import QUEUE_RETENTION_DEGRADED
from app.redis_keys import rkey

logger = logging.getLogger(__name__)


@dataclass(frozen=True)
class QueueSpec:

    key: str
    stream: str
    group: str
    dlq: str
    delayed: str
    maxlen: int = 100000
    dlq_maxlen: int = 10000


ENGINE_QUEUE = QueueSpec(
    key="engine",
    stream=rkey("engine:tasks"),
    group="engine-workers",
    dlq=rkey("engine:tasks:dlq"),
    delayed=rkey("engine:tasks:delayed"),
)

KB_QUEUE = QueueSpec(
    key="kb",
    stream=rkey("engine:tasks:kb"),
    group="kb-workers",
    dlq=rkey("engine:tasks:kb:dlq"),
    delayed=rkey("engine:tasks:kb:delayed"),
)

TASK_QUEUE: dict[str, QueueSpec] = {
    "kb_index": KB_QUEUE,
}

ALL_QUEUES: tuple[QueueSpec, ...] = (ENGINE_QUEUE, KB_QUEUE)

TASK_STREAM = ENGINE_QUEUE.stream
DLQ_STREAM = ENGINE_QUEUE.dlq
GROUP_NAME = ENGINE_QUEUE.group


def queue_for_task(task_type: str) -> QueueSpec:
    return TASK_QUEUE.get(task_type, ENGINE_QUEUE)


def is_foreign(task_type: str, current: QueueSpec) -> bool:
    return queue_for_task(task_type).key != current.key


_XADD_ACK_LUA = """
local pending = redis.call('XPENDING', KEYS[1], ARGV[1], ARGV[3], ARGV[3], 1)
if #pending == 0 or pending[1][2] ~= ARGV[2] then
    return false
end
-- H34：源流里还有别人的未 ACK 条目就不裁剪（那可能是最旧的条目）。
local summary = redis.call('XPENDING', KEYS[1], ARGV[1])
local others = tonumber(summary[1] or 0) or 0
local added
if others > 1 then
    added = redis.call('XADD', KEYS[2], '*', unpack(ARGV, 5))
else
    added = redis.call('XADD', KEYS[2], 'MAXLEN', '~', ARGV[4], '*', unpack(ARGV, 5))
end
redis.call('XACK', KEYS[1], ARGV[1], ARGV[3])
return added
"""

_PROMOTE_LUA = """
local message = cjson.decode(ARGV[2])
local fields = {'MAXLEN', '~', ARGV[1], '*'}
for key, value in pairs(message) do
    fields[#fields + 1] = key
    fields[#fields + 1] = tostring(value)
end
local kind = redis.call('TYPE', KEYS[2])['ok']
if kind ~= 'none' and kind ~= 'stream' then
    return redis.error_reply('WRONGTYPE delayed promotion target is not a stream')
end
if redis.call('ZREM', KEYS[1], ARGV[2]) == 0 then
    return false
end
return redis.call('XADD', KEYS[2], unpack(fields))
"""


def _field_args(fields: dict[Any, Any]) -> list[str]:
    return [
        str(part)
        for key, value in fields.items()
        for part in (
            key.decode() if isinstance(key, bytes) else key,
            value.decode() if isinstance(value, bytes) else value,
        )
    ]


@dataclass(frozen=True)
class AppendSpan:

    message_id: str
    trimmed: bool
    degraded: bool


async def _pending_count(redis: aioredis.Redis, stream: str, group: str) -> int | None:
    try:
        summary = await redis.xpending(stream, group)
    except Exception as exc:  # noqa: BLE001 - 读不到就不裁剪
        logger.debug("queue retention: XPENDING failed for %s/%s: %s", stream, group, exc)
        return None
    if isinstance(summary, bool):
        return None
    if isinstance(summary, (int, str)):
        try:
            return int(summary)
        except (TypeError, ValueError):
            return None
    if isinstance(summary, dict):
        try:
            return int(summary.get("pending", 0) or 0)
        except (TypeError, ValueError):
            return None
    if isinstance(summary, (list, tuple)) and summary:
        try:
            return int(summary[0] or 0)
        except (TypeError, ValueError):
            return None
    return 0


async def append_task(
    redis: aioredis.Redis,
    *,
    stream: str,
    group: str,
    fields: dict[Any, Any],
    maxlen: int,
) -> AppendSpan:
    if maxlen is None or maxlen <= 0:
        message_id = await redis.xadd(stream, fields)
        return AppendSpan(str(message_id), trimmed=False, degraded=False)

    pending = await _pending_count(redis, stream, group)
    if pending is None or pending > 0:
        QUEUE_RETENTION_DEGRADED.labels(stream=stream).inc()
        logger.warning(
            "queue retention degraded: stream=%s group=%s pending=%s maxlen=%d "
            "-> append without MAXLEN to protect un-ACKed tasks",
            stream,
            group,
            "unknown" if pending is None else pending,
            maxlen,
        )
        message_id = await redis.xadd(stream, fields)
        return AppendSpan(str(message_id), trimmed=False, degraded=True)

    message_id = await redis.xadd(stream, fields, maxlen=maxlen, approximate=True)
    return AppendSpan(str(message_id), trimmed=True, degraded=False)


async def atomic_xadd_ack(
    redis: aioredis.Redis,
    *,
    source: str,
    target: str,
    group: str,
    consumer: str,
    message_id: str,
    fields: dict[Any, Any],
    maxlen: int,
) -> str | None:
    result = await redis.eval(
        _XADD_ACK_LUA,
        2,
        source,
        target,
        group,
        consumer,
        message_id,
        maxlen,
        *_field_args(fields),
    )
    if not result:
        return None
    return result.decode() if isinstance(result, bytes) else str(result)


async def atomic_promote_delayed(
    redis: aioredis.Redis,
    *,
    delayed: str,
    target: str,
    member: str,
    maxlen: int,
) -> str | None:
    result = await redis.eval(_PROMOTE_LUA, 2, delayed, target, maxlen, member)
    if not result:
        return None
    return result.decode() if isinstance(result, bytes) else str(result)
