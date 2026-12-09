from __future__ import annotations

import json
import logging
from dataclasses import dataclass
from typing import Any

logger = logging.getLogger(__name__)

STEER_TTL_SECONDS = 300
MAX_PER_MINUTE = 6
MAX_CHARS = 2000
MAX_QUEUE = 20


MAX_CHILD_STEER_PER_RUN = 8

CODE_OK = "ok"
CODE_RUN_NOT_FOUND = "run_not_found"
CODE_RUN_FINISHED = "run_finished"
CODE_INVALID_MESSAGE = "invalid_message"
CODE_QUEUE_FULL = "queue_full"
CODE_DELIVERY_FAILED = "delivery_failed"

_RUN_TARGETS: dict[str, tuple[str, str]] = {}
_RUN_BY_SESSION: dict[str, str] = {}
_FINISHED: dict[str, None] = {}
_FINISHED_MAX = 4096
_PENDING: dict[str, int] = {}


@dataclass(frozen=True)
class SteerResult:

    ok: bool
    code: str = CODE_OK
    reason: str = ""
    child_session: str = ""


def _mark_finished(run_id: str) -> None:
    _FINISHED.pop(run_id, None)
    _FINISHED[run_id] = None
    while len(_FINISHED) > _FINISHED_MAX:
        _FINISHED.pop(next(iter(_FINISHED)))


def register_child_run(run_id: str, *, child_session_id: str, parent_agent_id: str) -> None:
    if not run_id or not child_session_id:
        return
    _RUN_TARGETS[run_id] = (child_session_id, parent_agent_id or "")
    _RUN_BY_SESSION[child_session_id] = run_id
    _FINISHED.pop(run_id, None)
    _PENDING[run_id] = 0


def forget_child_run(run_id: str) -> None:
    target = _RUN_TARGETS.pop(run_id, None)
    _PENDING.pop(run_id, None)
    if target is not None:
        child_session, _parent = target
        if _RUN_BY_SESSION.get(child_session) == run_id:
            _RUN_BY_SESSION.pop(child_session, None)
        clear_steer_local(child_session)
    _mark_finished(run_id)


def child_session_of(run_id: str) -> str:
    target = _RUN_TARGETS.get(run_id)
    return target[0] if target is not None else ""


def parent_of(run_id: str) -> str:
    target = _RUN_TARGETS.get(run_id)
    return target[1] if target is not None else ""


def pending_count(run_id: str) -> int:
    return _PENDING.get(run_id, 0)


async def steer(
    run_id: str,
    text: str,
    *,
    sender: str = "user",
    redis: Any = None,
) -> SteerResult:
    target = _RUN_TARGETS.get(run_id)
    if target is None:
        if run_id in _FINISHED:
            return SteerResult(
                ok=False, code=CODE_RUN_FINISHED, reason=f"child run {run_id!r} already finished"
            )
        return SteerResult(
            ok=False, code=CODE_RUN_NOT_FOUND, reason=f"no child run {run_id!r} is registered"
        )
    child_session, _parent = target

    reason = _validate(text)
    if reason:
        return SteerResult(ok=False, code=CODE_INVALID_MESSAGE, reason=reason, child_session=child_session)

    pending = _PENDING.get(run_id, 0)
    if pending >= MAX_CHILD_STEER_PER_RUN:
        return SteerResult(
            ok=False,
            code=CODE_QUEUE_FULL,
            reason=(
                f"queue full ({MAX_CHILD_STEER_PER_RUN} pending for run {run_id!r}); "
                "wait until the child drains them"
            ),
            child_session=child_session,
        )
    _PENDING[run_id] = pending + 1

    message = f"来自父 Agent {sender} 的追加指令：\n{text}"
    client = await _resolve_redis(redis)
    ok, delivery_reason = await _enqueue(
        child_session, message, source=f"parent:{sender}", client=client
    )
    if not ok:
        _PENDING[run_id] = pending
        return SteerResult(
            ok=False,
            code=CODE_DELIVERY_FAILED,
            reason=delivery_reason,
            child_session=child_session,
        )
    return SteerResult(ok=True, code=CODE_OK, reason=delivery_reason, child_session=child_session)


def _release_pending(session_id: str, drained: list[tuple[str, str]]) -> None:
    run_id = _RUN_BY_SESSION.get(session_id)
    if not run_id:
        return
    count = sum(1 for _text, source in drained if source.startswith("parent:"))
    if count:
        _PENDING[run_id] = max(0, _PENDING.get(run_id, 0) - count)

_LOCAL: dict[str, list[tuple[float, int, str, str]]] = {}

_GENERATION: dict[str, int] = {}


def _generation(session_id: str) -> int:
    return _GENERATION.get(session_id, 0)


def _prune_local(session_id: str, now: float | None = None) -> None:
    entries = _LOCAL.get(session_id)
    if not entries:
        _LOCAL.pop(session_id, None)
        return
    current = _generation(session_id)
    now = _now() if now is None else now
    fresh = [
        entry for entry in entries
        if entry[1] == current and now - entry[0] <= STEER_TTL_SECONDS
    ]
    if fresh:
        _LOCAL[session_id] = fresh
    else:
        _LOCAL.pop(session_id, None)

LOCAL_ONLY_PREFIX = "local-only"


def _encode(text: str, source: str) -> str:
    return json.dumps({"text": text, "source": source}, ensure_ascii=False)


def _decode(raw: str) -> tuple[str, str]:
    try:
        obj = json.loads(raw)
    except (TypeError, ValueError):
        return raw, "user"
    if isinstance(obj, dict) and isinstance(obj.get("text"), str):
        return obj["text"], str(obj.get("source") or "user")
    return raw, "user"


def steer_key(session_id: str) -> str:
    from app.redis_keys import rkey

    return rkey("engine:steer:") + session_id


async def _resolve_redis(redis: Any = None) -> Any:
    if redis is not None:
        return redis
    try:
        from app.redis_client import get_redis

        return await get_redis()
    except Exception as exc:  # noqa: BLE001 — 无 Redis 时仍有本地队列
        logger.debug("steer: redis unavailable (%s), local-only", exc)
        return None


def _validate(text: str) -> str | None:
    if not text.strip():
        return "text is required"
    if len(text) > MAX_CHARS:
        return f"text too long (>{MAX_CHARS} chars)"
    return None


async def push_steer(session_id: str, text: str, *, source: str = "user",
                     redis: Any = None) -> tuple[bool, str]:
    if not session_id:
        return False, "session_id is required"
    reason = _validate(text)
    if reason:
        return False, reason

    client = await _resolve_redis(redis)

    if client is not None:
        try:
            from app.redis_keys import rkey

            rate_key = rkey("engine:steer:rate:") + session_id
            count = await client.incr(rate_key)
            if count == 1:
                await client.expire(rate_key, 60)
            if count > MAX_PER_MINUTE:
                return False, f"rate limited ({MAX_PER_MINUTE}/min)"
        except Exception as exc:  # noqa: BLE001 — 计数失败不阻断投递，本地队列仍可用
            logger.warning("steer: rate counter failed: %s", exc)

    if client is not None:
        try:
            from app.redis_keys import rkey

            rate_key = rkey("engine:steer:rate:") + session_id
            count = await client.incr(rate_key)
            if count == 1:
                await client.expire(rate_key, 60)
            if count > MAX_PER_MINUTE:
                return False, f"rate limited ({MAX_PER_MINUTE}/min)"
        except Exception as exc:  # noqa: BLE001 — 计数失败不阻断投递，本地队列仍可用
            logger.warning("steer: rate counter failed: %s", exc)

    return await _enqueue(session_id, text, source=source, client=client)


async def _enqueue(session_id: str, text: str, *, source: str, client: Any) -> tuple[bool, str]:
    _prune_local(session_id)
    _LOCAL.setdefault(session_id, []).append((_now(), _generation(session_id), text, source))
    _LOCAL[session_id] = _LOCAL[session_id][-MAX_QUEUE:]

    if client is None:
        return True, f"{LOCAL_ONLY_PREFIX}: redis unavailable, queued on this replica only"
    try:
        key = steer_key(session_id)
        await client.lpush(key, _encode(text, source))
        await client.ltrim(key, 0, MAX_QUEUE - 1)
        await client.expire(key, STEER_TTL_SECONDS)
    except Exception as exc:  # noqa: BLE001
        logger.warning("steer: redis push failed (local copy kept): %s", exc)
        return True, f"{LOCAL_ONLY_PREFIX}: redis push failed ({exc}), queued on this replica only"
    return True, ""


async def drain_steer(session_id: str, *, redis: Any = None) -> list[tuple[str, str]]:
    if not session_id:
        return []
    _prune_local(session_id)
    local = _LOCAL.pop(session_id, [])
    if local:
        drained = [(text, source) for _, _, text, source in local]
        _release_pending(session_id, drained)
        return drained

    client = await _resolve_redis(redis)
    if client is None:
        return []
    try:
        key = steer_key(session_id)
        import uuid

        take_key = f"{key}:drain:{uuid.uuid4().hex[:12]}"
        try:
            await client.rename(key, take_key)
        except Exception:  # noqa: BLE001 — 键不存在 = 没有待注入内容
            return []
        raw = await client.lrange(take_key, 0, -1) or []
        await client.delete(take_key)
        out = []
        for item in raw:
            text = item.decode() if isinstance(item, bytes) else str(item)
            out.append(_decode(text))
        out.reverse()
        _release_pending(session_id, out)
        return out
    except Exception as exc:  # noqa: BLE001
        logger.warning("steer: drain failed: %s", exc)
        return []


def clear_steer_local(session_id: str) -> None:
    if not session_id:
        return
    _LOCAL.pop(session_id, None)
    _GENERATION[session_id] = _generation(session_id) + 1


def _now() -> float:
    import time

    return time.time()
