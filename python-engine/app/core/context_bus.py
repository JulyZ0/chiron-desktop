from __future__ import annotations

import asyncio
import inspect
import json
import logging
import time
from collections import defaultdict
from collections.abc import Awaitable, Callable
from dataclasses import dataclass, field
from enum import StrEnum
from typing import Any

from app.config import settings
from app.redis_client import aclose_pubsub
from app.redis_keys import rkey

logger = logging.getLogger(__name__)


class MessageType(StrEnum):

    STATE_CHANGE = "state_change"
    RESULT_PUBLISH = "result_publish"
    COMMAND = "command"
    QUERY = "query"
    EVENT = "event"


@dataclass
class ContextMessage:

    topic: str
    message_type: MessageType
    data: dict[str, Any]
    tenant_id: int
    message_id: str = ""
    timestamp: float = field(default_factory=time.time)
    ttl: int = 3600
    reply_to: str = ""


class InMemoryContextBus:

    def __init__(self) -> None:
        self._subscriptions: dict[str, list[Callable[..., Any]]] = defaultdict(
            list
        )
        self._message_log: dict[str, list[ContextMessage]] = defaultdict(
            list
        )
        self._max_log_size = 1000

    async def publish(
        self,
        topic: str,
        data: dict[str, Any],
        tenant_id: int,
        message_type: MessageType = MessageType.RESULT_PUBLISH,
        ttl: int = 3600,
    ) -> ContextMessage:
        import uuid

        message = ContextMessage(
            topic=topic,
            message_type=message_type,
            data=data,
            tenant_id=tenant_id,
            message_id=uuid.uuid4().hex[:12],
            ttl=ttl,
        )

        self._message_log[topic].append(message)
        if len(self._message_log[topic]) > self._max_log_size:
            self._message_log[topic] = self._message_log[topic][-self._max_log_size :]

        for callback in self._subscriptions[topic]:
            try:
                if inspect.iscoroutinefunction(callback):
                    await callback(message)
                else:
                    callback(message)
            except Exception as e:
                logger.error(f"Subscription callback failed: {e}", exc_info=True)

        logger.debug(
            f"Published message to topic '{topic}' (tenant={tenant_id}, id={message.message_id})"
        )
        return message

    async def subscribe(
        self, topic: str, callback: Callable[[ContextMessage], Awaitable[None]]
    ) -> None:
        self._subscriptions[topic].append(callback)
        logger.info(f"Subscribed to topic '{topic}'")

    async def unsubscribe(self, topic: str, callback: Callable[..., Any]) -> bool:
        if topic in self._subscriptions:
            try:
                self._subscriptions[topic].remove(callback)
                return True
            except ValueError:
                return False
        return False

    async def query(
        self, topic: str, tenant_id: int, limit: int = 10
    ) -> list[ContextMessage]:
        messages = self._message_log.get(topic, [])
        filtered = [m for m in messages if m.tenant_id == tenant_id]
        return filtered[-limit:]

    async def get_latest(self, topic: str, tenant_id: int) -> ContextMessage | None:
        messages = await self.query(topic, tenant_id, limit=1)
        return messages[0] if messages else None


class RedisContextBus:

    def __init__(self, redis_client: Any) -> None:
        self.redis = redis_client
        self._local_subs: dict[str, list[Callable[..., Any]]] = defaultdict(list)
        self._pubsub_channels: set[str] = set()
        self._listener_task: asyncio.Task[None] | None = None
        self._listener_started = False

    async def publish(
        self,
        topic: str,
        data: dict[str, Any],
        tenant_id: int,
        message_type: MessageType = MessageType.RESULT_PUBLISH,
        ttl: int = 3600,
    ) -> ContextMessage:
        import uuid

        message = ContextMessage(
            topic=topic,
            message_type=message_type,
            data=data,
            tenant_id=tenant_id,
            message_id=uuid.uuid4().hex[:12],
            ttl=ttl,
        )

        stream_key = rkey(f"contextbus:{tenant_id}:{topic}")
        entry = {
            "message_id": message.message_id,
            "message_type": message_type.value,
            "timestamp": str(message.timestamp),
            "data": json.dumps(data, ensure_ascii=False),
            "ttl": str(ttl),
        }

        await self.redis.xadd(stream_key, entry, maxlen=1000, approximate=True)

        snapshot_key = rkey(f"contextbus:snapshot:{tenant_id}:{topic}")
        await self.redis.setex(snapshot_key, ttl, json.dumps(data, ensure_ascii=False))

        channel = rkey(f"contextbus:{tenant_id}:{topic}")
        await self.redis.publish(channel, json.dumps(entry, ensure_ascii=False))

        for callback in self._local_subs[topic]:
            try:
                if inspect.iscoroutinefunction(callback):
                    await callback(message)
                else:
                    callback(message)
            except Exception as e:
                logger.error(f"Local subscription callback failed: {e}", exc_info=True)

        logger.debug(
            f"Published message to Redis Stream '{stream_key}' (id={message.message_id})"
        )
        return message

    async def subscribe(
        self, topic: str, callback: Callable[..., Any], tenant_id: int = 0
    ) -> None:
        self._local_subs[topic].append(callback)

        if tenant_id:
            channel = rkey(f"contextbus:{tenant_id}:{topic}")
        else:
            channel = rkey(f"contextbus:*:{topic}")

        if channel not in self._pubsub_channels:
            self._pubsub_channels.add(channel)
            logger.info(f"Subscribed to Redis channel '{channel}'")

        if not self._listener_started:
            self._listener_started = True
            self._listener_task = asyncio.create_task(
                self._pubsub_listener(), name="context_bus_pubsub"
            )
            logger.info("ContextBus Pub/Sub listener started")

    async def _pubsub_listener(self) -> None:

        while True:
            pubsub = None
            try:
                pubsub = self.redis.pubsub()

                channels = list(self._pubsub_channels)
                if not channels:
                    await asyncio.sleep(0.5)
                    continue

                await pubsub.subscribe(*channels)
                logger.debug(f"Pub/Sub subscribed to {len(channels)} channels")

                async for raw_msg in pubsub.listen():
                    if raw_msg["type"] != "message":
                        continue

                    try:
                        channel = raw_msg["channel"]
                        if isinstance(channel, bytes):
                            channel = channel.decode("utf-8")

                        if channel.startswith(settings.redis_key_prefix):
                            channel = channel[len(settings.redis_key_prefix):]
                        parts = channel.split(":", 2)
                        if len(parts) != 3:
                            continue
                        _, msg_tenant_id, topic = parts

                        data_raw = raw_msg["data"]
                        if isinstance(data_raw, bytes):
                            data_raw = data_raw.decode("utf-8")
                        entry = json.loads(data_raw)

                        message = ContextMessage(
                            topic=topic,
                            message_type=MessageType(
                                entry.get("message_type", "event")
                            ),
                            data=json.loads(entry.get("data", "{}")),
                            tenant_id=msg_tenant_id,
                            message_id=entry.get("message_id", ""),
                            timestamp=float(entry.get("timestamp", time.time())),
                        )

                        for cb in self._local_subs.get(topic, []):
                            try:
                                if inspect.iscoroutinefunction(cb):
                                    await cb(message)
                                else:
                                    cb(message)
                            except Exception as e:
                                logger.error(
                                    f"Pub/Sub callback failed: {e}", exc_info=True
                                )

                    except Exception as e:
                        logger.error(
                            f"Pub/Sub message dispatch failed: {e}", exc_info=True
                        )

            except asyncio.CancelledError:
                logger.info("ContextBus Pub/Sub listener cancelled")
                break
            except Exception as e:
                logger.error(f"ContextBus Pub/Sub listener error: {e}", exc_info=True)
                await asyncio.sleep(1.0)
            finally:
                if pubsub is not None:
                    try:
                        await aclose_pubsub(pubsub)
                    except Exception:  # noqa: BLE001
                        pass

    async def unsubscribe(
        self, topic: str, callback: Callable[..., Any], tenant_id: int = 0
    ) -> bool:
        removed = False
        if topic in self._local_subs:
            try:
                self._local_subs[topic].remove(callback)
                removed = True
            except ValueError:
                pass

        if topic in self._local_subs and not self._local_subs[topic]:
            if tenant_id:
                channel = rkey(f"contextbus:{tenant_id}:{topic}")
            else:
                channel = rkey(f"contextbus:*:{topic}")
            self._pubsub_channels.discard(channel)

        return removed

    async def query(
        self, topic: str, tenant_id: int, limit: int = 10
    ) -> list[ContextMessage]:
        stream_key = rkey(f"contextbus:{tenant_id}:{topic}")

        entries = await self.redis.xrange(stream_key, count=limit)
        messages = []

        for entry in entries:
            data = json.loads(entry["data"])
            messages.append(
                ContextMessage(
                    topic=topic,
                    message_type=MessageType(entry["message_type"]),
                    data=data,
                    tenant_id=tenant_id,
                    message_id=entry["message_id"],
                    timestamp=float(entry["timestamp"]),
                )
            )

        return messages

    async def get_latest(self, topic: str, tenant_id: int) -> ContextMessage | None:
        snapshot_key = rkey(f"contextbus:snapshot:{tenant_id}:{topic}")

        data = await self.redis.get(snapshot_key)
        if data:
            return ContextMessage(
                topic=topic,
                message_type=MessageType.RESULT_PUBLISH,
                data=json.loads(data),
                tenant_id=tenant_id,
                timestamp=time.time(),
            )
        return None


_context_bus_instance: Any = None
_is_redis = False


async def get_context_bus(redis_client: Any = None) -> Any:
    global _context_bus_instance, _is_redis

    if _context_bus_instance is None:
        if redis_client:
            _context_bus_instance = RedisContextBus(redis_client)
            _is_redis = True
            logger.info("ContextBus initialized with Redis")
        else:
            _context_bus_instance = InMemoryContextBus()
            _is_redis = False
            logger.info("ContextBus initialized with in-memory store")

    return _context_bus_instance


async def publish_result(
    topic: str, data: dict[str, Any], tenant_id: int, trace_id: str = ""
) -> Any:
    bus = await get_context_bus()
    return await bus.publish(topic, data, tenant_id, MessageType.RESULT_PUBLISH)


async def publish_state_change(
    topic: str, data: dict[str, Any], tenant_id: int
) -> Any:
    bus = await get_context_bus()
    return await bus.publish(topic, data, tenant_id, MessageType.STATE_CHANGE)


async def subscribe_topic(
    topic: str, callback: Callable[..., Any], tenant_id: int = 0
) -> Any:
    bus = await get_context_bus()
    return await bus.subscribe(topic, callback, tenant_id)


"""
典型用例:

1. Agent 执行完成后发布结果:
   await publish_result(
       topic="agent.tasks.analysis",
       data={"output": "...", "status": "completed"},
       tenant_id="tenant_001",
   )

2. 工作流节点订阅结果:
   async def on_agent_result(message):
       print(f"收到结果: {message.data}")

   await subscribe_topic("agent.tasks.analysis", on_agent_result)

3. 查询历史状态:
   latest = await get_context_bus().get_latest("workflow.status", "tenant_001")
"""
