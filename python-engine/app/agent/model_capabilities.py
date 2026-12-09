from __future__ import annotations

import logging
import time

logger = logging.getLogger(__name__)

CAPABILITY_TTL_SECONDS = 300

_cache: dict[str, tuple[bool, float]] = {}

_VISION_HINTS: tuple[str, ...] = (
    "-vision",
    "vision-",
    "gpt-4o",
    "gpt-4.1",
    "gpt-5",
    "claude-3",
    "claude-4",
    "gemini",
    "glm-4v",
    "glm-5v",
    "qwen-vl",
    "qwen2-vl",
    "qwen3-vl",
    "llava",
    "internvl",
    "pixtral",
    "minicpm-v",
)




def cached_supports_vision(model: str) -> bool | None:
    hit = _cache.get(model)
    if hit is None or time.time() - hit[1] >= CAPABILITY_TTL_SECONDS:
        return None
    return hit[0]


def remember_supports_vision(model: str, supported: bool) -> None:
    if model:
        _cache[model] = (supported, time.time())


def record_vision_refusal(model: str) -> None:
    if not model:
        return
    if _cache.get(model, (True, 0.0))[0]:
        logger.info(
            "model %s refused an image input; treating it as vision-less for %ds",
            model,
            CAPABILITY_TTL_SECONDS,
        )
    remember_supports_vision(model, False)


def clear_cache() -> None:
    _cache.clear()


async def supports_vision(model: str) -> bool:
    if not model:
        return False
    hit = cached_supports_vision(model)
    if hit is not None:
        return hit
    remember_supports_vision(model, True)
    return True
