from __future__ import annotations

import json
import logging
from typing import Any

from app.observability.metrics import SUBAGENT_PERSIST_FAILED
from app.redis_keys import rkey

logger = logging.getLogger(__name__)

DEFAULT_TTL = 3600
DEFAULT_MAX_EVENTS = 500


class SubagentRuntimeCache:

    def __init__(
        self, redis: Any = None, *, ttl: int = DEFAULT_TTL, max_events: int = DEFAULT_MAX_EVENTS
    ) -> None:
        self._redis = redis
        self._ttl = ttl
        self._max_events = max_events
        self._broken = False

    @property
    def available(self) -> bool:
        return self._redis is not None and not self._broken


    @staticmethod
    def key_run(tenant: str, run_id: str) -> str:
        return rkey(f"subagent:{tenant}:run:{run_id}")

    @staticmethod
    def key_events(tenant: str, run_id: str) -> str:
        return rkey(f"subagent:{tenant}:ev:{run_id}")

    @staticmethod
    def key_children(tenant: str, parent_run_id: str) -> str:
        return rkey(f"subagent:{tenant}:children:{parent_run_id}")

    @staticmethod
    def key_tree(tenant: str, root_session_id: str) -> str:
        return rkey(f"subagent:{tenant}:tree:{root_session_id}")


    async def start_run(
        self,
        *,
        run_id: str,
        tenant: str,
        root_session_id: str,
        parent_run_id: str = "",
        depth: int = 1,
        profile: str = "",
        task: str = "",
        status: str = "running",
    ) -> None:
        if not self.available:
            return
        summary = {"run_id": run_id, "status": status, "depth": depth,
                   "parent_run_id": parent_run_id, "profile": profile,
                   "task": (task or "")[:200]}
        try:
            pipe = self._redis.pipeline()
            pipe.hset(self.key_run(tenant, run_id), mapping={
                "run_id": run_id,
                "status": status,
                "depth": str(depth),
                "parent_run_id": parent_run_id,
                "profile": profile,
            })
            pipe.expire(self.key_run(tenant, run_id), self._ttl)
            pipe.hset(self.key_tree(tenant, root_session_id), run_id, json.dumps(summary, ensure_ascii=False))
            pipe.expire(self.key_tree(tenant, root_session_id), self._ttl)
            parent_key = self.key_children(tenant, parent_run_id or root_session_id)
            pipe.sadd(parent_key, run_id)
            pipe.expire(parent_key, self._ttl)
            await pipe.execute()
        except Exception as exc:  # noqa: BLE001 - 缓存失败不影响执行
            self._degrade("start_run", exc)

    async def push_event(self, *, run_id: str, tenant: str, payload: dict[str, Any]) -> None:
        if not self.available:
            return
        try:
            key = self.key_events(tenant, run_id)
            await self._redis.xadd(
                key,
                {"data": json.dumps(payload, ensure_ascii=False)},
                maxlen=self._max_events,
                approximate=True,
            )
            await self._redis.expire(key, self._ttl)
        except Exception as exc:  # noqa: BLE001
            self._degrade("push_event", exc)

    async def publish_live_event(self, *, payload: dict[str, Any]) -> None:
        if not self.available:
            return
        try:
            await self._redis.publish(
                rkey("subagent:events"), json.dumps(payload, ensure_ascii=False)
            )
        except Exception as exc:  # noqa: BLE001 - 广播失败绝不能影响子 Agent
            self._degrade("publish_live_event", exc)

    async def update_status(
        self,
        *,
        run_id: str,
        tenant: str,
        status: str,
        summary: str = "",
        usage: dict[str, Any] | None = None,
        result_ref: str = "",
    ) -> None:
        if not self.available:
            return
        mapping: dict[str, Any] = {"status": status}
        if summary:
            mapping["summary"] = summary[:4000]
        if usage:
            mapping["usage"] = json.dumps(usage, ensure_ascii=False)
        if result_ref:
            mapping["result_ref"] = result_ref
        try:
            key = self.key_run(tenant, run_id)
            await self._redis.hset(key, mapping=mapping)
            await self._redis.expire(key, self._ttl)
        except Exception as exc:  # noqa: BLE001
            self._degrade("update_status", exc)

    async def update_tree_summary(
        self,
        *,
        tenant: str,
        root_session_id: str,
        run_id: str,
        summary: str,
        status: str,
        depth: int,
        parent_run_id: str = "",
        profile: str = "",
        usage: dict[str, Any] | None = None,
    ) -> None:
        if not self.available:
            return
        item = {
            "run_id": run_id, "status": status, "depth": depth,
            "parent_run_id": parent_run_id, "profile": profile,
            "summary": (summary or "")[:1000],
        }
        if usage:
            item["usage"] = usage
        try:
            key = self.key_tree(tenant, root_session_id)
            await self._redis.hset(key, run_id, json.dumps(item, ensure_ascii=False))
            await self._redis.expire(key, self._ttl)
        except Exception as exc:  # noqa: BLE001
            self._degrade("update_tree_summary", exc)


    def _degrade(self, where: str, exc: Exception) -> None:
        message = str(exc)
        SUBAGENT_PERSIST_FAILED.labels(component="redis", op=where).inc()
        if not self._broken:
            logger.warning("subagent 运行期缓存不可用（%s）: %s —— 本次运行仅落 PG", where, message[:200])
        self._broken = True


async def get_runtime_cache() -> SubagentRuntimeCache | None:
    try:
        from app.redis_client import get_redis

        redis = await get_redis()
    except Exception as exc:  # noqa: BLE001
        logger.debug("subagent runtime cache 初始化失败: %s", str(exc)[:160])
        return None
    if redis is None:
        return None
    return SubagentRuntimeCache(redis)
