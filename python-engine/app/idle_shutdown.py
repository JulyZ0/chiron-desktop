from __future__ import annotations

import asyncio
import logging
import os
import time
from typing import Any

logger = logging.getLogger(__name__)

IDLE_EXIT_CODE = 75

_IGNORED_PREFIXES = ("/healthz", "/readyz", "/metrics", "/info", "/docs", "/openapi.json")

_last_activity = time.monotonic()
_active_requests = 0


def touch() -> None:
    global _last_activity
    _last_activity = time.monotonic()


class IdleTrackingMiddleware:

    def __init__(self, app: Any) -> None:
        self.app = app

    async def __call__(self, scope: dict[str, Any], receive: Any, send: Any) -> None:
        if scope.get("type") != "http":
            await self.app(scope, receive, send)
            return
        path = str(scope.get("path") or "")
        if path.startswith(_IGNORED_PREFIXES):
            await self.app(scope, receive, send)
            return
        global _active_requests
        _active_requests += 1
        try:
            await self.app(scope, receive, send)
        finally:
            _active_requests -= 1
            touch()


async def idle_shutdown_watch(
    threshold_seconds: int,
    poll_seconds: int = 60,
    busy_probe: Any = None,
) -> None:
    if threshold_seconds <= 0:
        return
    logger.info("idle shutdown enabled: %ss", threshold_seconds)
    while True:
        await asyncio.sleep(poll_seconds)
        if busy_probe is not None:
            try:
                if busy_probe():
                    touch()
                    continue
            except Exception as exc:  # noqa: BLE001 - 探针坏了不该导致误杀
                logger.warning("idle busy probe failed, treating as busy: %s", exc)
                touch()
                continue
        idle = time.monotonic() - _last_activity
        if _active_requests == 0 and idle >= threshold_seconds:
            logger.info("engine replica idle for %.0fs; shutting down", idle)
            os._exit(IDLE_EXIT_CODE)
            return
