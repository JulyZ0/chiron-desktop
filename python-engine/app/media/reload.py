from __future__ import annotations

import asyncio
import json
import logging

logger = logging.getLogger(__name__)

SETTINGS_CHANGED_CHANNEL = "chiron:settings:changed"

STORAGE_CATEGORY = "storage"

RECONNECT_DELAY_SECONDS = 5.0


def apply_storage_config(config: dict[str, object] | None) -> bool:
    if not config:
        return False
    from app.media.store import set_store, store_from_config

    try:
        store = store_from_config(dict(config))
    except Exception as exc:  # noqa: BLE001 - 坏配置不能拖垮监听循环
        logger.warning("storage config invalid; keeping current media backend: %s", exc)
        return False
    set_store(store)
    logger.info(
        "media backend hot-switched from settings: backend=%s bucket=%s",
        config.get("backend"),
        config.get("s3_bucket") or "-",
    )
    return True


def _handle_message(raw: object) -> None:
    try:
        payload = json.loads(raw if isinstance(raw, str) else str(raw))
    except Exception:
        logger.warning("settings broadcast unmarshal failed")
        return
    if not isinstance(payload, dict):
        return
    if payload.get("category") != STORAGE_CATEGORY:
        return
    cfg = payload.get("config")
    apply_storage_config(cfg if isinstance(cfg, dict) else None)


async def listen_for_storage_changes() -> None:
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
            logger.info("storage settings listener subscribed: %s", channel)
            async for message in pubsub.listen():
                if message.get("type") != "message":
                    continue
                _handle_message(message.get("data"))
        except asyncio.CancelledError:
            raise
        except Exception as exc:  # noqa: BLE001 - 订阅断了要能自己回来
            logger.warning("storage settings listener error, retrying: %s", exc)
            await asyncio.sleep(RECONNECT_DELAY_SECONDS)
        finally:
            if pubsub is not None:
                try:
                    await aclose_pubsub(pubsub)
                except Exception:  # noqa: BLE001 - 关连接失败不该盖住上面的异常
                    logger.debug("storage pubsub close failed", exc_info=True)
