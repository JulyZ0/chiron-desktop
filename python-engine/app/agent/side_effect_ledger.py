from __future__ import annotations

import logging
from dataclasses import asdict, dataclass
from typing import Any

logger = logging.getLogger(__name__)

MAX_ENTRIES = 200
TTL_SECONDS = 24 * 60 * 60

KIND_FILE_WRITE = "file_write"
KIND_DELETE = "delete"
KIND_EXTERNAL = "external_call"

ROLLBACK_AUTO = "auto"
ROLLBACK_NONE = "none"

_SNAPSHOT_TOOLS = frozenset({"write_file", "edit_file", "replace_in_files"})

_TARGET_KEYS = ("path", "url", "command", "cmd", "file", "target", "query")


@dataclass
class SideEffect:

    kind: str
    tool: str
    target: str
    rollback: str
    at: float
    detail: str = ""

    def describe(self) -> str:
        flag = "可撤销" if self.rollback == ROLLBACK_AUTO else "不可撤销"
        return f"{self.tool} → {self.target}（{flag}）"


def kind_for(level: str, tool: str) -> str:
    from app.agent.tool_policy import DELETE, EXTERNAL, WRITE

    if level == EXTERNAL:
        return KIND_EXTERNAL
    if level == DELETE:
        return KIND_DELETE
    if level == WRITE:
        return KIND_FILE_WRITE
    return ""


def rollback_capability(level: str, tool: str) -> str:
    return ROLLBACK_AUTO if tool in _SNAPSHOT_TOOLS else ROLLBACK_NONE


def target_of(args: dict[str, Any] | None, tool: str) -> str:
    if not isinstance(args, dict):
        return tool
    for key in _TARGET_KEYS:
        value = args.get(key)
        if isinstance(value, str) and value.strip():
            text = " ".join(value.split())
            return text[:200]
    return tool


async def record(session_id: str, effect: SideEffect) -> None:
    for sid in [session_id, *_lineage(session_id)]:
        await _record_one(sid, effect)


async def _record_one(session_id: str, effect: SideEffect) -> None:
    try:
        import json

        from app.redis_client import get_redis

        redis = await get_redis()
        if redis is None:
            return
        key = _key(session_id)
        if await _already_present(redis, key, effect):
            return
        await redis.lpush(key, json.dumps(asdict(effect), ensure_ascii=False))
        await redis.ltrim(key, 0, MAX_ENTRIES - 1)
        await redis.expire(key, TTL_SECONDS)
    except Exception as e:  # noqa: BLE001
        logger.warning("side effect ledger record failed: %s", e)


def _fingerprint(effect: SideEffect) -> str:
    return "\x1f".join(
        [effect.kind, effect.tool, effect.target, f"{float(effect.at):.6f}", effect.detail]
    )


async def _already_present(redis: object, key: str, effect: SideEffect) -> bool:
    try:
        items = await redis.lrange(key, 0, MAX_ENTRIES - 1)  # type: ignore[attr-defined]
    except Exception as e:  # noqa: BLE001 - 查不到就当没有（宁可多记一条，也不能丢账）
        logger.warning("side effect ledger dedupe lookup failed (%s): %s", key, e)
        return False
    want = _fingerprint(effect)
    for raw in items or []:
        existing = _decode(raw)
        if existing is not None and _fingerprint(existing) == want:
            return True
    return False


def _lineage(session_id: str) -> list[str]:
    from app.agent.undo_stack import lineage_sessions

    return lineage_sessions(session_id)


async def recent(session_id: str, limit: int = 50) -> list[SideEffect]:
    try:
        from app.redis_client import get_redis

        redis = await get_redis()
        if redis is None:
            return []
        items = await redis.lrange(_key(session_id), 0, max(0, limit - 1))
    except Exception as e:  # noqa: BLE001
        logger.warning("side effect ledger read failed: %s", e)
        return []
    out: list[SideEffect] = []
    for raw in items or []:
        effect = _decode(raw)
        if effect is not None:
            out.append(effect)
    return out


def _key(session_id: str) -> str:
    from app.redis_keys import rkey

    return rkey(f"side_effects:{session_id or 'nosession'}")


def _decode(raw: object) -> SideEffect | None:
    import json

    if isinstance(raw, (bytes, bytearray)):
        raw = raw.decode("utf-8", "replace")
    try:
        data = json.loads(str(raw))
    except Exception:  # noqa: BLE001 - 损坏条目跳过
        return None
    if not isinstance(data, dict) or not data.get("tool"):
        return None
    return SideEffect(
        kind=str(data.get("kind", "")),
        tool=str(data.get("tool", "")),
        target=str(data.get("target", "")),
        rollback=str(data.get("rollback", ROLLBACK_NONE)),
        at=float(data.get("at", 0.0)),
        detail=str(data.get("detail", "")),
    )


def confirmation_warning(level: str, tool: str) -> str:
    if rollback_capability(level, tool) == ROLLBACK_NONE and kind_for(level, tool):
        return "，此操作不可撤销"
    return ""
