from __future__ import annotations

import asyncio
import json
import logging
import time
from typing import Any

from app.middleware.privacy_middleware import is_no_retention
from app.redis_keys import rkey

logger = logging.getLogger(__name__)

TRACES_STREAM_TPL = rkey("chiron:traces:{}")


def get_tenant_stream(tenant_id: int) -> str:
    if not tenant_id:
        return TRACES_STREAM_TPL.format("anonymous")
    return TRACES_STREAM_TPL.format(tenant_id)


def _span_user_id(metadata: dict[str, Any] | None) -> str:
    if isinstance(metadata, dict):
        raw = metadata.get("user_id")
        if isinstance(raw, str) and raw.strip():
            return raw.strip()
    try:
        from app.tools.context import get_user_id

        return str(get_user_id() or "").strip()
    except Exception:  # noqa: BLE001 - 归属信息取不到不影响写 span 本身
        return ""


class TraceWriter:

    _instance: TraceWriter | None = None
    _redis: Any | None = None

    @classmethod
    async def get_instance(cls, redis_url: str | None = None) -> TraceWriter:
        if cls._instance is None:
            cls._instance = cls()
            from app.redis_client import get_redis

            try:
                cls._redis = await get_redis()
                await cls._redis.ping()
                logger.info("TraceWriter connected to Redis via unified client")
            except Exception as e:
                logger.warning(
                    "TraceWriter Redis ping failed: %s (traces will be lost)", e
                )
                cls._redis = None
        return cls._instance

    @classmethod
    async def close(cls) -> None:
        if cls._redis:
            await cls._redis.close()
            cls._redis = None
            cls._instance = None

    async def write_span(
        self,
        trace_id: str,
        span_name: str,
        duration_ms: int,
        metadata: dict[str, Any] | None = None,
        tenant_id: int | None = None,
        span_id: str = "",
        parent_span_id: str = "",
        kind: str = "",
    ) -> None:
        if is_no_retention():
            logger.debug("Privacy no_retention: skip trace span write: %s", span_name)
            return

        if self._redis is None:
            logger.debug(
                "TraceWriter disabled (Redis not available), skipping span: %s",
                span_name,
            )
            return

        try:
            stream = get_tenant_stream(tenant_id or 0)
            entry = {
                "trace_id": trace_id,
                "span_name": span_name,
                "duration_ms": str(duration_ms),
                "timestamp": str(time.time()),
                "tenant_id": tenant_id or "",
                "user_id": _span_user_id(metadata),
                "metadata": json.dumps(metadata or {}, ensure_ascii=False),
                "span_id": span_id or "",
                "parent_span_id": parent_span_id or "",
                "kind": kind or "",
            }
            await self._redis.xadd(stream, entry, maxlen=10000, approximate=True)
        except Exception as e:
            logger.warning(
                "TraceWriter failed to write span (tenant=%s): %s", tenant_id, e
            )

    async def write_batch(self, spans: list[dict[str, Any]]) -> None:
        if not spans:
            return

        if is_no_retention():
            logger.debug(
                "Privacy no_retention: skip trace batch write (%d spans)", len(spans)
            )
            return

        if self._redis is None:
            return

        try:
            entries = []
            for s in spans:
                entry = {
                    "trace_id": s["trace_id"],
                    "span_name": s["span_name"],
                    "duration_ms": str(s["duration_ms"]),
                    "timestamp": str(time.time()),
                    "user_id": _span_user_id(s.get("metadata")),
                    "metadata": json.dumps(s.get("metadata", {}), ensure_ascii=False),
                    "span_id": str(s.get("span_id", "") or ""),
                    "parent_span_id": str(s.get("parent_span_id", "") or ""),
                    "kind": str(s.get("kind", "") or ""),
                }
                entries.append(entry)

            pipeline = self._redis.pipeline(transaction=False)
            for span, entry in zip(spans, entries, strict=False):
                from app.tools.context import to_tenant_int

                stream = get_tenant_stream(to_tenant_int(span.get("tenant_id")))
                pipeline.xadd(stream, entry, maxlen=10000, approximate=True)
            await pipeline.execute()

            logger.debug("TraceWriter wrote %d spans to Redis", len(entries))
        except Exception as e:
            logger.warning("TraceWriter batch write failed: %s", e)



_trace_writer: TraceWriter | None = None
_write_lock = asyncio.Lock()


async def record_span(
    trace_id: str,
    span_name: str,
    duration_ms: int,
    metadata: dict[str, Any] | None = None,
    tenant_id: int | None = None,
    redis_url: str | None = None,
    span_id: str = "",
    parent_span_id: str = "",
    kind: str = "",
) -> None:
    global _trace_writer

    if _trace_writer is None:
        async with _write_lock:
            if _trace_writer is None:
                _trace_writer = await TraceWriter.get_instance(redis_url)

    await _trace_writer.write_span(
        trace_id,
        span_name,
        duration_ms,
        metadata,
        tenant_id,
        span_id=span_id,
        parent_span_id=parent_span_id,
        kind=kind,
    )
