from __future__ import annotations

import asyncio
import logging
import os
import time
from dataclasses import dataclass
from typing import Any

from app.redis_keys import rkey

logger = logging.getLogger(__name__)

DEFAULT_INTERVAL_SECONDS = max(0.05, float(os.getenv("QUEUE_JOB_HEARTBEAT_SECS", "30")))
DEFAULT_STALE_MULTIPLIER = max(1.0, float(os.getenv("QUEUE_JOB_STALE_MULTIPLIER", "3")))

HEARTBEAT_KEY_PREFIX = "queue:job:heartbeat:"


def heartbeat_key(job_id: str) -> str:
    return rkey(f"{HEARTBEAT_KEY_PREFIX}{job_id}")


def heartbeat_pattern() -> str:
    return rkey(f"{HEARTBEAT_KEY_PREFIX}*")


def stale_threshold(
    *,
    interval: float | None = None,
    multiplier: float | None = None,
) -> float:
    step = DEFAULT_INTERVAL_SECONDS if interval is None else float(interval)
    factor = DEFAULT_STALE_MULTIPLIER if multiplier is None else float(multiplier)
    return step * factor


@dataclass(frozen=True)
class HeartbeatInfo:

    job_id: str
    task_type: str
    heartbeat_at: float
    started_at: float
    beats: int
    consumer: str = ""
    key: str = ""

    def age(self, now: float | None = None) -> float:
        return (time.time() if now is None else float(now)) - self.heartbeat_at

    def is_stale(
        self,
        *,
        now: float | None = None,
        interval: float | None = None,
        multiplier: float | None = None,
    ) -> bool:
        return self.age(now) > stale_threshold(interval=interval, multiplier=multiplier)


def _text(raw: dict[Any, Any], name: str) -> str:
    value = raw.get(name, raw.get(name.encode()))
    if isinstance(value, (bytes, bytearray)):
        try:
            return value.decode()
        except Exception:  # noqa: BLE001 - 解不出来按缺失处理
            return ""
    return "" if value is None else str(value)


def _number(raw: dict[Any, Any], name: str, default: float = 0.0) -> float:
    try:
        return float(_text(raw, name))
    except (TypeError, ValueError):
        return default


def parse_heartbeat(key: str, raw: dict[Any, Any]) -> HeartbeatInfo | None:
    if not raw or not _text(raw, "heartbeat_at"):
        return None
    job_id = _text(raw, "job_id") or key.rsplit(":", 1)[-1]
    return HeartbeatInfo(
        job_id=job_id,
        task_type=_text(raw, "task_type"),
        heartbeat_at=_number(raw, "heartbeat_at"),
        started_at=_number(raw, "started_at"),
        beats=int(_number(raw, "beats")),
        consumer=_text(raw, "consumer"),
        key=key,
    )


class JobHeartbeat:

    def __init__(
        self,
        redis: Any,
        *,
        job_id: str,
        interval: float | None = None,
        clock: Any = time.time,
        consumer: str = "",
        ttl_seconds: float | None = None,
    ) -> None:
        self._redis = redis
        self._job_id = job_id or ""
        self._interval = (
            DEFAULT_INTERVAL_SECONDS if interval is None else max(0.01, float(interval))
        )
        self._clock = clock
        self._consumer = consumer
        default_ttl = max(self._interval * DEFAULT_STALE_MULTIPLIER * 4, 60.0)
        self._ttl_ms = int((default_ttl if ttl_seconds is None else float(ttl_seconds)) * 1000)
        self._started_at = 0.0
        self._task_type = ""
        self._beats = 0
        self._attached = False
        self._task: asyncio.Task[Any] | None = None

    @property
    def job_id(self) -> str:
        return self._job_id

    @property
    def key(self) -> str:
        return heartbeat_key(self._job_id)

    async def attach(self, *, task_type: str = "") -> None:
        if not self._job_id:
            return
        self._task_type = task_type or ""
        self._started_at = float(self._clock())
        self._attached = True
        await self._write()
        self._task = asyncio.create_task(self._loop())

    async def beat(self) -> None:
        await self._write()

    async def detach(self) -> None:
        if self._task is not None:
            self._task.cancel()
            try:
                await asyncio.gather(self._task, return_exceptions=True)
            except Exception:  # noqa: BLE001 - 收尾失败不影响主流程
                pass
            self._task = None
        if not self._attached:
            return
        self._attached = False
        try:
            await self._redis.delete(self.key)
        except Exception as exc:  # noqa: BLE001 - 删不掉最多留一个 TTL
            logger.debug("job heartbeat delete failed (id=%s): %s", self._job_id, str(exc)[:120])

    async def _loop(self) -> None:
        while True:
            try:
                await asyncio.sleep(self._interval)
            except asyncio.CancelledError:
                return
            await self._write()

    async def _write(self) -> None:
        if not self._job_id:
            return
        try:
            await self._redis.hset(
                self.key,
                mapping={
                    "job_id": self._job_id,
                    "task_type": self._task_type,
                    "heartbeat_at": f"{float(self._clock()):.3f}",
                    "started_at": f"{self._started_at:.3f}",
                    "beats": str(self._beats + 1),
                    "consumer": self._consumer,
                },
            )
            await self._redis.pexpire(self.key, self._ttl_ms)
        except asyncio.CancelledError:
            raise
        except Exception as exc:  # noqa: BLE001 - 心跳失败只记日志，任务照跑
            logger.debug("job heartbeat write failed (id=%s): %s", self._job_id, str(exc)[:120])
            return
        self._beats += 1




async def read_heartbeat(redis: Any, job_id: str) -> HeartbeatInfo | None:
    if not job_id:
        return None
    key = heartbeat_key(job_id)
    try:
        raw = await redis.hgetall(key)
    except Exception as exc:  # noqa: BLE001 - 查询失败等于"不知道"，不等于"卡住"
        logger.debug("job heartbeat read failed (id=%s): %s", job_id, str(exc)[:120])
        return None
    return parse_heartbeat(key, raw or {})


async def scan_heartbeats(redis: Any, *, limit: int = 500) -> list[HeartbeatInfo]:
    pattern = heartbeat_pattern()
    found: list[HeartbeatInfo] = []
    try:
        async for key in redis.scan_iter(match=pattern, count=100):
            name = key.decode() if isinstance(key, (bytes, bytearray)) else str(key)
            try:
                raw = await redis.hgetall(name)
            except Exception as exc:  # noqa: BLE001 - 单条读失败不阻断整轮
                logger.debug("job heartbeat scan read failed (%s): %s", name, str(exc)[:120])
                continue
            info = parse_heartbeat(name, raw or {})
            if info is not None:
                found.append(info)
            if len(found) >= limit:
                break
    except Exception as exc:  # noqa: BLE001 - 扫描失败按"没看到任何记录"处理
        logger.debug("job heartbeat scan failed: %s", str(exc)[:120])
        return found
    return found


def _count_stale(task_type: str) -> None:
    try:
        from app.observability.metrics import QUEUE_JOB_STALE

        QUEUE_JOB_STALE.labels(task_type=task_type or "-").inc()
    except Exception:  # noqa: BLE001
        return


async def scan_stale_heartbeats(
    redis: Any,
    *,
    now: float | None = None,
    interval: float | None = None,
    multiplier: float | None = None,
    limit: int = 500,
    count_metric: bool = True,
) -> list[HeartbeatInfo]:
    stale: list[HeartbeatInfo] = []
    for info in await scan_heartbeats(redis, limit=limit):
        if not info.is_stale(now=now, interval=interval, multiplier=multiplier):
            continue
        stale.append(info)
        if count_metric:
            _count_stale(info.task_type)
        logger.warning(
            "job heartbeat stale: job=%s type=%s consumer=%s age=%.1fs (threshold=%.1fs)",
            info.job_id,
            info.task_type or "-",
            info.consumer or "-",
            info.age(now),
            stale_threshold(interval=interval, multiplier=multiplier),
        )
    return stale
