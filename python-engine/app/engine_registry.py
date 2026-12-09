from __future__ import annotations

import asyncio
import json
import logging
import time
from typing import Any

logger = logging.getLogger(__name__)

REG_TTL_SECONDS = 60
REG_INTERVAL_SECONDS = 20


class EngineRegistry:

    def __init__(
        self,
        redis: Any,
        instance_id: str,
        advertise_url: str,
        version: str = "3.0.0",
    ) -> None:
        self._redis = redis
        self._instance_id = instance_id
        self._advertise_url = advertise_url.strip().rstrip("/")
        self._version = version
        self._task: asyncio.Task[None] | None = None
        self._started_at = time.time()

    @property
    def enabled(self) -> bool:
        return bool(self._redis and self._advertise_url)

    async def start(self) -> None:
        if not self.enabled:
            logger.info(
                "engine registry disabled: advertise_url=%r redis=%r",
                self._advertise_url,
                self._redis is not None,
            )
            return
        self._task = asyncio.create_task(self._loop())
        logger.info("engine registry started: %s", self._advertise_url)

    async def stop(self) -> None:
        if self._task is None:
            return
        self._task.cancel()
        try:
            await self._task
        except asyncio.CancelledError:
            pass
        self._task = None

    async def _loop(self) -> None:
        from app.redis_keys import rkey

        key = rkey("engine:instance:") + self._instance_id
        try:
            while True:
                await self._publish(key)
                await asyncio.sleep(REG_INTERVAL_SECONDS)
        except asyncio.CancelledError:
            try:
                await self._redis.delete(key)
            except Exception as exc:  # noqa: BLE001
                logger.debug("engine registry deregister failed: %s", exc)
            raise
        except Exception as exc:  # noqa: BLE001 - 注册失败不阻断引擎运行
            logger.warning("engine registry loop failed: %s", exc)

    async def _publish(self, key: str) -> None:
        payload = {
            "url": self._advertise_url,
            "version": self._version,
            "last_seen": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
            "instance_id": self._instance_id,
            "started_at": int(self._started_at),
        }
        try:
            payload.update(self._runtime_stats())
        except Exception:  # noqa: BLE001 - 观测失败不得中断注册
            logger.debug("engine registry runtime stats failed", exc_info=True)
        try:
            await self._redis.set(key, json.dumps(payload), ex=REG_TTL_SECONDS)
        except Exception as exc:  # noqa: BLE001
            logger.debug("engine registry heartbeat failed: %s", exc)

    def _runtime_stats(self) -> dict[str, Any]:
        try:
            from app.observability.metrics import get_active_requests, get_process_resources

            cpu, memory_mb = get_process_resources()
            return {
                "active_tasks": int(get_active_requests()),
                "cpu_percent": round(float(cpu), 2),
                "memory_mb": round(float(memory_mb), 2),
            }
        except Exception:  # noqa: BLE001
            return {}
