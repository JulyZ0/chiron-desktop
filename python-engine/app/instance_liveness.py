from __future__ import annotations

import asyncio
import logging
import time
from collections.abc import Iterable
from typing import Any

from app.redis_keys import rkey

logger = logging.getLogger(__name__)

ALIVE_TTL_SECONDS = 60
ALIVE_INTERVAL_SECONDS = 20
ALIVE_PROBE_CACHE_SECONDS = 10

ALIVE_KEY_PREFIX = "engine:alive:"


def alive_key(instance_id: str) -> str:
    return rkey(ALIVE_KEY_PREFIX) + instance_id


class InstanceLiveness:

    def __init__(self, redis: Any = None, instance_id: str = "") -> None:
        self._redis = redis
        self._instance_id = instance_id
        self._task: asyncio.Task[Any] | None = None
        self._started = False

    @property
    def redis(self) -> Any:
        return self._redis

    @property
    def instance_id(self) -> str:
        return self._instance_id

    @property
    def started(self) -> bool:
        return self._started

    async def start(self) -> bool:
        if self._task is not None:
            return True
        if self._redis is None:
            self._redis = await _connect()
        if self._redis is None or not self._instance_id:
            logger.info(
                "instance liveness NOT started (redis=%s instance_id=%s)："
                "线账的死预留清扫将保持禁用，崩溃实例的预留只能等自然到期",
                self._redis is not None, bool(self._instance_id),
            )
            return False
        if not await self._publish():
            return False
        self._started = True
        _activate(self)
        self._task = asyncio.create_task(self._loop())
        return True

    async def stop(self) -> None:
        if self._task is not None:
            self._task.cancel()
            try:
                await self._task
            except asyncio.CancelledError:
                pass
            except Exception:  # noqa: BLE001 - 续期循环的异常不该阻断关机
                pass
            self._task = None
        if _ACTIVE is self:
            _deactivate(self)
        self._started = False
        if self._redis is not None:
            try:
                await self._redis.delete(alive_key(self._instance_id))
            except Exception as exc:  # noqa: BLE001
                logger.debug("instance liveness deregister failed: %s", str(exc)[:160])

    async def _loop(self) -> None:
        try:
            while True:
                await asyncio.sleep(ALIVE_INTERVAL_SECONDS)
                if self._redis is None:
                    self._redis = await _connect()
                    if self._redis is None:
                        return
                await self._publish()
        except asyncio.CancelledError:
            raise
        except Exception as exc:  # noqa: BLE001 - 心跳失败不该拖垮引擎
            logger.warning("instance liveness heartbeat loop stopped: %s", str(exc)[:160])
        finally:
            if _ACTIVE is self:
                _deactivate(self)
            self._started = False

    async def _publish(self) -> bool:
        try:
            await self._redis.set(
                alive_key(self._instance_id), str(int(time.time())), ex=ALIVE_TTL_SECONDS
            )
            return True
        except Exception as exc:  # noqa: BLE001
            logger.warning(
                "instance liveness heartbeat write failed: %s（线账的死预留清扫保持禁用）",
                str(exc)[:160],
            )
            return False


_ACTIVE: InstanceLiveness | None = None


def _activate(hb: InstanceLiveness) -> None:
    global _ACTIVE
    _ACTIVE = hb


def _deactivate(hb: InstanceLiveness) -> None:
    global _ACTIVE
    if _ACTIVE is hb:
        _ACTIVE = None


def participates() -> bool:
    return _ACTIVE is not None and _ACTIVE.started


def self_id() -> str:
    return _ACTIVE.instance_id if _ACTIVE is not None else ""


async def _connect() -> Any:
    from app.redis_client import get_redis

    try:
        return await get_redis()
    except Exception as exc:  # noqa: BLE001 - 没配 Redis 是正常部署形态
        logger.debug("instance liveness redis unavailable: %s", str(exc)[:160])
        return None


_PROBE_CACHE: dict[str, float] = {}


async def holders_alive(holders: Iterable[str]) -> dict[str, bool]:
    hb = _ACTIVE
    if hb is None or hb.redis is None:
        return {}
    redis = hb.redis
    mine = self_id()
    now = time.monotonic()
    out: dict[str, bool] = {}
    for holder in holders:
        if not holder:
            continue
        if holder == mine:
            out[holder] = True
            continue
        cached = _PROBE_CACHE.get(holder)
        if cached is not None and cached > now:
            out[holder] = True
            continue
        try:
            alive = bool(await redis.exists(alive_key(holder)))
        except Exception as exc:  # noqa: BLE001 - 问不出来就当活着（不清扫）
            logger.debug("liveness probe failed for %s: %s", holder, str(exc)[:160])
            out[holder] = True
            continue
        out[holder] = alive
        if alive:
            _PROBE_CACHE[holder] = now + ALIVE_PROBE_CACHE_SECONDS
        else:
            _PROBE_CACHE.pop(holder, None)
    return out
