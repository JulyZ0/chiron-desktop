from __future__ import annotations

import json
import logging
from collections import OrderedDict
from typing import Any

logger = logging.getLogger(__name__)

BOARD_KEY_PREFIX = "taskboard"

BOARD_TTL_SECONDS = 24 * 3600

_FALLBACK_CONTEXT_KEY = "todos"

_LOCAL_BOARDS: OrderedDict[str, dict[str, Any]] = OrderedDict()
_LOCAL_BOARDS_MAX = 256


def _remember_local(key: str, payload: dict[str, Any]) -> None:
    _LOCAL_BOARDS[key] = payload
    _LOCAL_BOARDS.move_to_end(key)
    while len(_LOCAL_BOARDS) > _LOCAL_BOARDS_MAX:
        _LOCAL_BOARDS.popitem(last=False)


def local_board(key: str) -> dict[str, Any] | None:
    return _LOCAL_BOARDS.get(key)


def clear_local_boards() -> None:
    _LOCAL_BOARDS.clear()


def _root_session_id(session_id: str) -> str:
    current = session_id
    for _ in range(8):
        if not current.startswith("sub:"):
            break
        rest = current[len("sub:") :]
        if ":" not in rest:
            break
        parent, _, _run = rest.rpartition(":")
        if not parent:
            break
        current = parent
    return current


def board_key(tenant_id: str, session_id: str) -> str:
    from app.config import settings

    prefix = (settings.redis_key_prefix or "").strip()
    root = _root_session_id(session_id or "")
    return f"{prefix}{BOARD_KEY_PREFIX}:{tenant_id or 'default'}:{root}"


def _caller_identity() -> tuple[str, int]:
    from app.tools.context import get_tool_context

    depth_raw = get_tool_context("subagent_depth", 0)
    try:
        depth = int(depth_raw or 0)
    except (TypeError, ValueError):
        depth = 0
    run_id = str(get_tool_context("subagent_run_id", "") or "")
    owner = run_id or ("main" if depth == 0 else "subagent")
    return owner, depth


def _merge(existing: list[dict[str, Any]], incoming: list[dict[str, Any]]) -> list[dict[str, Any]]:
    by_id = {str(item.get("id", "")): dict(item) for item in existing}
    order = [str(item.get("id", "")) for item in existing]

    for entry in incoming:
        sid = str(entry.get("id", "") or "").strip()
        if sid and sid in by_id:
            merged = by_id[sid]
            merged.update({k: v for k, v in entry.items() if k != "id"})
            continue
        order.append(sid)

    result: list[dict[str, Any]] = []
    seen: set[str] = set()

    for sid in order:
        item = by_id.get(sid)
        if item is None:
            continue
        if sid in seen:
            sid = _next_free_id(seen)
            item = {**item, "id": sid}
        item["id"] = sid
        seen.add(sid)
        result.append(item)

    for entry in incoming:
        sid = str(entry.get("id", "") or "").strip()
        if sid and sid in seen:
            continue
        if not sid or sid in seen:
            sid = _next_free_id(seen)
        item = dict(entry)
        item["id"] = sid
        seen.add(sid)
        result.append(item)

    return result


def _id_number(value: Any) -> int:
    text = str(value or "").strip()
    if len(text) < 2 or text[0] != "t":
        return 0
    try:
        return int(text[1:])
    except ValueError:
        return 0


def _next_free_id(taken: set[str]) -> str:
    highest = max((_id_number(i) for i in taken), default=0)
    candidate = highest + 1
    while f"t{candidate}" in taken:
        candidate += 1
    return f"t{candidate}"


def _renumber(todos: list[dict[str, Any]]) -> list[dict[str, Any]]:
    mapping: dict[str, str] = {}
    out: list[dict[str, Any]] = []
    for index, item in enumerate(todos):
        copy = dict(item)
        old_id = str(copy.get("id", "") or "").strip()
        new_id = f"t{index + 1}"
        if old_id:
            mapping[old_id] = new_id
        copy["id"] = new_id
        out.append(copy)
    return _remap_depends_on(out, mapping)


def _remap_depends_on(
    todos: list[dict[str, Any]], mapping: dict[str, str]
) -> list[dict[str, Any]]:
    if not mapping:
        return todos
    out: list[dict[str, Any]] = []
    for item in todos:
        copy = dict(item)
        deps = copy.get("depends_on")
        if isinstance(deps, list):
            rewritten: list[str] = []
            for dep in deps:
                key = str(dep or "").strip()
                target = mapping.get(key)
                if target and target not in rewritten:
                    rewritten.append(target)
            copy["depends_on"] = rewritten
        out.append(copy)
    return out


def summarize(todos: list[dict[str, Any]]) -> dict[str, int]:
    counts = {"pending": 0, "in_progress": 0, "completed": 0}
    for item in todos:
        status = str(item.get("status", "pending"))
        if status in counts:
            counts[status] += 1
    return counts


async def _read_redis(key: str) -> dict[str, Any] | None:
    try:
        from app.redis_client import get_redis

        redis = await get_redis()
        raw = await redis.get(key)
    except Exception as exc:  # noqa: BLE001 — 任何 Redis 故障都不应让计划写入失败
        logger.warning("taskboard: redis read failed (%s); falling back to context", exc)
        return None
    if not raw:
        return None
    try:
        data = json.loads(raw)
    except (TypeError, ValueError):
        logger.warning("taskboard: corrupt board at %s; treating as empty", key)
        return None
    return data if isinstance(data, dict) else None


async def _write_redis(key: str, payload: dict[str, Any]) -> bool:
    try:
        from app.redis_client import get_redis

        redis = await get_redis()
        await redis.set(key, json.dumps(payload, ensure_ascii=False), ex=BOARD_TTL_SECONDS)
        return True
    except Exception as exc:  # noqa: BLE001
        logger.warning("taskboard: redis write failed (%s); falling back to context", exc)
        return False


_CAS_WRITE_LUA = """
local current = redis.call('GET', KEYS[1])
local current_revision = 0
if current then
    local ok, parsed = pcall(cjson.decode, current)
    if ok and type(parsed) == 'table' then
        current_revision = tonumber(parsed['revision']) or 0
    end
end
if tonumber(ARGV[1]) ~= current_revision then
    return {0, current_revision}
end
redis.call('SET', KEYS[1], ARGV[2], 'EX', ARGV[3])
return {1, current_revision + 1}
"""


async def _write_redis_cas(
    key: str, payload: dict[str, Any], expected_revision: int
) -> tuple[bool, int]:
    from app.redis_client import get_redis

    redis = await get_redis()
    result = await redis.eval(
        _CAS_WRITE_LUA,
        1,
        key,
        str(int(expected_revision)),
        json.dumps(payload, ensure_ascii=False),
        str(BOARD_TTL_SECONDS),
    )
    wrote = bool(int(result[0]))
    revision = int(result[1])
    return wrote, revision


async def load() -> dict[str, Any]:
    from app.tools.context import get_session_id, get_tenant_id, get_tool_context

    key = board_key(get_tenant_id(), get_session_id())
    data = await _read_redis(key)
    if data is not None:
        return data
    local = _LOCAL_BOARDS.get(key)
    if local is not None:
        return local
    stored = get_tool_context(_FALLBACK_CONTEXT_KEY, {})
    if isinstance(stored, dict) and isinstance(stored.get("todos"), list):
        return stored
    if isinstance(stored, list):
        return {"todos": stored, "revision": 0}
    return {"todos": [], "revision": 0}


async def write(
    todos: list[dict[str, Any]], *, expected_revision: int | None = None
) -> dict[str, Any]:
    from app.tools.context import set_tool_context

    owner, depth = _caller_identity()
    current = await load()
    _current_todos = current.get("todos")
    existing: list[dict[str, Any]] = (
        _current_todos if isinstance(_current_todos, list) else []
    )
    current_revision = int(current.get("revision") or 0)

    if expected_revision is not None and int(expected_revision) != current_revision:
        return {
            "todos": existing,
            "revision": current_revision,
            "owner": str(current.get("owner") or ""),
            "conflict": True,
            "expected_revision": int(expected_revision),
        }

    revision = current_revision + 1

    if depth > 0:
        merged = _merge([dict(i) for i in existing], todos)
    else:
        merged = _renumber(todos)

    payload = {
        "todos": merged,
        "revision": revision,
        "owner": owner,
        "conflict": False,
    }

    from app.tools.context import get_session_id, get_tenant_id

    board_key_value = board_key(get_tenant_id(), get_session_id())
    wrote_redis = False
    try:
        wrote_redis, landed_revision = await _write_redis_cas(
            board_key_value, payload, current_revision
        )
    except Exception as exc:  # noqa: BLE001 - Redis 不可用 ⇒ 回退到进程内
        logger.warning("taskboard: cas write failed (%s); falling back to context", exc)
        wrote_redis = False
        landed_revision = revision

    if wrote_redis and landed_revision != revision:
        latest = await load()
        latest_todos = latest.get("todos")
        return {
            "todos": latest_todos if isinstance(latest_todos, list) else existing,
            "revision": int(latest.get("revision") or landed_revision),
            "owner": str(latest.get("owner") or owner),
            "conflict": True,
            "expected_revision": current_revision,
        }
    if not wrote_redis:
        _remember_local(board_key_value, payload)
        set_tool_context(**{_FALLBACK_CONTEXT_KEY: payload})
    else:
        _remember_local(board_key_value, payload)
        set_tool_context(**{_FALLBACK_CONTEXT_KEY: payload})
    return payload
