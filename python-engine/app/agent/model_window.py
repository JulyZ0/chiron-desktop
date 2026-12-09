from __future__ import annotations

import json
import logging
import time
from typing import Any

logger = logging.getLogger(__name__)

WINDOW_CACHE_TTL_SECONDS = 300
DEFAULT_CONTEXT_WINDOW = 65536
DEFAULT_MAX_OUTPUT_TOKENS = 0
MIN_MAX_OUTPUT_TOKENS = 256
COMPACT_TRIGGER_RATIO = 0.85
COMPACT_KEEP_RATIO = 0.10

_cache: dict[str, tuple[int, float]] = {}
_max_output_cache: dict[str, tuple[int | None, float]] = {}


async def context_window(model: str) -> int:
    if not model:
        return DEFAULT_CONTEXT_WINDOW
    now = time.time()
    hit = _cache.get(model)
    if hit is not None and now - hit[1] < WINDOW_CACHE_TTL_SECONDS:
        return hit[0]

    window = await _query_window(model)
    _cache[model] = (window, now)
    return window


def cached_window(model: str) -> int | None:
    hit = _cache.get(model)
    if hit is None:
        return None
    if time.time() - hit[1] >= WINDOW_CACHE_TTL_SECONDS:
        return None
    return hit[0]


def remember_window(model: str, window: int) -> None:
    if model and window > 0:
        _cache[model] = (window, time.time())


async def max_output_tokens(model: str, *, fallback: int = DEFAULT_MAX_OUTPUT_TOKENS) -> int:
    if not model:
        return fallback
    now = time.time()
    hit = _max_output_cache.get(model)
    if hit is not None and now - hit[1] < WINDOW_CACHE_TTL_SECONDS:
        return hit[0] if hit[0] is not None else fallback

    value = await _query_max_output(model)
    _max_output_cache[model] = (value, now)
    return value if value is not None else fallback


def remember_max_output(model: str, value: int) -> None:
    if model and value > 0:
        _max_output_cache[model] = (value, time.time())


def clear_cache() -> None:
    _cache.clear()
    _max_output_cache.clear()


async def _query_window(model: str) -> int:
    try:
        from app.db import get_pool

        pool = get_pool()
        if pool is None:
            return DEFAULT_CONTEXT_WINDOW
        row = await pool.fetchrow(
            """
            SELECT context_window
              FROM llm_models
             WHERE name = $1 AND enabled IS NOT FALSE
             ORDER BY updated_at DESC NULLS LAST
             LIMIT 1
            """,
            model,
        )
        value = row["context_window"] if row is not None else None
        if value and int(value) > 0:
            return int(value)
    except Exception as exc:  # noqa: BLE001 — 查不到就用回落值
        logger.debug("context window lookup failed (%s): %s", model, exc)
    return DEFAULT_CONTEXT_WINDOW


async def _query_max_output(model: str) -> int | None:
    try:
        from app.db import get_pool

        pool = get_pool()
        if pool is None:
            return None
        row = await pool.fetchrow(
            """
            SELECT max_output_tokens
              FROM llm_models
             WHERE name = $1 AND enabled IS NOT FALSE
             ORDER BY updated_at DESC NULLS LAST
             LIMIT 1
            """,
            model,
        )
        value = row["max_output_tokens"] if row is not None else None
        if value and int(value) >= MIN_MAX_OUTPUT_TOKENS:
            return int(value)
    except Exception as exc:  # noqa: BLE001 — 查不到就按未知处理
        logger.debug("max_output_tokens lookup failed (%s): %s", model, exc)
    return None


class TokenEstimator:

    SMOOTHING = 0.3
    CHARS_PER_TOKEN = 4.0
    MIN_OBSERVED_SCALE = 0.1
    MAX_OBSERVED_SCALE = 10.0

    def __init__(self) -> None:
        self._scales: dict[str, float] = {}

    @staticmethod
    def _chars(messages: list[dict[str, Any]]) -> int:
        total = 0
        for message in messages:
            try:
                total += len(json.dumps(message, ensure_ascii=False))
            except (TypeError, ValueError):
                total += len(str(message))
        return total

    def estimate(self, messages: list[dict[str, Any]], *, model: str) -> int:
        return int(self._chars(messages) / self.CHARS_PER_TOKEN * self.scale(model))

    def calibrate(
        self, messages: list[dict[str, Any]], *, model: str, actual_input_tokens: int
    ) -> None:
        chars = self._chars(messages)
        if actual_input_tokens <= 0 or chars <= 0:
            return
        observed = actual_input_tokens / (chars / self.CHARS_PER_TOKEN)
        if not (self.MIN_OBSERVED_SCALE <= observed <= self.MAX_OBSERVED_SCALE):
            logger.debug(
                "token scale observation out of range (model=%s observed=%.2f)", model, observed
            )
            return
        current = self._scales.get(model, 1.0)
        self._scales[model] = current * (1 - self.SMOOTHING) + observed * self.SMOOTHING

    def scale(self, model: str) -> float:
        return self._scales.get(model, 1.0)


_IMAGE_TOKENS_DIVISOR = 750


def image_tokens(messages: list[dict[str, Any]]) -> int:
    from app.media.image_fit import MAX_DIM

    total = 0
    for url in _iter_image_urls(messages):
        size = _image_size(url)
        if size is None:
            total += (MAX_DIM * MAX_DIM + _IMAGE_TOKENS_DIVISOR - 1) // _IMAGE_TOKENS_DIVISOR
            continue
        width, height = size
        total += (width * height + _IMAGE_TOKENS_DIVISOR - 1) // _IMAGE_TOKENS_DIVISOR
    return total


def _iter_image_urls(messages: list[dict[str, Any]]) -> list[str]:
    urls: list[str] = []
    for message in messages:
        content = message.get("content")
        if not isinstance(content, list):
            continue
        for part in content:
            if not isinstance(part, dict):
                continue
            image = part.get("image_url")
            url = image.get("url") if isinstance(image, dict) else None
            if isinstance(url, str) and url:
                urls.append(url)
    return urls


def _image_size(url: str) -> tuple[int, int] | None:
    if not url.startswith("data:"):
        return None
    _, _, payload = url.partition(";base64,")
    if not payload:
        return None
    try:
        import base64
        import io

        from PIL import Image

        head = base64.b64decode(payload[: 96 * 1024], validate=False)
        with Image.open(io.BytesIO(head)) as image:
            return int(image.size[0]), int(image.size[1])
    except Exception:  # noqa: BLE001 - 读不出头不是错误，按最大尺寸估
        return None


_estimator = TokenEstimator()


def estimator() -> TokenEstimator:
    return _estimator
