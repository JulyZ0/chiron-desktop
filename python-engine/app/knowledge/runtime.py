from __future__ import annotations

import logging
from typing import Any

from app.config import settings

logger = logging.getLogger(__name__)

MODE_LOCAL = "local"
MODE_REMOTE = "remote"

MODES: tuple[str, ...] = (MODE_LOCAL, MODE_REMOTE)

_BOOTSTRAP_URL = str(getattr(settings, "knowledge_service_url", "") or "").rstrip("/")

_current_mode = MODE_LOCAL


def normalize_mode(raw: object) -> str:
    value = str(raw or "").strip().lower()
    if value in MODES:
        return value
    return MODE_LOCAL


def is_known_mode(raw: object) -> bool:
    return str(raw or "").strip().lower() in MODES


def bootstrap_url() -> str:
    return _BOOTSTRAP_URL


def current_url() -> str:
    return str(getattr(settings, "knowledge_service_url", "") or "").rstrip("/")


def current_mode() -> str:
    return _current_mode


def _resolve(mode: str, service_url: str) -> str:
    if mode == MODE_LOCAL:
        return _BOOTSTRAP_URL
    return service_url.strip().rstrip("/")


def apply(config: dict[str, Any] | None) -> bool:
    global _current_mode

    if not config:
        return False
    raw_mode = config.get("mode")
    if not is_known_mode(raw_mode):
        logger.warning("knowledge runtime: unknown mode %r; keeping current", raw_mode)
        return False

    mode = normalize_mode(raw_mode)
    service_url = str(config.get("service_url") or "")
    if mode == MODE_REMOTE and not service_url.strip():
        logger.warning(
            "knowledge runtime: remote mode without service_url; keeping current url"
        )
        return False

    url = _resolve(mode, service_url)
    previous = current_url()
    _current_mode = mode
    settings.knowledge_service_url = url
    if url != previous:
        logger.info(
            "knowledge runtime: index service switched (%s -> %s) mode=%s",
            previous or "-",
            url or "-",
            mode,
        )
    return True


def state() -> dict[str, Any]:
    url = current_url()
    return {
        "mode": _current_mode,
        "service_url": url,
        "bootstrap_url": _BOOTSTRAP_URL,
        "using_bootstrap": bool(_BOOTSTRAP_URL) and url == _BOOTSTRAP_URL,
    }


async def hydrate() -> bool:
    from app.config import settings as _settings

    if not str(getattr(_settings, "internal_token", "") or ""):
        return False

    import json
    import urllib.request

    base = str(getattr(_settings, "gateway_internal_url", "") or "").rstrip("/")
    if not base:
        return False
    url = f"{base}/v1/internal/knowledge-config"
    try:
        req = urllib.request.Request(
            url, headers={"X-Internal-Token": str(_settings.internal_token)}
        )
        with urllib.request.urlopen(req, timeout=2) as resp:
            payload = json.loads(resp.read().decode())
    except Exception as exc:  # noqa: BLE001 - 拉不到就用启动值，不阻断
        logger.debug("knowledge runtime hydrate failed: %s", exc)
        return False

    data = payload.get("data", payload) if isinstance(payload, dict) else {}
    if not isinstance(data, dict) or not data:
        return False
    return apply(data)


SETTINGS_CHANGED_CHANNEL = "chiron:settings:changed"

KNOWLEDGE_CATEGORY = "knowledge"

RECONNECT_DELAY_SECONDS = 5.0


async def listen_for_changes() -> None:
    import asyncio
    import json

    await hydrate()

    from app.redis_keys import rkey

    channel = rkey(SETTINGS_CHANGED_CHANNEL)
    while True:
        pubsub = None
        try:
            from app.redis_client import aclose_pubsub, get_redis

            redis = await get_redis()
            if redis is None:
                await asyncio.sleep(RECONNECT_DELAY_SECONDS)
                continue
            pubsub = redis.pubsub()
            await pubsub.subscribe(channel)
            logger.info("knowledge settings listener subscribed: %s", channel)
            async for message in pubsub.listen():
                if message.get("type") != "message":
                    continue
                raw = message.get("data")
                try:
                    payload = json.loads(raw if isinstance(raw, str) else str(raw))
                except Exception:
                    logger.warning("knowledge settings broadcast unmarshal failed")
                    continue
                if not isinstance(payload, dict):
                    continue
                if payload.get("category") != KNOWLEDGE_CATEGORY:
                    continue
                cfg = payload.get("config")
                apply(cfg if isinstance(cfg, dict) else None)
        except asyncio.CancelledError:
            raise
        except Exception as exc:  # noqa: BLE001 - 订阅断了要能自己回来
            logger.warning("knowledge settings listener error, retrying: %s", exc)
            await asyncio.sleep(RECONNECT_DELAY_SECONDS)
        finally:
            if pubsub is not None:
                try:
                    await aclose_pubsub(pubsub)
                except Exception:  # noqa: BLE001 - 关连接失败不该盖住上面的异常
                    logger.debug("knowledge pubsub close failed", exc_info=True)

