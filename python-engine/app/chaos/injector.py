from __future__ import annotations

import asyncio
import json
import logging
import time
from typing import Any

from app.config import settings
from app.redis_keys import rkey

logger = logging.getLogger(__name__)

SUPPORTED_TARGETS = frozenset({"engine", "gateway"})
MIDDLEWARE_FAULT_TYPES = frozenset({"latency", "error", "timeout"})

MAX_INJECT_MS = 10_000

ACTIVE_TTL_SECONDS = 5


def unsupported_reason(fault_type: str, target: str) -> str | None:
    if target not in SUPPORTED_TARGETS:
        return (
            f"target {target!r} is not wired for injection (supported: "
            f"{', '.join(sorted(SUPPORTED_TARGETS))}); "
            "llm/db/redis need instrumentation on their own call paths"
        )
    if fault_type not in MIDDLEWARE_FAULT_TYPES:
        return (
            f"fault_type {fault_type!r} cannot be applied on the request path "
            f"(supported: {', '.join(sorted(MIDDLEWARE_FAULT_TYPES))}); "
            "'resource' belongs in a dedicated tool, not a middleware"
        )
    return None


def _active_key(tenant_id: int) -> str:
    return rkey(f"chaos:active:{tenant_id}")


async def load_active_faults(tenant_id: int) -> list[dict[str, Any]]:
    if not settings.chaos_enabled or not tenant_id:
        return []

    key = _active_key(tenant_id)
    try:
        from app.redis_client import get_redis

        redis = await get_redis()
        cached = await redis.get(key)
        if cached:
            parsed: list[dict[str, Any]] = json.loads(cached)
            return parsed
    except Exception as e:  # noqa: BLE001 — 缓存不可用不影响主流程
        logger.debug("chaos: redis read failed (%s), falling back to db", e)

    try:
        from app.db import get_pool

        pool = get_pool()
        rows = await pool.fetch(
            """
            SELECT id, fault_type, target, duration_ms, intensity, config
              FROM ent_chaos_experiments
             WHERE tenant_id = $1 AND status IN ('pending', 'running')
            """,
            tenant_id,
        )
        faults = [
            {
                "id": r["id"],
                "fault_type": r["fault_type"],
                "target": r["target"],
                "duration_ms": r["duration_ms"],
                "intensity": r["intensity"],
                "config": json.loads(r["config"]) if isinstance(r["config"], str) else (r["config"] or {}),
            }
            for r in rows
        ]
    except Exception as e:  # noqa: BLE001 — 库不可用同样退回"不注入"
        logger.debug("chaos: db read failed (%s), not injecting", e)
        return []

    try:
        from app.redis_client import get_redis

        redis = await get_redis()
        await redis.set(key, json.dumps(faults), ex=ACTIVE_TTL_SECONDS)
    except Exception as e:  # noqa: BLE001
        logger.debug("chaos: redis backfill failed: %s", e)

    return faults


async def invalidate(tenant_id: int) -> None:
    if not tenant_id:
        return
    try:
        from app.redis_client import get_redis

        redis = await get_redis()
        await redis.delete(_active_key(tenant_id))
    except Exception as e:  # noqa: BLE001
        logger.debug("chaos: cache invalidate failed: %s", e)


def pick_fault(faults: list[dict[str, Any]], target: str) -> dict[str, Any] | None:
    for f in faults:
        if f.get("target") == target and unsupported_reason(
            str(f.get("fault_type", "")), target
        ) is None:
            return f
    return None


def _tenant_id_from_scope(scope: dict[str, Any]) -> int:
    from urllib.parse import parse_qs

    raw = scope.get("query_string", b"")
    if not raw:
        return 0
    try:
        params = parse_qs(raw.decode("latin-1"))
    except Exception:  # noqa: BLE001
        return 0
    values = params.get("tenant_id") or []
    if not values:
        return 0
    try:
        return int(values[0])
    except (TypeError, ValueError):
        return 0


class ChaosInjectionMiddleware:

    def __init__(self, app: Any) -> None:
        self.app = app

    async def __call__(self, scope: Any, receive: Any, send: Any) -> None:
        if scope.get("type") != "http" or not settings.chaos_enabled:
            await self.app(scope, receive, send)
            return

        tenant_id = _tenant_id_from_scope(scope)
        if not tenant_id:
            await self.app(scope, receive, send)
            return

        try:
            faults = await load_active_faults(tenant_id)
            fault = pick_fault(faults, "engine")
        except Exception as e:  # noqa: BLE001 — 注入器自身故障绝不阻断请求
            logger.warning("chaos: injection check failed, passing through: %s", e)
            fault = None

        if fault is None:
            await self.app(scope, receive, send)
            return

        fault_type = fault["fault_type"]
        budget_ms = min(int(fault.get("duration_ms") or 0), MAX_INJECT_MS)
        intensity = float(fault.get("intensity") or 0.5)

        if fault_type == "error":
            await self._send_error(scope, send, fault)
            return

        delay = budget_ms / 1000 * (intensity if fault_type == "latency" else 1.0)
        if delay > 0:
            logger.info(
                "chaos: injecting %s on %s for %.2fs (experiment=%s)",
                fault_type, scope.get("path"), delay, fault.get("id"),
            )
            await asyncio.sleep(delay)

        await self.app(scope, receive, send)

    @staticmethod
    async def _send_error(scope: Any, send: Any, fault: dict[str, Any]) -> None:
        code = int(fault.get("config", {}).get("error_code", 503))
        if not 400 <= code <= 599:
            code = 503
        logger.info(
            "chaos: injecting error %d on %s (experiment=%s)",
            code, scope.get("path"), fault.get("id"),
        )
        body = json.dumps(
            {
                "detail": "chaos experiment injected this failure",
                "chaos_experiment_id": fault.get("id"),
            }
        ).encode()
        await send(
            {
                "type": "http.response.start",
                "status": code,
                "headers": [
                    (b"content-type", b"application/json"),
                    (b"content-length", str(len(body)).encode()),
                    (b"x-chaos-injected", str(fault.get("id", "")).encode()),
                ],
            }
        )
        await send({"type": "http.response.body", "body": body})


def now_ms() -> float:
    return time.monotonic() * 1000
