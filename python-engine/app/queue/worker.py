from __future__ import annotations

import asyncio
import datetime
import json
import logging
import os
import signal
import time
from typing import Any, cast

import redis.asyncio as aioredis

from app.observability.logging import tenant_id_var, trace_id_var
from app.observability.metrics import QUEUE_DEPTH, QUEUE_DLQ_TOTAL, QUEUE_PROCESSING_DURATION, QUEUE_RETRY_TOTAL
from app.queue import heartbeat, idempotency, job_events
from app.redis_keys import rkey

logger = logging.getLogger(__name__)

from app.queue.streams import (  # noqa: E402
    ENGINE_QUEUE,
    QueueSpec,
    atomic_promote_delayed,
    atomic_xadd_ack,
    is_foreign,
    queue_for_task,
)

CONSUMER_PREFIX = "worker"
MAX_RETRIES = 3
MAX_RECLAIMS = 20

GATE_KEY = rkey("engine:worker:inflight")
GATE_TTL = 300
GATE_WAIT_SECS = 3.0
GATE_RETRY_INTERVAL = 0.5

CLAIM_MIN_IDLE_SECS = int(os.getenv("QUEUE_CLAIM_MIN_IDLE_SECS", "600"))
CLAIM_MIN_IDLE_MS = CLAIM_MIN_IDLE_SECS * 1000
HEARTBEAT_SECS = max(1, CLAIM_MIN_IDLE_SECS // 3)
CLAIM_LOOP_SECS = 60
CLAIM_BATCH = 50

_GATE_ACQUIRE_LUA = """
local v = redis.call('INCR', KEYS[1])
redis.call('EXPIRE', KEYS[1], ARGV[1])
if v > tonumber(ARGV[2]) then
  redis.call('DECR', KEYS[1])
  return 0
end
return 1
"""

_GATE_RELEASE_LUA = """
local v = redis.call('GET', KEYS[1])
if v and tonumber(v) > 0 then
  return redis.call('DECR', KEYS[1])
end
return 0
"""


DELAYED_ZSET = ENGINE_QUEUE.delayed
DELAY_LOOP_SECS = float(os.getenv("QUEUE_DELAY_LOOP_SECS", "15"))
DELAY_BASE_SECONDS = float(os.getenv("QUEUE_DELAY_BASE_SECONDS", "20"))
DELAY_MAX_SECONDS = float(os.getenv("QUEUE_DELAY_MAX_SECONDS", "300"))
DELAY_MAX_ATTEMPTS = int(os.getenv("QUEUE_DELAY_MAX_ATTEMPTS", "12"))
DELAY_BATCH = 50


class RetryLaterError(RuntimeError):

    def __init__(self, message: str, delay_seconds: float = 0.0) -> None:
        super().__init__(message)
        self.delay_seconds = float(delay_seconds or 0)


def _as_int(value: Any, default: int = 0) -> int:
    if isinstance(value, (bytes, bytearray)):
        try:
            value = value.decode()
        except Exception:  # noqa: BLE001 - 解不出来就按缺失处理
            return default
    try:
        return int(value)
    except (TypeError, ValueError):
        return default


def _text_field(fields: dict[Any, Any], name: str | bytes, default: str = "") -> str:
    value = fields.get(name, default) if isinstance(name, bytes) else fields.get(name, fields.get(name.encode(), default))
    if isinstance(value, (bytes, bytearray)):
        return value.decode()
    return str(value) if value is not None else default


def _text_fields(fields: dict[Any, Any]) -> dict[str, str]:
    message: dict[str, str] = {}
    for key in fields:
        name = key.decode() if isinstance(key, bytes) else str(key)
        message[name] = _text_field(fields, key)
    return message


def _retry_after(resp: Any) -> float:
    raw = ""
    try:
        raw = str(resp.headers.get("retry-after") or "").strip()
    except Exception:  # noqa: BLE001 - 头不可读时按默认退避处理
        return 0.0
    try:
        return max(0.0, float(raw))
    except ValueError:
        return 0.0


class QueueWorker:

    def __init__(
        self,
        redis: aioredis.Redis,
        concurrency: int = 10,
        queue: QueueSpec = ENGINE_QUEUE,
        gateway: Any = None,
        memory_service: Any = None,
        global_concurrency: int = 10,
        job_heartbeat_interval: float | None = None,
    ) -> None:
        self._redis = redis
        self._concurrency = concurrency
        self._gate_limit = global_concurrency
        self._gateway = gateway
        self._memory_service = (
            memory_service
        )
        self._running = False
        self._semaphore = asyncio.Semaphore(concurrency)
        self._in_flight: set[asyncio.Task[Any]] = set()
        self._q = queue
        self._consumer_name = f"{CONSUMER_PREFIX}-{id(self):x}"
        self._job_heartbeat_interval = job_heartbeat_interval
        self._reclaim_task: asyncio.Task[Any] | None = None
        self._delay_task: asyncio.Task[Any] | None = None
        self._watchdog_task: asyncio.Task[Any] | None = None
        self._takeover_task: asyncio.Task[Any] | None = None

    @property
    def in_flight_count(self) -> int:
        return len(self._in_flight)

    async def start(self) -> None:
        self._running = True

        await self._register_signal_handlers()

        try:
            await self._redis.xgroup_create(
                self._q.stream, self._q.group, id="0", mkstream=True
            )
            logger.info("Consumer group '%s' created", self._q.group)
        except aioredis.ResponseError as e:
            if "BUSYGROUP" not in str(e):
                raise
            logger.debug("Consumer group '%s' already exists", self._q.group)

        logger.info(
            "Queue worker started: consumer=%s concurrency=%d",
            self._consumer_name,
            self._concurrency,
        )

        self._reclaim_task = asyncio.create_task(self._reclaim_loop())
        logger.info("Queue worker reclaim loop started (idle=%ds)", CLAIM_MIN_IDLE_MS // 1000)

        self._delay_task = asyncio.create_task(self._delay_loop())
        logger.info("Queue worker delayed-retry loop started (every %.0fs)", DELAY_LOOP_SECS)

        self._start_watchdog()

        self._start_takeover()

        while self._running:
            try:
                if await self._redis.exists(rkey("queue:paused")):
                    await asyncio.sleep(0.5)
                    continue

                if await self._redis.exists(rkey("queue:flush")):
                    await self._redis.delete(rkey("queue:flush"))
                    other_pending = await self._other_consumers_pending()
                    if other_pending:
                        logger.warning(
                            "Queue flush skipped: %s task(s) in flight on other consumers",
                            other_pending,
                        )
                        continue
                    while True:
                        pending = await self._redis.xpending_range(
                            self._q.stream, self._q.group, min="-", max="+", count=1000
                        )
                        if not pending:
                            break
                        await self._redis.xack(
                            self._q.stream,
                            self._q.group,
                            *[p["message_id"] for p in pending],
                        )
                    await self._redis.xtrim(self._q.stream, maxlen=0)
                    await self._redis.delete(self._q.delayed)
                    logger.warning("Queue flushed by admin request")
                    continue

                await self._consume_batch()
            except asyncio.CancelledError:
                break
            except Exception as e:
                logger.warning("Queue worker error: %s", e)
                await asyncio.sleep(1)

    async def stop(self) -> None:
        self._running = False
        background = [
            t for t in (
                self._reclaim_task,
                self._delay_task,
                self._watchdog_task,
                self._takeover_task,
            )
            if t is not None
        ]
        for task in background:
            task.cancel()
        self._reclaim_task = None
        self._delay_task = None
        self._watchdog_task = None
        self._takeover_task = None
        if background:
            await asyncio.gather(*background, return_exceptions=True)

        logger.info(
            "Queue worker stopping, waiting for %d in-flight tasks...",
            len(self._in_flight),
        )
        if self._in_flight:
            try:
                await asyncio.wait_for(
                    asyncio.gather(*self._in_flight, return_exceptions=True),
                    timeout=30.0,
                )
            except TimeoutError:
                logger.error(
                    "Queue worker shutdown timed out, cancelling remaining tasks"
                )
                for task in self._in_flight:
                    task.cancel()
                await asyncio.gather(*self._in_flight, return_exceptions=True)
        logger.info("Queue worker stopped")

    async def _register_signal_handlers(self) -> None:
        loop = asyncio.get_event_loop()

        def _signal_handler() -> None:
            asyncio.create_task(self.stop())

        try:
            loop.add_signal_handler(signal.SIGTERM, _signal_handler)
            loop.add_signal_handler(signal.SIGINT, _signal_handler)
            logger.info("Registered signal handlers for SIGTERM/SIGINT")
        except NotImplementedError:
            logger.debug("Signal handling not supported on this platform")

    async def _consume_batch(self) -> None:
        try:
            results = await self._redis.xreadgroup(
                self._q.group,
                self._consumer_name,
                {self._q.stream: ">"},
                count=self._concurrency,
                block=5000,
            )
        except asyncio.CancelledError:
            raise
        except Exception as e:
            logger.debug("XREADGROUP error: %s", e)
            return

        if not results:
            return

        for _stream, messages in cast(
            "list[tuple[Any, list[tuple[str, dict[str, Any]]]]]", results
        ):
            for stream_id, fields in messages:
                await self._spawn_message(stream_id, fields)

    async def _requeue_unprocessed(self, stream_id: str, fields: dict[Any, Any]) -> None:
        try:
            await self._redis.xadd(self._q.stream, fields)
            await self._redis.xack(self._q.stream, self._q.group, stream_id)
            logger.info("requeued unprocessed task during shutdown: id=%s", stream_id)
        except Exception as exc:  # noqa: BLE001 - 放回失败就留给 reclaim
            logger.warning("requeue unprocessed task failed (id=%s): %s", stream_id, exc)

    async def _other_consumers_pending(self) -> int:
        try:
            summary = await self._redis.xpending(self._q.stream, self._q.group)
        except Exception:  # noqa: BLE001 - 读不到就不做危险操作
            return 1
        if not isinstance(summary, dict):
            return 1
        total = 0
        for c in summary.get("consumers") or []:
            name = c.get("name") if isinstance(c, dict) else None
            count = c.get("pending") if isinstance(c, dict) else None
            if name and name != self._consumer_name:
                total += int(count or 0)
        return total

    async def _spawn_message(self, stream_id: str, fields: dict[Any, Any]) -> None:
        if not self._running:
            await self._requeue_unprocessed(stream_id, fields)
            return
        await self._semaphore.acquire()
        if not await self._try_acquire_gate(stream_id, fields):
            self._semaphore.release()
            return
        task = asyncio.create_task(self._process_message(stream_id, fields))
        timeout_task = asyncio.create_task(asyncio.wait_for(task, timeout=3600))
        self._in_flight.add(timeout_task)
        timeout_task.add_done_callback(self._task_done)

    async def _heartbeat_lease(
        self,
        stream_id: str,
        claim: idempotency.Attempt,
        owner: asyncio.Task[Any],
    ) -> None:
        while not owner.done():
            try:
                await asyncio.sleep(HEARTBEAT_SECS)
            except asyncio.CancelledError:
                return
            if owner.done():
                return
            try:
                renewed = await idempotency.renew(
                    self._redis,
                    claim,
                    stream=self._q.stream,
                    group=self._q.group,
                    consumer=self._consumer_name,
                    message_id=stream_id,
                    lease_seconds=CLAIM_MIN_IDLE_SECS,
                )
                if not renewed:
                    logger.warning("worker attempt fenced off: id=%s", stream_id)
                    owner.cancel()
                    return
            except asyncio.CancelledError:
                return
            except Exception as e:  # noqa: BLE001 - a transient failure is not proof of lost ownership
                logger.debug("worker lease heartbeat failed for %s: %s", stream_id, e)

    async def _reclaim_loop(self) -> None:
        while self._running:
            try:
                await asyncio.sleep(CLAIM_LOOP_SECS)
                await self._reclaim_pending()
                await self.update_queue_depth()
                await self._sweep_stale_heartbeats()
            except asyncio.CancelledError:
                return
            except Exception as e:  # noqa: BLE001
                logger.warning("worker reclaim loop error: %s", e)

    async def _sweep_stale_heartbeats(self) -> int:
        try:
            stale = await heartbeat.scan_stale_heartbeats(
                self._redis, interval=self._job_heartbeat_interval
            )
        except Exception as exc:  # noqa: BLE001 - 观测失败不能把回收循环打散
            logger.debug("worker stale heartbeat sweep failed: %s", str(exc)[:120])
            return 0
        return len(stale)

    async def _reclaim_pending(self) -> None:
        try:
            pend = await self._redis.xpending_range(
                self._q.stream,
                self._q.group,
                min="-",
                max="+",
                count=CLAIM_BATCH,
                idle=CLAIM_MIN_IDLE_MS,
            )
        except Exception as e:  # noqa: BLE001
            logger.warning("worker pending scan failed: %s", e)
            return
        if not pend:
            return
        ids: list[Any] = []
        for p in pend:
            mid = p.get("message_id") if isinstance(p, dict) else p.message_id
            if mid:
                ids.append(mid)
        if not ids:
            return
        try:
            claimed = await self._redis.xclaim(
                self._q.stream, self._q.group, self._consumer_name, CLAIM_MIN_IDLE_MS, ids
            )
        except Exception as e:  # noqa: BLE001
            logger.warning("worker xclaim failed: %s", e)
            return
        for item in claimed:
            if isinstance(item, (tuple, list)) and len(item) >= 2:
                await self._spawn_claimed(
                    cast("str", item[0]), cast("dict[str, Any]", item[1])
                )

    async def _spawn_claimed(self, msg_id: str, fields: dict[Any, Any]) -> None:
        message = _text_fields(fields)
        message["claim_count"] = str(_as_int(message.get("claim_count")) + 1)
        await self._spawn_message(msg_id, message)

    async def _try_acquire_gate(self, stream_id: str, fields: dict[Any, Any]) -> bool:
        if not self._gate_limit or self._redis is None:
            return True
        loop = asyncio.get_running_loop()
        deadline = loop.time() + GATE_WAIT_SECS
        while True:
            try:
                ok = await self._redis.eval(
                    _GATE_ACQUIRE_LUA, 1, GATE_KEY, GATE_TTL, self._gate_limit
                )
            except Exception:
                return True
            if ok:
                return True
            if loop.time() >= deadline:
                requeue = _text_fields(fields)
                try:
                    moved = await atomic_xadd_ack(
                        self._redis,
                        source=self._q.stream,
                        target=self._q.stream,
                        group=self._q.group,
                        consumer=self._consumer_name,
                        message_id=stream_id,
                        fields=requeue,
                        maxlen=self._q.maxlen,
                    )
                    if moved is None:
                        return True
                except Exception as exc:
                    logger.warning("worker gate requeue failed: %s", exc)
                    return True
                task_id = requeue.get("task_id", "")
                logger.info(
                    "worker global concurrency full; message requeued id=%s",
                    task_id,
                )
                return False
            await asyncio.sleep(GATE_RETRY_INTERVAL)

    async def _release_gate(self) -> None:
        if not self._gate_limit or self._redis is None:
            return
        try:
            await self._redis.eval(_GATE_RELEASE_LUA, 1, GATE_KEY)
        except Exception:
            pass

    def _start_watchdog(self) -> None:
        try:
            from app.config import settings

            enabled = bool(getattr(settings, "superagent_watchdog_enabled", False))
        except Exception as exc:  # noqa: BLE001 - 读不到配置 = 没开（fail-closed）
            logger.debug("watchdog: config unavailable, staying off (%s)", exc)
            return
        if not enabled or not self._running:
            return
        from app.queue.watchdog_job import watchdog_loop

        self._watchdog_task = asyncio.create_task(
            watchdog_loop(self._redis, should_stop=lambda: not self._running)
        )
        logger.info("Super-agent watchdog started")

    def _start_takeover(self) -> None:
        try:
            from app.config import settings

            enabled = bool(getattr(settings, "superagent_takeover_enabled", False))
        except Exception as exc:  # noqa: BLE001 - 读不到配置 = 没开（fail-closed）
            logger.debug("takeover: config unavailable, staying off (%s)", exc)
            return
        if not enabled or not self._running:
            return
        from app.queue.takeover_job import takeover_loop

        self._takeover_task = asyncio.create_task(
            takeover_loop(self._redis, should_stop=lambda: not self._running)
        )
        logger.info("Super-agent takeover loop started")

    def _task_done(self, task: asyncio.Task[Any]) -> None:
        self._in_flight.discard(task)
        self._semaphore.release()
        if self._gate_limit and self._redis:
            asyncio.create_task(self._release_gate())
        if task.exception():
            logger.error("Task exception: %s", task.exception())

    async def _forward_foreign(
        self,
        stream_id: str,
        task_type: str,
        fields: dict[str, str],
        claim: idempotency.Attempt,
    ) -> None:
        target = queue_for_task(task_type)
        moved = await idempotency.forward(
            self._redis,
            claim,
            source=self._q.stream,
            target=target.stream,
            group=self._q.group,
            consumer=self._consumer_name,
            message_id=stream_id,
            fields=fields,
            maxlen=target.maxlen,
        )
        if moved:
            logger.warning(
                "Forwarded foreign task: id=%s type=%s from=%s to=%s",
                stream_id,
                task_type,
                self._q.key,
                target.key,
            )

    async def _process_message(self, stream_id: str, fields: dict[Any, Any]) -> None:
        message = _text_fields(fields)
        task_type = message.get("task_type", "")
        task_id = message.get("task_id", "")
        payload_raw = message.get("payload", "{}")
        retry_count = _as_int(message.get("retry_count"))
        claim_count = _as_int(message.get("claim_count"))
        tenant_id = _as_int(message.get("tenant_id"))
        if _trace := message.get("trace_id"):
            trace_id_var.set(str(_trace))
        if tenant_id:
            tenant_id_var.set(int(tenant_id))
        idem_key = idempotency.key_for(task_type, task_id, message.get("idempotency_key", ""))
        deadline_raw = message.get("deadline", "")

        decision = await idempotency.claim(
            self._redis,
            namespace=self._q.key,
            key=idem_key,
            task_id=task_id,
            task_type=task_type,
            tenant_id=tenant_id,
            lease_seconds=CLAIM_MIN_IDLE_SECS,
        )
        if decision.status is idempotency.ClaimStatus.COMPLETED:
            await idempotency.ack_completed(
                self._redis,
                namespace=self._q.key,
                key=idem_key,
                stream=self._q.stream,
                group=self._q.group,
                consumer=self._consumer_name,
                message_id=stream_id,
            )
            return
        if decision.status is idempotency.ClaimStatus.BUSY:
            logger.debug("Task already owned: id=%s key=%s", task_id, idem_key)
            return
        claim = decision.claim
        assert claim is not None

        job_id, session_id = job_events.resolve_job_identity(payload_raw, task_id)

        async def emit(event: str, status: str, error: str = "") -> None:
            try:
                await job_events.emit_job_event(
                    self._redis,
                    event=event,
                    job_id=job_id,
                    task_type=task_type,
                    status=status,
                    session_id=session_id,
                    tenant_id=tenant_id,
                    error=error,
                )
            except Exception as exc:  # noqa: BLE001 - 旁路：只记日志
                logger.warning(
                    "job event emit failed (type=%s id=%s): %s",
                    event,
                    job_id,
                    str(exc)[:160],
                )

        job_heartbeat = heartbeat.JobHeartbeat(
            self._redis,
            job_id=job_id,
            interval=self._job_heartbeat_interval,
            consumer=self._consumer_name,
        )

        owner = asyncio.current_task()
        lease_heartbeat = (
            asyncio.create_task(self._heartbeat_lease(stream_id, claim, owner))
            if owner is not None
            else None
        )
        start = time.monotonic()
        dispatch_succeeded = False
        try:
            if claim_count > MAX_RECLAIMS:
                moved = await self._move_to_dlq(
                    claim, stream_id, message, f"reclaim attempts exhausted: {claim_count}"
                )
                if moved:
                    logger.warning("Task moved to DLQ: id=%s (claims=%d)", task_id, claim_count)
                await emit(
                    job_events.EV_JOB_SETTLED,
                    job_events.ST_DISCARDED,
                    f"reclaim attempts exhausted: {claim_count}",
                )
                return

            if deadline_raw:
                try:
                    deadline = datetime.datetime.strptime(
                        deadline_raw, "%Y-%m-%dT%H:%M:%SZ"
                    ).replace(tzinfo=datetime.UTC)
                except ValueError:
                    deadline = None
                if deadline is not None and deadline < datetime.datetime.now(datetime.UTC):
                    logger.warning(
                        "Task expired (deadline=%s), moved to DLQ: id=%s type=%s",
                        deadline_raw,
                        task_id,
                        task_type,
                    )
                    await self._move_to_dlq(
                        claim, stream_id, message, f"deadline exceeded: {deadline_raw}"
                    )
                    await emit(
                        job_events.EV_JOB_SETTLED,
                        job_events.ST_DISCARDED,
                        f"deadline exceeded: {deadline_raw}",
                    )
                    return

            if is_foreign(task_type, self._q):
                await self._forward_foreign(stream_id, task_type, message, claim)
                return

            await job_heartbeat.attach(task_type=task_type)
            await emit(job_events.EV_JOB_STARTED, job_events.ST_RUNNING)

            payload = json.loads(payload_raw)
            await self._dispatch(task_type, payload, tenant_id)
            dispatch_succeeded = True
            completed = await idempotency.complete(
                self._redis,
                claim,
                self._q.stream,
                self._q.group,
                self._consumer_name,
                stream_id,
            )
            if not completed:
                logger.warning("Stale task completion ignored: id=%s", task_id)
                await emit(
                    job_events.EV_JOB_SETTLED,
                    job_events.ST_FAILED,
                    "completion transition rejected (attempt fenced off)",
                )
                return
            elapsed = time.monotonic() - start
            QUEUE_PROCESSING_DURATION.labels(task_type=task_type).observe(elapsed)
            logger.info(
                "Task completed: id=%s type=%s (%.2fs)", task_id, task_type, elapsed
            )
            await emit(job_events.EV_JOB_SETTLED, job_events.ST_COMPLETED)

        except RetryLaterError as e:
            logger.warning(
                "Task deferred: id=%s type=%s reason=%s", task_id, task_type, str(e)[:200]
            )
            await emit(job_events.EV_JOB_SETTLED, job_events.ST_DEFERRED, str(e)[:200])
            await self._defer_message(claim, stream_id, message, e)

        except Exception as e:
            if dispatch_succeeded:
                logger.error("Task completion transition failed: id=%s error=%s", task_id, e)
                raise
            logger.error("Task failed: id=%s type=%s error=%s", task_id, task_type, e)
            await emit(job_events.EV_JOB_SETTLED, job_events.ST_FAILED, str(e))
            if retry_count >= MAX_RETRIES:
                moved = await self._move_to_dlq(claim, stream_id, message, str(e))
                if moved:
                    logger.warning(
                        "Task moved to DLQ: id=%s (retries=%d)", task_id, retry_count
                    )
            else:
                await self._retry_message(claim, stream_id, message, task_type)

        finally:
            if lease_heartbeat is not None:
                lease_heartbeat.cancel()
                await asyncio.gather(lease_heartbeat, return_exceptions=True)
            await job_heartbeat.detach()


    async def _move_to_dlq(
        self,
        claim: idempotency.Attempt,
        stream_id: str,
        message: dict[str, str],
        error: str,
    ) -> bool:
        fields = dict(message)
        fields["error"] = error
        moved = await idempotency.dead_letter(
            self._redis,
            claim,
            source=self._q.stream,
            target=self._q.dlq,
            group=self._q.group,
            consumer=self._consumer_name,
            message_id=stream_id,
            fields=fields,
            maxlen=self._q.dlq_maxlen,
        )
        if moved:
            QUEUE_DLQ_TOTAL.labels(task_type=fields.get("task_type", "")).inc()
        return moved

    async def _retry_message(
        self,
        claim: idempotency.Attempt,
        stream_id: str,
        message: dict[str, str],
        task_type: str,
    ) -> bool:
        fields = dict(message)
        fields["retry_count"] = str(_as_int(fields.get("retry_count")) + 1)
        moved = await idempotency.retry(
            self._redis,
            claim,
            source=self._q.stream,
            target=self._q.stream,
            group=self._q.group,
            consumer=self._consumer_name,
            message_id=stream_id,
            fields=fields,
            maxlen=self._q.maxlen,
        )
        if moved:
            QUEUE_RETRY_TOTAL.labels(task_type=task_type).inc()
            logger.info(
                "Task re-queued for retry: id=%s (retry=%s/%d)",
                fields.get("task_id", ""),
                fields["retry_count"],
                MAX_RETRIES,
            )
        return moved

    @staticmethod
    def _defer_delay(attempts: int, exc: RetryLaterError) -> float:
        base = exc.delay_seconds or DELAY_BASE_SECONDS
        return float(min(base * (2 ** max(0, attempts - 1)), DELAY_MAX_SECONDS))

    async def _defer_message(
        self,
        claim: idempotency.Attempt,
        stream_id: str,
        message: dict[str, str],
        exc: RetryLaterError,
    ) -> None:
        task_id = message.get("task_id", "")
        task_type = message.get("task_type", "")
        attempts = _as_int(message.get("delay_count")) + 1
        if attempts > DELAY_MAX_ATTEMPTS:
            logger.error(
                "Task deferred %d times, giving up: id=%s type=%s reason=%s",
                attempts - 1,
                task_id,
                task_type,
                str(exc)[:200],
            )
            await self._move_to_dlq(
                claim,
                stream_id,
                message,
                f"deferred retry limit ({DELAY_MAX_ATTEMPTS}) reached: {exc}",
            )
            return

        message = dict(message)
        message["delay_count"] = str(attempts)
        delay = self._defer_delay(attempts, exc)
        member = json.dumps(message, ensure_ascii=False)
        try:
            deferred = await idempotency.defer(
                self._redis,
                claim,
                source=self._q.stream,
                target=self._q.delayed,
                group=self._q.group,
                consumer=self._consumer_name,
                message_id=stream_id,
                member=member,
                score=time.time() + delay,
            )
        except Exception as fallback_error:  # noqa: BLE001
            logger.warning(
                "Task defer failed (%s), falling back to immediate requeue: id=%s",
                str(fallback_error)[:160],
                task_id,
            )
            if _as_int(message.get("retry_count")) >= MAX_RETRIES:
                await self._move_to_dlq(
                    claim,
                    stream_id,
                    message,
                    f"defer failed and retries exhausted: {exc}",
                )
            else:
                message.pop("delay_count", None)
                await self._retry_message(claim, stream_id, message, task_type)
            return
        if not deferred:
            return
        logger.warning(
            "Task deferred %.0fs (attempt %d/%d): id=%s type=%s reason=%s",
            delay,
            attempts,
            DELAY_MAX_ATTEMPTS,
            task_id,
            task_type,
            str(exc)[:160],
        )

    async def _delay_loop(self) -> None:
        while self._running:
            try:
                await asyncio.sleep(DELAY_LOOP_SECS)
                await self._promote_delayed()
            except asyncio.CancelledError:
                return
            except Exception as e:  # noqa: BLE001
                logger.warning("worker delayed-retry loop error: %s", e)

    async def _promote_delayed(self, now: float | None = None) -> int:
        ts = time.time() if now is None else now
        try:
            members: list[Any] = await self._redis.zrangebyscore(
                self._q.delayed, "-inf", ts, start=0, num=DELAY_BATCH
            )
        except Exception as e:  # noqa: BLE001
            logger.warning("worker delayed scan failed: %s", e)
            return 0
        promoted = 0
        for raw in members or []:
            member = raw.decode() if isinstance(raw, bytes) else str(raw)
            try:
                added = await atomic_promote_delayed(
                    self._redis,
                    delayed=self._q.delayed,
                    target=self._q.stream,
                    member=member,
                    maxlen=self._q.maxlen,
                )
            except Exception as e:  # noqa: BLE001
                logger.warning("worker delayed promotion failed: %s", e)
                continue
            if added is not None:
                promoted += 1
        return promoted

    async def _dispatch(
        self, task_type: str, payload: dict[Any, Any], tenant_id: int = 0
    ) -> None:
        if task_type == "memory_save":
            await self._handle_memory_save(payload, tenant_id)
        elif task_type == "memory_consolidate":
            await self._handle_memory_consolidate(payload, tenant_id)
        elif task_type == "memory_rollup":
            await self._handle_memory_rollup(payload, tenant_id)
        elif task_type == "tool_job":
            await self._handle_tool_job(payload)
        elif task_type == "agent_followup":
            await self._handle_agent_followup(payload)
        else:
            raise ValueError(f"unknown task type: {task_type}")

    async def _handle_agent_followup(self, payload: dict[Any, Any]) -> None:
        run_id = str(payload.get("run_id") or "")
        session_id = str(payload.get("session_id") or "")
        if not run_id or not session_id:
            logger.warning("agent_followup payload 不完整: %s", payload)
            return

        from app.config import settings

        if not settings.internal_token:
            raise RuntimeError("agent_followup 需要 internal_token 才能调用网关")

        from app.http_client import shared_client

        url = f"{settings.gateway_internal_url.rstrip('/')}/v1/internal/agent-followup"
        headers = {"X-Internal-Token": settings.internal_token}
        try:
            async with shared_client(timeout=20.0) as client:
                resp = await client.post(url, json=payload, headers=headers)
        except Exception as exc:  # noqa: BLE001 - 网关暂时不可达（重启/滚动升级）
            raise RetryLaterError(f"agent_followup transport error: {exc}") from exc

        if resp.status_code == 409:
            raise RetryLaterError(
                "agent_followup: session busy (409)", delay_seconds=_retry_after(resp)
            )
        if resp.status_code == 429:
            raise RetryLaterError(
                "agent_followup: too many requests (429)", delay_seconds=_retry_after(resp)
            )
        if 400 <= resp.status_code < 500:
            logger.error(
                "agent_followup rejected by gateway (no retry): status=%s run=%s session=%s body=%s",
                resp.status_code, run_id, session_id, resp.text[:200],
            )
            return
        if not resp.is_success:
            raise RuntimeError(
                f"agent_followup rejected: {resp.status_code} {resp.text[:200]}"
            )
        logger.info("agent_followup accepted: run=%s session=%s", run_id, session_id)

    async def _handle_tool_job(self, payload: dict[Any, Any]) -> None:
        from app.tools.job_runner import execute_tool_job, restore_job_context

        job_id = payload.get("job_id") or ""
        command = payload.get("command") or ""
        if not job_id or not command:
            logger.warning("tool_job payload 缺失: %s", payload)
            return
        restore_job_context(payload)
        res = await execute_tool_job(self._redis, job_id, command)
        logger.info(
            "tool_job done: job=%s status=%s exit_code=%s",
            job_id, res.get("status"), res.get("exit_code"),
        )
        await self._notify_job_finished(payload, res)

    async def _notify_job_finished(
        self, payload: dict[Any, Any], res: dict[str, Any]
    ) -> None:
        status = str(res.get("status") or "")
        if status not in ("completed", "failed"):
            return
        job_id = str(payload.get("job_id") or "")
        session_id = str(payload.get("session_id") or "")
        user_id = str(payload.get("user_id") or "")
        if not job_id or not session_id or not user_id:
            return

        from app.subagent.followup import enqueue_followup
        from app.tools.context import to_tenant_int

        output = str(res.get("output") or "")
        tail = output[-1800:] if len(output) > 1800 else output
        try:
            await enqueue_followup(
                run_id=f"job:{job_id}",
                session_id=session_id,
                tenant_id=to_tenant_int(payload.get("tenant_id")),
                user_id=user_id,
                status=status,
                summary=tail,
                profile="tool_job",
                kind="job",
            )
        except Exception as exc:  # noqa: BLE001 - 回投失败不能影响作业本身的终态
            logger.warning("tool_job followup 投递失败: job=%s err=%s", job_id, str(exc)[:160])

    async def _handle_memory_save(self, payload: dict[Any, Any], tenant_id: int = 0) -> None:
        key = payload.get("key")
        if not key:
            raise ValueError("memory_save payload 缺少 key")
        if not self._memory_service:
            raise RuntimeError("memory_save 需要 memory_service 支持")

        from app.memory.layers import SlotType, SourceType

        slot = SlotType(payload.get("slot", "fact"))
        source = SourceType(payload.get("source", "derived"))
        confidence = int(payload.get("confidence", 50))
        user_id = payload.get("user_id", "")

        await self._memory_service.update_profile(
            tenant_id=tenant_id,
            user_id=user_id,
            slot=slot,
            item_key=key,
            item_value=str(payload.get("value", "")),
            confidence=confidence,
            source=source,
        )
        logger.info("memory_save 完成: key=%s tenant=%s", key, tenant_id)

    async def _handle_memory_consolidate(self, payload: dict[Any, Any], tenant_id: int) -> None:
        if not self._memory_service:
            raise RuntimeError("memory_consolidate 需要 memory_service 支持")

        session_id = payload.get("session_id")
        user_id = payload.get("user_id", "")
        if not session_id:
            raise ValueError("memory_consolidate payload 缺少 session_id")

        messages = await self._get_session_messages(tenant_id, user_id, session_id)
        if not messages:
            logger.warning("No messages to consolidate: session=%s", session_id)
            return

        turn_count = int(payload.get("turn_count", 0) or 0)
        outcome = await self._memory_service.save_summary(
            tenant_id,
            user_id,
            session_id,
            messages,
            0,
            turn_count,
        )

        if outcome.get("error"):
            raise RuntimeError(f"consolidate failed: {outcome['error']}")
        if outcome.get("skipped"):
            logger.info("Consolidate skipped: session=%s 无值得长期记忆的内容", session_id)
        elif outcome.get("deduplicated"):
            logger.debug("Consolidate deduplicated: session=%s", session_id)
        else:
            logger.info(
                "Consolidate completed: session=%s, summary_id=%s",
                session_id,
                (outcome.get("summary") or {}).get("id"),
            )

    async def _handle_memory_rollup(self, payload: dict[Any, Any], tenant_id: int) -> None:
        if not self._memory_service:
            raise RuntimeError("memory_rollup 需要 memory_service 支持")

        session_id = payload.get("session_id")
        user_id = payload.get("user_id", "")
        if not session_id:
            raise ValueError("memory_rollup payload 缺少 session_id")

        messages = await self._get_session_messages(tenant_id, user_id, session_id)
        if not messages:
            logger.debug("No messages to rollup: session=%s", session_id)
            return

        outcome = await self._memory_service.save_summary(
            tenant_id,
            user_id,
            session_id,
            messages,
            0,
            len(messages),
        )

        if outcome.get("error"):
            raise RuntimeError(f"rollup failed: {outcome['error']}")
        logger.info(
            "Rollup completed: session=%s, messages=%d, summary_id=%s",
            session_id,
            len(messages),
            (outcome.get("summary") or {}).get("id"),
        )

    async def _get_session_messages(
        self, tenant_id: int, user_id: str, session_id: str
    ) -> list[dict[str, Any]]:
        from app.db import get_pool

        pool = get_pool()
        rows = await pool.fetch(
            """SELECT m.role, m.content
               FROM unified_messages m
               JOIN unified_sessions s ON s.id = m.session_id
               WHERE m.session_id = $1 AND s.tenant_id = $2
               ORDER BY m.created_at ASC""",
            session_id,
            tenant_id,
        )
        messages = [
            {"role": row["role"], "content": row["content"]}
            for row in rows
            if row["content"] and isinstance(row["content"], str)
        ]
        if not messages:
            owner = await pool.fetchval(
                "SELECT tenant_id FROM unified_sessions WHERE id = $1", session_id
            )
            if owner is not None and owner != tenant_id:
                logger.warning(
                    "Skipping consolidation for session=%s: 会话属于租户 %r，任务租户是 %r",
                    session_id,
                    owner,
                    tenant_id,
                )
            elif owner is None:
                logger.warning(
                    "Skipping consolidation for session=%s: unified_sessions 里没有这个会话",
                    session_id,
                )
        return messages

    async def update_queue_depth(self) -> None:
        try:
            info = await self._redis.xinfo_stream(self._q.stream)
            QUEUE_DEPTH.labels(stream=self._q.stream).set(info.get("length", 0))
        except Exception:
            logger.warning("Failed to update queue depth metric")
