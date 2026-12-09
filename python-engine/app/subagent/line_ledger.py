from __future__ import annotations

import logging
import os
import time
from dataclasses import dataclass
from typing import Any

from app.observability.metrics import (
    SESSION_LINE_GATE,
    SUBAGENT_LINE_GATE,
    SUBAGENT_LINE_PROJECTION,
    SUBAGENT_LINE_PROJECTION_TOKENS,
    SUBAGENT_LINE_SWEEP,
)
from app.redis_keys import rkey

logger = logging.getLogger(__name__)

DEFAULT_LINE_MAX_TOKENS = 2_000_000
CAP_UNLIMITED = -1

PAUSE_REASON_BUDGET = "budget_exhausted"

MAX_CAP_TOKENS = 10**12

PROJECTION_LOOKAHEAD_SECONDS = 120
PROJECTION_MIN_SAMPLE_SECONDS = 30
PROJECTION_MODES = ("off", "shadow", "enforce")
DEFAULT_PROJECTION_MODE = "shadow"

SESSION_LINE_MODES = ("off", "shadow", "enforce")
DEFAULT_SESSION_LINE_MODE = "shadow"


def _rowcount(result: Any) -> int:
    parts = str(result or "").split()
    if len(parts) >= 2 and parts[0] in ("UPDATE", "DELETE"):
        try:
            return int(parts[1])
        except ValueError:
            return 0
    if len(parts) == 3 and parts[0] == "INSERT":
        try:
            return int(parts[2])
        except ValueError:
            return 0
    return 0

USED_TTL_SECONDS = 60
RESERVE_TTL_SECONDS = 3600
SWEEP_COOLDOWN_SECONDS = 30
MAX_TRACKED_HANDLES = 4096

LEDGER_SELECT_SQL = (
    "SELECT cap_tokens, paused, pause_reason FROM run_lineage_ledger "
    "WHERE root_run_id = $1 AND tenant_id = $2"
)

LEDGER_ENSURE_SQL = (
    "INSERT INTO run_lineage_ledger (root_run_id, tenant_id) VALUES ($1, $2) "
    "ON CONFLICT (root_run_id) DO NOTHING"
)

LEDGER_UPDATE_SQL = """
UPDATE run_lineage_ledger
   SET cap_tokens   = COALESCE($3, cap_tokens),
       paused       = COALESCE($4, paused),
       pause_reason = CASE WHEN $5::text IS NULL THEN pause_reason ELSE NULLIF($5, '')::text END,
       updated_by   = COALESCE(NULLIF($6, ''), updated_by),
       updated_at   = now()
 WHERE root_run_id = $1
   AND tenant_id = $2
"""

_TAB = "\t"

_RSVD_LUA = """
local key = KEYS[1]
local now = tonumber(ARGV[1])
local del = ARGV[4]
if del ~= '' then redis.call('ZREM', key, del) end
local add = ARGV[2]
if add ~= '' then redis.call('ZADD', key, tonumber(ARGV[3]), add) end
redis.call('ZREMRANGEBYSCORE', key, '-inf', now)
local skip = ARGV[5]
local total = 0
local members = redis.call('ZRANGE', key, 0, -1)
for i = 1, #members do
  local m = members[i]
  local p = string.find(m, '\\t', 1, true)
  if p then
    local who = string.sub(m, 1, p - 1)
    if who ~= skip then
      local rest = string.sub(m, p + 1)
      local q = string.find(rest, '\\t', 1, true)
      if q then rest = string.sub(rest, 1, q - 1) end
      total = total + (tonumber(rest) or 0)
    end
  end
end
if #members > 0 then
  redis.call('EXPIRE', key, tonumber(ARGV[6]))
else
  redis.call('DEL', key)
end
return total
"""

_RSVD_DROP_HOLDER_LUA = """
local key = KEYS[1]
local holder = ARGV[1]
local removed = 0
local members = redis.call('ZRANGE', key, 0, -1)
for i = 1, #members do
  local m = members[i]
  local first = string.find(m, '\\t', 1, true)
  if first then
    local rest = string.sub(m, first + 1)
    local second = string.find(rest, '\\t', 1, true)
    if second and string.sub(rest, second + 1) == holder then
      removed = removed + redis.call('ZREM', key, m)
    end
  end
end
if redis.call('ZCARD', key) == 0 then redis.call('DEL', key) end
return removed
"""

_RSVD_RESTATE_LUA = """
local key = KEYS[1]
local now = tonumber(ARGV[1])
local who = ARGV[2]
local member = ARGV[3]
local prior = 0
local members = redis.call('ZRANGE', key, 0, -1)
for i = 1, #members do
  local m = members[i]
  local p = string.find(m, '\\t', 1, true)
  if p and string.sub(m, 1, p - 1) == who then
    local rest = string.sub(m, p + 1)
    local q = string.find(rest, '\\t', 1, true)
    if q then rest = string.sub(rest, 1, q - 1) end
    prior = prior + (tonumber(rest) or 0)
    redis.call('ZREM', key, m)
  end
end
redis.call('ZREMRANGEBYSCORE', key, '-inf', now)
redis.call('ZADD', key, tonumber(ARGV[4]), member)
redis.call('EXPIRE', key, tonumber(ARGV[5]))
return prior
"""

_USED_BACKFILL_LUA = """
if redis.call('SET', KEYS[1], ARGV[1], 'NX', 'EX', tonumber(ARGV[2])) then return 1 end
return 0
"""

_USED_BUMP_LUA = """
if redis.call('EXISTS', KEYS[1]) == 1 then
  local n = redis.call('INCRBY', KEYS[1], ARGV[1])
  redis.call('EXPIRE', KEYS[1], tonumber(ARGV[2]))
  return n
end
return -1
"""


def _env_int(name: str, default: int) -> int:
    raw = (os.getenv(name) or "").strip()
    try:
        return int(raw) if raw else default
    except ValueError:
        return default


def default_cap() -> int:
    return _env_int("SUBAGENT_LINE_MAX_TOKENS", DEFAULT_LINE_MAX_TOKENS)


def projection_mode() -> str:
    raw = (os.getenv("SUBAGENT_LINE_PROJECTION") or "").strip().lower()
    return raw if raw in PROJECTION_MODES else DEFAULT_PROJECTION_MODE


def session_line_mode() -> str:
    raw = (os.getenv("SESSION_LINE_GATE") or "").strip().lower()
    return raw if raw in SESSION_LINE_MODES else DEFAULT_SESSION_LINE_MODE


def _usable_root(root: str) -> bool:
    if not root or len(root) > 64:
        return False
    return all(c.isalnum() or c in "-_." for c in root)


def _holder_of(member: str) -> str:
    parts = member.split(_TAB)
    return parts[2] if len(parts) >= 3 else ""


def projected_tokens(*, spent: int, elapsed_seconds: float, per_run_cap: int) -> int:
    spent = max(0, int(spent or 0))
    if spent <= 0:
        return 0
    sample = max(float(elapsed_seconds or 0.0), float(PROJECTION_MIN_SAMPLE_SECONDS))
    projected = spent + int(spent / sample * PROJECTION_LOOKAHEAD_SECONDS)
    if per_run_cap > 0:
        projected = min(projected, int(per_run_cap))
    return max(projected, spent)


@dataclass(frozen=True)
class LineState:

    root: str
    tenant_id: int
    cap: int
    settled: int
    reserved: int
    paused: bool
    pause_reason: str

    def charged(self, own_tokens: int) -> int:
        return self.settled + self.reserved + max(0, int(own_tokens or 0))

    def violation(self, own_tokens: int) -> str:
        if self.paused:
            return "line_paused"
        if self.cap > 0 and self.charged(own_tokens) >= self.cap:
            return "line_tokens"
        return ""

    def describe(self) -> str:
        cap = self.cap if self.cap > 0 else "unlimited"
        return (
            f"root={self.root} settled={self.settled} reserved={self.reserved} "
            f"cap={cap} paused={int(self.paused)}{(':' + self.pause_reason) if self.pause_reason else ''}"
        )


def _handle_for(member: str, tokens: int) -> str:
    from app.subagent.affinity import cached_instance_id

    holder = cached_instance_id()
    if not _usable_root(holder):
        holder = ""
    return f"{member}{_TAB}{tokens}{_TAB}{holder}" if holder else f"{member}{_TAB}{tokens}"


class LineLedger:

    def __init__(self, *, pool: Any = None, redis: Any = None, store: Any = None) -> None:
        self._pool = pool
        self._redis = redis
        self._store = store
        self._warned: set[str] = set()
        self._held: dict[str, str] = {}
        self._swept_at: dict[str, float] = {}


    async def _redis_conn(self) -> Any:
        if self._redis is not None:
            return self._redis
        from app.redis_client import get_redis

        self._redis = await get_redis()
        return self._redis

    def _db_pool(self) -> Any:
        if self._pool is not None:
            return self._pool
        from app.db import get_pool

        self._pool = get_pool()
        return self._pool

    def _run_store(self) -> Any:
        if self._store is not None:
            return self._store
        from app.subagent.store import SubagentRunStore

        self._store = SubagentRunStore(self._db_pool())
        return self._store

    def _warn(self, tag: str, msg: str, *args: Any) -> None:
        if tag in self._warned:
            return
        self._warned.add(tag)
        logger.warning(msg, *args)


    async def state(
        self,
        root: str,
        tenant_id: int,
        *,
        exclude_run_id: str = "",
        scope: str = "delegation",
    ) -> LineState | None:
        if not _usable_root(root) or not tenant_id:
            return None
        ctrl = await self._ctrl_row(root, tenant_id)
        if ctrl is None:
            return None
        settled = await self._settled(root, tenant_id, scope=scope)
        if settled is None:
            return None
        cap = ctrl[0] if ctrl[0] != 0 else default_cap()
        if cap == CAP_UNLIMITED:
            cap = 0
        return LineState(
            root=root,
            tenant_id=tenant_id,
            cap=int(cap),
            settled=int(settled),
            reserved=int(await self._reserved(root, exclude_run_id)),
            paused=bool(ctrl[1]),
            pause_reason=str(ctrl[2] or ""),
        )

    async def check(
        self, root: str, tenant_id: int, *, run_id: str = "", own_tokens: int = 0
    ) -> str:
        state = await self.state(root, tenant_id, exclude_run_id=run_id)
        if state is None:
            return ""
        axis = state.violation(own_tokens)
        if axis:
            SUBAGENT_LINE_GATE.labels(axis=axis).inc()
            logger.warning("subagent line gate tripped (%s): %s", axis, state.describe())
        return axis

    async def check_session(
        self, session_id: str, tenant_id: int, *, run_id: str = "", own_tokens: int = 0
    ) -> str:
        mode = session_line_mode()
        if mode == "off":
            SESSION_LINE_GATE.labels(outcome="off", axis="-").inc()
            return ""
        state = await self.state(session_id, tenant_id, exclude_run_id=run_id, scope="session")
        if state is None:
            SESSION_LINE_GATE.labels(outcome="unknown", axis="-").inc()
            return ""
        axis = state.violation(own_tokens)
        if not axis:
            SESSION_LINE_GATE.labels(outcome="ok", axis="-").inc()
            return ""
        outcome = "tripped" if mode == "enforce" else "shadow"
        SESSION_LINE_GATE.labels(outcome=outcome, axis=axis).inc()
        logger.warning("session line gate (%s, mode=%s): %s", axis, mode, state.describe())
        return axis if mode == "enforce" else ""

    async def _ctrl_row(self, root: str, tenant_id: int) -> tuple[int, bool, str] | None:
        try:
            row = await self._db_pool().fetchrow(LEDGER_SELECT_SQL, root, tenant_id)
        except Exception as exc:  # noqa: BLE001
            self._warn(
                "ctrl",
                "subagent 线账读控制态失败（此后不再重复告警）：请执行迁移 "
                "0022_run_lineage_ledger: %s",
                str(exc)[:160],
            )
            return None
        if row is None:
            return (0, False, "")
        return (int(row["cap_tokens"] or 0), bool(row["paused"]), str(row["pause_reason"] or ""))

    async def _settled(
        self, root: str, tenant_id: int, *, scope: str = "delegation"
    ) -> int | None:
        if scope == "session":
            usage = await self._run_store().session_usage(root, tenant_id)
            return None if usage is None else max(0, int(usage[0]))
        redis = await self._redis_safe()
        if redis is not None:
            mirrored = await self._mirror_get(root)
            if mirrored is not None:
                return mirrored
        usage = await self._run_store().lineage_usage(root, tenant_id)
        if usage is None:
            return None
        tokens = max(0, int(usage[0]))
        if redis is not None:
            try:
                await redis.eval(
                    _USED_BACKFILL_LUA, 1, _used_key(root), str(tokens), str(USED_TTL_SECONDS)
                )
            except Exception as exc:  # noqa: BLE001
                self._warn(
                    "used",
                    "subagent 线账镜像回填失败（此后不再重复告警，按 PG 值继续）: %s",
                    str(exc)[:160],
                )
        return tokens

    async def _mirror_get(self, root: str) -> int | None:
        redis = await self._redis_safe()
        if redis is None:
            return None
        try:
            raw = await redis.get(_used_key(root))
        except Exception as exc:  # noqa: BLE001
            self._warn(
                "used",
                "subagent 线账镜像读失败（此后不再重复告警，改问 PG）: %s",
                str(exc)[:160],
            )
            return None
        if raw is None:
            return None
        try:
            return max(0, int(raw))
        except (TypeError, ValueError):
            return None

    async def _reserved(self, root: str, exclude_run_id: str, *, sweep: bool = True) -> int:
        total = await self._sum_reserved(root, exclude_run_id)
        if sweep and total > 0 and self._sweep_now(root):
            if await self._sweep_dead_holders(root):
                total = await self._sum_reserved(root, exclude_run_id)
        return total

    async def _sum_reserved(self, root: str, exclude_run_id: str) -> int:
        redis = await self._redis_safe()
        if redis is None or not _usable_root(root):
            return 0
        now = int(time.time())
        try:
            res = await redis.eval(
                _RSVD_LUA,
                1,
                _rsv_key(root),
                str(now),
                "",
                str(now + RESERVE_TTL_SECONDS),
                "",
                exclude_run_id or "",
                str(RESERVE_TTL_SECONDS),
            )
            return int(res or 0)
        except Exception as exc:  # noqa: BLE001
            self._warn("rsv", "subagent 线账预留读失败（此后不再重复告警，按 0 继续）: %s", str(exc)[:160])
            return 0

    def _sweep_now(self, root: str) -> bool:
        from app import instance_liveness

        if not instance_liveness.participates():
            return False
        now = time.monotonic()
        if now < self._swept_at.get(root, 0.0):
            return False
        self._swept_at[root] = now + SWEEP_COOLDOWN_SECONDS
        if len(self._swept_at) > MAX_TRACKED_HANDLES:
            self._swept_at = {k: v for k, v in self._swept_at.items() if v > now}
        return True

    async def _sweep_dead_holders(self, root: str) -> int:
        from app import instance_liveness

        redis = await self._redis_safe()
        if redis is None:
            return 0
        try:
            members = await redis.zrange(_rsv_key(root), 0, -1)
        except Exception as exc:  # noqa: BLE001 - 扫不动就照旧按 TTL 收口
            SUBAGENT_LINE_SWEEP.labels(outcome="failed").inc()
            self._warn("rsvscan", "subagent 线账预留成员扫描失败（此后不再重复告警）: %s", str(exc)[:160])
            return 0
        holders = {h for h in (_holder_of(str(m)) for m in members) if h}
        if not holders:
            return 0
        alive = await instance_liveness.holders_alive(holders)
        if not alive:
            return 0
        dead = sorted(h for h, ok in alive.items() if not ok)
        if not dead:
            SUBAGENT_LINE_SWEEP.labels(outcome="scanned").inc()
            return 0
        removed = 0
        for holder in dead:
            try:
                res = await redis.eval(_RSVD_DROP_HOLDER_LUA, 1, _rsv_key(root), holder)
                removed += int(res or 0)
            except Exception as exc:  # noqa: BLE001
                SUBAGENT_LINE_SWEEP.labels(outcome="failed").inc()
                self._warn(
                    "rsvsweep", "subagent 线账死预留清扫失败（此后不再重复告警）: %s", str(exc)[:160]
                )
        if removed:
            SUBAGENT_LINE_SWEEP.labels(outcome="removed").inc(removed)
            logger.warning(
                "subagent line %s: dropped %d reservation(s) held by dead instance(s) %s",
                root, removed, ",".join(dead),
            )
        return removed

    async def _redis_safe(self) -> Any:
        try:
            return await self._redis_conn()
        except Exception as exc:  # noqa: BLE001
            self._warn("redis", "subagent 线账无 Redis 可用（此后不再重复告警）：预留轴退化，只按已结算量判: %s", str(exc)[:160])
            return None


    async def reserve(self, root: str, tenant_id: int, member: str, tokens: int) -> str:
        tokens = int(tokens or 0)
        if tokens <= 0 or not _usable_root(root) or not _usable_root(member) or not tenant_id:
            return ""
        redis = await self._redis_safe()
        if redis is None:
            return ""
        handle = _handle_for(member, tokens)
        now = int(time.time())
        try:
            await redis.eval(
                _RSVD_LUA,
                1,
                _rsv_key(root),
                str(now),
                handle,
                str(now + RESERVE_TTL_SECONDS),
                "",
                member,
                str(RESERVE_TTL_SECONDS),
            )
        except Exception as exc:  # noqa: BLE001
            self._warn("rsvw", "subagent 线账预留写入失败（此后不再重复告警）: %s", str(exc)[:160])
            return ""
        if len(self._held) < MAX_TRACKED_HANDLES:
            self._held[handle] = root
        return handle

    async def project(
        self,
        root: str,
        tenant_id: int,
        *,
        member: str,
        handle: str,
        spent: int,
        elapsed_seconds: float,
        per_run_cap: int = 0,
    ) -> str:
        mode = projection_mode()
        if mode == "off":
            SUBAGENT_LINE_PROJECTION.labels(outcome="off").inc()
            return handle
        if not _usable_root(root) or not _usable_root(member) or not tenant_id:
            return handle
        projected = projected_tokens(
            spent=spent, elapsed_seconds=elapsed_seconds, per_run_cap=per_run_cap
        )
        if projected <= 0:
            SUBAGENT_LINE_PROJECTION.labels(outcome="skipped").inc()
            return handle
        SUBAGENT_LINE_PROJECTION_TOKENS.observe(projected)
        if mode != "enforce":
            SUBAGENT_LINE_PROJECTION.labels(outcome="shadow").inc()
            return handle
        redis = await self._redis_safe()
        if redis is None:
            return handle
        new_handle = _handle_for(member, projected)
        now = int(time.time())
        try:
            prior = int(
                await redis.eval(
                    _RSVD_RESTATE_LUA,
                    1,
                    _rsv_key(root),
                    str(now),
                    member,
                    new_handle,
                    str(now + RESERVE_TTL_SECONDS),
                    str(RESERVE_TTL_SECONDS),
                )
                or 0
            )
        except Exception as exc:  # noqa: BLE001
            SUBAGENT_LINE_PROJECTION.labels(outcome="failed").inc()
            self._warn(
                "rsvproj",
                "subagent 线账预留重述失败（此后不再重复告警，沿用派发时那份）: %s",
                str(exc)[:160],
            )
            return handle
        self._held.pop(handle, None)
        if len(self._held) < MAX_TRACKED_HANDLES:
            self._held[new_handle] = root
        direction = (
            "seeded"
            if not handle
            else ("raised" if projected > prior else ("lowered" if projected < prior else "flat"))
        )
        SUBAGENT_LINE_PROJECTION.labels(outcome=direction).inc()
        return new_handle

    async def set_control(
        self,
        root: str,
        tenant_id: int,
        *,
        cap_tokens: int | None = None,
        paused: bool | None = None,
        reason: str | None = None,
        updated_by: str = "",
    ) -> bool:
        if not _usable_root(root) or not tenant_id:
            return False
        if cap_tokens is None and paused is None and reason is None and not updated_by:
            return True
        try:
            pool = self._db_pool()
            await pool.execute(LEDGER_ENSURE_SQL, root, tenant_id)
            result = await pool.execute(
                LEDGER_UPDATE_SQL,
                root,
                tenant_id,
                None if cap_tokens is None else int(cap_tokens),
                None if paused is None else bool(paused),
                reason,
                updated_by or "",
            )
        except Exception as exc:  # noqa: BLE001 — 写失败如实返回 False，由调用方报错
            self._warn(
                "ctrlw",
                "subagent 线账写控制态失败（此后不再重复告警）：请执行迁移 "
                "0022_run_lineage_ledger: %s",
                str(exc)[:160],
            )
            return False
        return _rowcount(result) > 0

    async def pause_for_budget(self, root: str, tenant_id: int) -> bool:
        return await self.set_control(root, tenant_id, paused=True, reason=PAUSE_REASON_BUDGET)

    async def raise_cap_and_resume(
        self, root: str, tenant_id: int, *, cap_tokens: int, updated_by: str
    ) -> bool:
        return await self.set_control(
            root,
            tenant_id,
            cap_tokens=int(cap_tokens),
            paused=False,
            reason="",
            updated_by=updated_by,
        )

    async def settle(self, root: str, handle: str, actual_tokens: int) -> None:
        if not _usable_root(root):
            return
        self._held.pop(handle, None)
        redis = await self._redis_safe()
        if redis is None:
            return
        now = int(time.time())
        try:
            if handle:
                await redis.eval(
                    _RSVD_LUA,
                    1,
                    _rsv_key(root),
                    str(now),
                    "",
                    str(now + RESERVE_TTL_SECONDS),
                    handle,
                    "",
                    str(RESERVE_TTL_SECONDS),
                )
            if int(actual_tokens or 0) > 0:
                await redis.eval(
                    _USED_BUMP_LUA, 1, _used_key(root), str(int(actual_tokens)), str(USED_TTL_SECONDS)
                )
        except Exception as exc:  # noqa: BLE001
            self._warn("settle", "subagent 线账收尾失败（此后不再重复告警，预留会自然到期）: %s", str(exc)[:160])

    async def drain(self, holder: str) -> int:
        if not holder:
            return 0
        roots = sorted(set(self._held.values()))
        self._held.clear()
        if not roots:
            return 0
        redis = await self._redis_safe()
        if redis is None:
            return 0
        removed = 0
        for root in roots:
            if not _usable_root(root):
                continue
            try:
                res = await redis.eval(_RSVD_DROP_HOLDER_LUA, 1, _rsv_key(root), holder)
                removed += int(res or 0)
            except Exception as exc:  # noqa: BLE001 - 收尾失败由预留的自然到期兜底
                SUBAGENT_LINE_SWEEP.labels(outcome="failed").inc()
                self._warn(
                    "drain", "subagent 线账 drain 失败（此后不再重复告警，预留会自然到期）: %s",
                    str(exc)[:160],
                )
        if removed:
            SUBAGENT_LINE_SWEEP.labels(outcome="drained").inc(removed)
            logger.info(
                "subagent line ledger: released %d reservation(s) for instance %s on shutdown",
                removed, holder,
            )
        return removed


def _used_key(root: str) -> str:
    return rkey(f"subagent:line:{root}:used")


def _rsv_key(root: str) -> str:
    return rkey(f"subagent:line:{root}:rsv")


_ledger: LineLedger | None = None


def get_line_ledger() -> LineLedger:
    global _ledger
    if _ledger is None:
        _ledger = LineLedger()
    return _ledger


async def release_instance_reservations() -> int:
    from app.subagent.affinity import cached_instance_id

    try:
        return await get_line_ledger().drain(cached_instance_id())
    except Exception as exc:  # noqa: BLE001
        logger.warning("subagent line drain failed: %s", str(exc)[:160])
        return 0
