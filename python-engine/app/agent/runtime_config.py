from __future__ import annotations

import logging
from typing import Any

from app.config import settings

logger = logging.getLogger(__name__)

SETTINGS_CHANGED_CHANNEL = "chiron:settings:changed"

AGENT_CATEGORY = "agent"

RECONNECT_DELAY_SECONDS = 5.0

PLAN_APPROVAL_NEVER = "never"
PLAN_APPROVAL_ALWAYS = "always"
PLAN_APPROVALS: tuple[str, ...] = (PLAN_APPROVAL_NEVER, PLAN_APPROVAL_ALWAYS)

NARRATION_OFF = "off"
NARRATION_BRIEF = "brief"
NARRATION_DETAILED = "detailed"
NARRATIONS: tuple[str, ...] = (NARRATION_OFF, NARRATION_BRIEF, NARRATION_DETAILED)

_FIELD_MAP: dict[str, str] = {
    "plan_approval": "agent_plan_approval",
    "interaction_wait_seconds": "agent_interaction_wait_seconds",
    "narration": "agent_narration",
    "no_progress_notice": "agent_no_progress_notice",
    "no_progress_threshold": "agent_no_progress_threshold",
    "token_window_ratio": "agent_token_window_ratio",
}


def _coerce_choice(raw: object, allowed: tuple[str, ...]) -> str | None:
    value = str(raw or "").strip().lower()
    return value if value in allowed else None


def _coerce_bool(raw: object) -> bool | None:
    if isinstance(raw, bool):
        return raw
    if isinstance(raw, (int, float)):
        return bool(raw)
    text = str(raw or "").strip().lower()
    if text in {"true", "1", "yes", "on"}:
        return True
    if text in {"false", "0", "no", "off"}:
        return False
    return None


def _coerce_int(raw: object, *, lo: int, hi: int) -> int | None:
    if not isinstance(raw, (str, int, float)):
        return None
    try:
        value = int(raw)
    except (TypeError, ValueError):
        return None
    if value < lo or value > hi:
        return None
    return value


def _coerce_float(raw: object, *, lo: float, hi: float) -> float | None:
    try:
        value = float(raw)  # type: ignore[arg-type]
    except (TypeError, ValueError):
        return None
    if value < lo or value > hi:
        return None
    return value


def apply(config: dict[str, Any] | None) -> bool:
    if not isinstance(config, dict) or not config:
        return False

    applied: list[str] = []
    rejected: list[str] = []

    for key, field in _FIELD_MAP.items():
        if key not in config:
            continue
        raw = config[key]
        if raw is None:
            continue

        value: Any = None
        if key == "plan_approval":
            value = _coerce_choice(raw, PLAN_APPROVALS)
        elif key == "narration":
            value = _coerce_choice(raw, NARRATIONS)
        elif key == "no_progress_notice":
            value = _coerce_bool(raw)
        elif key == "no_progress_threshold":
            value = _coerce_int(raw, lo=0, hi=100)
        elif key == "token_window_ratio":
            value = _coerce_float(raw, lo=0.5, hi=100.0)
        elif key == "interaction_wait_seconds":
            value = _coerce_float(raw, lo=1.0, hi=24 * 3600.0)

        if value is None:
            rejected.append(key)
            continue
        setattr(settings, field, value)
        applied.append(key)

    if rejected:
        logger.warning(
            "agent runtime config: rejected invalid values for %s (keeping current)",
            ", ".join(rejected),
        )
    if not applied:
        return False

    logger.info("agent runtime config applied: %s", ", ".join(applied))
    return True


def state() -> dict[str, Any]:
    return {
        "plan_approval": str(getattr(settings, "agent_plan_approval", PLAN_APPROVAL_NEVER)),
        "interaction_wait_seconds": float(
            getattr(settings, "agent_interaction_wait_seconds", 240.0)
        ),
        "narration": str(getattr(settings, "agent_narration", NARRATION_OFF)),
        "no_progress_notice": bool(getattr(settings, "agent_no_progress_notice", True)),
        "no_progress_threshold": int(getattr(settings, "agent_no_progress_threshold", 3)),
        "token_window_ratio": float(getattr(settings, "agent_token_window_ratio", 8.0)),
    }


def plan_approval_required() -> bool:
    return str(getattr(settings, "agent_plan_approval", PLAN_APPROVAL_NEVER)) == PLAN_APPROVAL_ALWAYS


def no_progress_notice_enabled() -> bool:
    return bool(getattr(settings, "agent_no_progress_notice", True))


def no_progress_threshold() -> int:
    try:
        return max(0, int(getattr(settings, "agent_no_progress_threshold", 3)))
    except (TypeError, ValueError):
        return 3


def token_window_ratio() -> float:
    try:
        ratio = float(getattr(settings, "agent_token_window_ratio", 8.0))
    except (TypeError, ValueError):
        ratio = 8.0
    return ratio if ratio > 0 else 8.0


_NARRATION_INSTRUCTIONS: dict[str, str] = {
    NARRATION_BRIEF: (
        "Before each tool call, say in one short sentence what you are about to do. "
        "After a step finishes, say in one short sentence what it changed. Do not "
        "narrate routine reads, and do not restate the same sentence twice."
    ),
    NARRATION_DETAILED: (
        "Before each tool call, say what you are about to do and why it is the right "
        "next step. After it finishes, report what actually changed (files, outputs, "
        "what is now verified versus still assumed) and what comes next. Keep each "
        "note to a couple of sentences — cut filler, not facts."
    ),
}


def render_narration_suffix() -> str:
    style = str(getattr(settings, "agent_narration", NARRATION_OFF))
    body = _NARRATION_INSTRUCTIONS.get(style, "")
    if not body:
        return ""
    return "## Progress narration\n\n" + body




def _hydrate_once() -> tuple[bool, bool]:
    import json
    import urllib.request

    token = str(getattr(settings, "internal_token", "") or "")
    if not token:
        return False, False
    base = str(getattr(settings, "gateway_internal_url", "") or "").rstrip("/")
    if not base:
        return False, False
    url = f"{base}/v1/internal/agent-config"
    try:
        req = urllib.request.Request(url, headers={"X-Internal-Token": token})
        with urllib.request.urlopen(req, timeout=2) as resp:
            payload = json.loads(resp.read().decode())
    except Exception as exc:  # noqa: BLE001 - 拉不到就用 env 兜底，不阻断
        logger.debug("agent runtime config hydrate failed: %s", exc)
        return False, False

    data = payload.get("data", payload) if isinstance(payload, dict) else {}
    if not isinstance(data, dict) or not data:
        return True, False
    return True, apply(data)


def hydrate() -> bool:
    return _hydrate_once()[1]


async def _catch_up_until_reachable() -> None:
    import asyncio

    delay = 1.0
    while True:
        try:
            reached, _ = await asyncio.to_thread(_hydrate_once)
        except Exception as exc:  # noqa: BLE001 - 后台补拉失败只影响"恢复旧配置"
            logger.debug("agent runtime config catch-up failed: %s", exc)
            reached = False
        if reached:
            return
        await asyncio.sleep(delay)
        delay = min(delay * 1.5, 15.0)


async def listen_for_changes() -> None:
    import asyncio
    import json

    from app.redis_keys import rkey

    catch_up = asyncio.create_task(_catch_up_until_reachable())
    channel = rkey(SETTINGS_CHANGED_CHANNEL)
    try:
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
                logger.info("agent runtime config listener subscribed: %s", channel)
                try:
                    await asyncio.to_thread(_hydrate_once)
                except Exception as exc:  # noqa: BLE001
                    logger.debug("agent runtime config rehydrate failed: %s", exc)
                async for message in pubsub.listen():
                    if message.get("type") != "message":
                        continue
                    raw = message.get("data")
                    try:
                        payload = json.loads(raw if isinstance(raw, str) else str(raw))
                    except Exception:
                        logger.warning("agent settings broadcast unmarshal failed")
                        continue
                    if not isinstance(payload, dict):
                        continue
                    if payload.get("category") != AGENT_CATEGORY:
                        continue
                    cfg = payload.get("config")
                    apply(cfg if isinstance(cfg, dict) else None)
            except asyncio.CancelledError:
                raise
            except Exception as exc:  # noqa: BLE001 - 订阅断了要能自己回来
                logger.warning("agent runtime config listener error, retrying: %s", exc)
                await asyncio.sleep(RECONNECT_DELAY_SECONDS)
            finally:
                if pubsub is not None:
                    try:
                        await aclose_pubsub(pubsub)
                    except Exception:  # noqa: BLE001 - 关连接失败不该盖住上面的异常
                        pass
    finally:
        catch_up.cancel()


__all__ = [
    "AGENT_CATEGORY",
    "NARRATION_BRIEF",
    "NARRATION_DETAILED",
    "NARRATION_OFF",
    "NARRATIONS",
    "PLAN_APPROVAL_ALWAYS",
    "PLAN_APPROVAL_NEVER",
    "PLAN_APPROVALS",
    "apply",
    "hydrate",
    "listen_for_changes",
    "no_progress_notice_enabled",
    "no_progress_threshold",
    "plan_approval_required",
    "render_narration_suffix",
    "state",
    "token_window_ratio",
]
