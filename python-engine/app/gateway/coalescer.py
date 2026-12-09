from __future__ import annotations

import asyncio
import hashlib
import json
import logging
from typing import Any

logger = logging.getLogger(__name__)


class RequestCoalescer:

    def __init__(
        self,
        window_ms: int = 10,
        max_pending: int = 1000,
    ):
        self._window_ms = window_ms
        self._max_pending = max_pending
        self._pending: dict[str, asyncio.Future[Any]] = {}
        self._pending_count: int = 0
        self._lock = asyncio.Lock()
        self._stats: dict[str, Any] = {
            "total_requests": 0,
            "coalesced_requests": 0,
            "saved_calls": 0,
        }

    async def coalesce(
        self,
        prompt: str,
        callback: Any,
        **kwargs: Any,
    ) -> Any:
        self._stats["total_requests"] += 1

        key = self._compute_key(prompt, kwargs)

        future: asyncio.Future[Any] | None = None
        async with self._lock:
            if key in self._pending:
                self._stats["coalesced_requests"] += 1
                self._stats["saved_calls"] += 1
                future = self._pending[key]

        if future is not None:
            logger.debug("Coalescing request with key %s", key)
            return await future

        async with self._lock:
            if key in self._pending:
                future = self._pending[key]
            elif self._pending_count >= self._max_pending:
                logger.warning(
                    "Max pending requests reached, proceeding without coalescing"
                )
                return await callback(**kwargs)
            else:
                future = asyncio.get_running_loop().create_future()
                self._pending[key] = future
                self._pending_count += 1

        try:
            await asyncio.sleep(self._window_ms / 1000.0)

            result = await callback(**kwargs)

            if not future.done():
                future.set_result(result)

            return result

        except asyncio.CancelledError:
            if not future.done():
                future.cancel()
            raise
        except Exception as e:
            if not future.done():
                future.set_exception(e)
            raise

        finally:
            async with self._lock:
                if key in self._pending:
                    del self._pending[key]
                self._pending_count -= 1

    def _compute_key(self, prompt: str, kwargs: dict[str, Any]) -> str:
        kwargs_str = json.dumps(kwargs, sort_keys=True, ensure_ascii=False)
        key_str = f"{prompt}|{kwargs_str}"
        return hashlib.md5(key_str.encode("utf-8")).hexdigest()

    def get_stats(self) -> dict[str, Any]:
        stats = self._stats.copy()
        stats["pending_count"] = self._pending_count

        if stats["total_requests"] > 0:
            stats["coalesced_rate"] = (
                stats["coalesced_requests"] / stats["total_requests"]
            )
        else:
            stats["coalesced_rate"] = 0

        return stats


class PromptHasher:

    @staticmethod
    def hash(prompt: str, **kwargs: Any) -> str:
        normalized = prompt.strip().lower()

        parts = [normalized]
        for k in sorted(kwargs.keys()):
            if k in ("model", "temperature", "max_tokens"):
                parts.append(f"{k}={kwargs[k]}")

        content = "|".join(parts)
        return hashlib.sha256(content.encode()).hexdigest()[:16]

    @staticmethod
    def semantic_hash(embedding: list[float], prefix_dims: int = 64) -> str:
        prefix = embedding[:prefix_dims]

        quantized = [int(v * 1000) for v in prefix]

        content = ",".join(str(v) for v in quantized)
        return hashlib.sha256(content.encode()).hexdigest()[:16]
