from __future__ import annotations

import asyncio
import json
import logging
import re
import time
from typing import Any

from app.redis_keys import rkey

logger = logging.getLogger(__name__)

LLM_KEY_HASH_PREFIX = rkey("llm:keys:")

FAIL_WINDOW = 60
FAIL_THRESHOLD = 5
COOLDOWN_SOFT = 30
COOLDOWN_HARD = 60


class NoUsableKeyError(RuntimeError):

    def __init__(
        self, provider: str, diag: dict[str, Any], last_error: str = ""
    ) -> None:
        self.provider = provider
        self.configured = int(diag.get("configured") or 0)
        self.blocked = int(diag.get("blocked") or 0)
        self.cooling = int(diag.get("cooling") or 0)
        self.retry_after_seconds = float(diag.get("retry_after") or 0.0)
        self.last_error = (last_error or last_error_of(provider) or "").strip()
        message = (
            f"no_usable_key provider={provider} configured={self.configured} "
            f"blocked={self.blocked} cooling={self.cooling} "
            f"retry_after_seconds={self.retry_after_seconds:.0f}"
        )
        if self.last_error:
            message += f" last_error={self.last_error}"
        super().__init__(message)


_LAST_ERRORS: dict[str, tuple[float, str]] = {}
LAST_ERROR_TTL_SECONDS = 600.0
LAST_ERROR_MAX_CHARS = 300


def _sanitize_reason(text: str) -> str:
    summary = " ".join(str(text or "").split())
    summary = re.sub(r"https?://\S+", "[url]", summary)
    try:
        from app.subagent.redact import redact_text

        summary, _ = redact_text(summary)
    except Exception:  # noqa: BLE001 - 脱敏层不可用不得阻断报错
        pass
    if len(summary) > LAST_ERROR_MAX_CHARS:
        summary = summary[: LAST_ERROR_MAX_CHARS - 1] + "…"
    return summary


def note_last_error(provider: str, error: BaseException | str) -> None:
    if not provider:
        return
    try:
        text = error if isinstance(error, str) else f"{type(error).__name__}: {error}"
        _LAST_ERRORS[provider] = (time.monotonic(), _sanitize_reason(text))
    except Exception:  # noqa: BLE001
        pass


def last_error_of(provider: str, *, now: float | None = None) -> str:
    item = _LAST_ERRORS.get(provider)
    if item is None:
        return ""
    ts, text = item
    if (now if now is not None else time.monotonic()) - ts > LAST_ERROR_TTL_SECONDS:
        return ""
    return text


def clear_last_error(provider: str = "") -> None:
    if provider:
        _LAST_ERRORS.pop(provider, None)
    else:
        _LAST_ERRORS.clear()


def _key_id(provider: str, key: str) -> str:
    import hashlib

    return hashlib.sha256(f"{provider}:{key}".encode()).hexdigest()[:12]


_PICK_SCRIPT = """
local now = tonumber(ARGV[1])
local flat = redis.call('HGETALL', KEYS[1])
local best_field, best_key, best_cw = nil, nil, nil
local total = 0
local updates = {}
for i = 1, #flat, 2 do
  local field = flat[i]
  local ok, o = pcall(cjson.decode, flat[i + 1])
  if ok and type(o) == 'table' and (o.s or 'active') == 'active' then
    local k = o.k
    local c = tonumber(o.c) or 0
    -- M27：权重缺省 1（老字段没有 w ⇒ 与"每把等权"的旧行为一致）；
    -- w <= 0 表示**不参与选择**（管理员用它把流量从某把 key 上摘掉）。
    local w = tonumber(o.w) or 1
    if k and k ~= '' and w > 0 and (c == 0 or c <= now) then
      local cw = (tonumber(o.cw) or 0) + w
      o.cw = cw
      total = total + w
      updates[#updates + 1] = {field, cw}
      if best_cw == nil or cw > best_cw then best_field = field; best_key = k; best_cw = cw end
    end
  end
end
if best_field == nil then return nil end
-- 落盘：**所有参与者**的 cw 前移，选中者再减 total（smooth WRR 的定义）。
-- 只写选中者是错的：那样其它 key 的 cw 永远停在原地，下一次还会选同一把。
for j = 1, #updates do
  local field = updates[j][1]
  local cw = updates[j][2]
  local ok2, o2 = pcall(cjson.decode, redis.call('HGET', KEYS[1], field))
  if ok2 and type(o2) == 'table' then
    o2.cw = cw
    if field == best_field then
      o2.cw = cw - total
      o2.u = now
    end
    redis.call('HSET', KEYS[1], field, cjson.encode(o2))
  end
end
return {best_field, best_key}
"""

_FAIL_SCRIPT = """
local field = ARGV[1]
local now = tonumber(ARGV[2])
local soft = tonumber(ARGV[3])
local hard = tonumber(ARGV[4])
local win = tonumber(ARGV[5])
local thr = tonumber(ARGV[6])
local raw = redis.call('HGET', KEYS[1], field)
if not raw then return -1 end
local ok, o = pcall(cjson.decode, raw)
if not ok or type(o) ~= 'table' then return -1 end
local f = tonumber(o.f) or 0
local ft = tonumber(o.ft) or 0
if ft == 0 or (now - ft) > win then f = 0; ft = now end
f = f + 1
local cd = soft
local escalated = 0
if f >= thr then cd = hard; f = 0; ft = 0; escalated = 1 end
o.f = f
o.ft = ft
local until_ts = now + cd
local cur = tonumber(o.c) or 0
if until_ts > cur then o.c = until_ts end
redis.call('HSET', KEYS[1], field, cjson.encode(o))
return escalated
"""


class KeyRing:

    def __init__(
        self,
        redis: Any = None,
        env_seeds: dict[str, list[str]] | None = None,
        app_secret: str = "",
    ) -> None:
        self._redis = redis
        self._env = env_seeds or {}
        self._app_secret = app_secret or ""
        self._env_used: dict[str, float] = {}
        self._env_cool: dict[str, float] = {}
        self._env_cw: dict[str, int] = {}
        self._lock = asyncio.Lock()

    @staticmethod
    def _sources(provider: str) -> list[str]:
        sources = [provider]
        if provider.endswith("-anthropic"):
            sources.append(provider[: -len("-anthropic")])
        return sources

    def _decode_key(self, value: Any, provider: str = "") -> str:
        text = str(value or "")
        if not text:
            return ""
        if not (text.startswith("v1:") or text.startswith("v2:")):
            return text
        try:
            from app.knowledge.crypto import decrypt_secret

            return decrypt_secret(text, self._app_secret)
        except Exception as exc:  # noqa: BLE001 - 单条坏 key 不得阻断整份镜像
            logger.warning(
                "KeyRing: cannot decrypt key material for provider=%s (%s); key skipped",
                provider,
                type(exc).__name__,
            )
            return ""

    @staticmethod
    def _usable(obj: Any, now: float) -> tuple[str, float] | None:
        if not isinstance(obj, dict):
            return None
        if str(obj.get("s") or "active") != "active":
            return None
        key = str(obj.get("k") or "")
        if not key:
            return None
        try:
            cooldown = float(obj.get("c") or 0.0)
        except (TypeError, ValueError):
            cooldown = 0.0
        if cooldown and now < cooldown:
            return None
        return key, cooldown

    def _env_digests(self, provider: str) -> dict[str, dict[str, Any]]:
        out: dict[str, dict[str, Any]] = {}
        for key in self._env.get(provider, []):
            out[_key_id(provider, key)] = {"key": key}
        return out

    async def _usable_from_hash(self, provider: str, now: float) -> list[dict[str, Any]]:
        if self._redis is None:
            return []
        raw = await self._redis.hgetall(f"{LLM_KEY_HASH_PREFIX}{provider}")
        out: list[dict[str, Any]] = []
        for digest, payload in (raw or {}).items():
            digest = digest.decode() if isinstance(digest, bytes) else digest
            try:
                obj = json.loads(payload.decode() if isinstance(payload, bytes) else payload)
            except (ValueError, TypeError):
                continue
            usable = self._usable(obj, now)
            if usable:
                key = self._decode_key(usable[0], provider)
                if key:
                    out.append({"key": key, "id": digest})
        return out

    async def active_keys(self, provider: str) -> list[dict[str, Any]]:
        now = time.time()
        if self._redis is not None:
            for src in self._sources(provider):
                try:
                    keys = await self._usable_from_hash(src, now)
                except Exception as exc:  # noqa: BLE001 - Redis 抖动退到 env，行为与降级文档一致
                    logger.warning("KeyRing active_keys refresh failed: %s", exc)
                    keys = []
                if keys:
                    return keys
        return self._env_active(provider, now)

    async def diagnose(self, provider: str) -> dict[str, Any]:
        now = time.time()
        out: dict[str, Any] = {"configured": 0, "blocked": 0, "cooling": 0, "retry_after": 0.0}
        sources: list[dict[str, Any]] = []
        if self._redis is not None:
            for src in self._sources(provider):
                try:
                    raw = await self._redis.hgetall(f"{LLM_KEY_HASH_PREFIX}{src}")
                except Exception as exc:  # noqa: BLE001 - 诊断读失败不该改写调用路径
                    logger.warning("KeyRing diagnose read failed: %s", exc)
                    continue
                for payload in (raw or {}).values():
                    try:
                        obj = json.loads(payload.decode() if isinstance(payload, bytes) else payload)
                    except (ValueError, TypeError):
                        continue
                    if isinstance(obj, dict):
                        sources.append(obj)
        sources.extend({"key": k} for k in self._env.get(provider, []))
        for obj in sources:
            out["configured"] += 1
            if str(obj.get("s") or "active") != "active":
                out["blocked"] += 1
                continue
            try:
                cooldown = float(obj.get("c") or 0.0)
            except (TypeError, ValueError):
                cooldown = 0.0
            if cooldown and now < cooldown:
                out["cooling"] += 1
                out["retry_after"] = max(out["retry_after"], cooldown - now)
        return out

    def _env_active(self, provider: str, now: float) -> list[dict[str, Any]]:
        out: list[dict[str, Any]] = []
        for src in self._sources(provider):
            for digest, item in self._env_digests(src).items():
                if now < self._env_cool.get(digest, 0.0):
                    continue
                out.append({"key": item["key"], "id": digest})
        return out

    async def get_key(self, provider: str) -> dict[str, Any] | None:
        now = time.time()
        if self._redis is not None:
            for src in self._sources(provider):
                try:
                    picked = await self._redis.eval(
                        _PICK_SCRIPT, 1, f"{LLM_KEY_HASH_PREFIX}{src}", str(now)
                    )
                except Exception as exc:  # noqa: BLE001 - EVAL 失败（含 Redis 断连）退 env 兜底
                    logger.warning("KeyRing pick EVAL failed (redis unavailable?): %s", exc)
                    continue
                if picked:
                    digest, key = picked[0], picked[1]
                    digest = digest.decode() if isinstance(digest, bytes) else digest
                    key = key.decode() if isinstance(key, bytes) else key
                    plain = self._decode_key(key, src)
                    if plain:
                        return {"key": plain, "id": str(digest)}
                    continue
        return self._env_pick(provider, now)

    def _env_pick(self, provider: str, now: float) -> dict[str, Any] | None:
        cands: list[tuple[str, str, int]] = []
        total = 0
        for src in self._sources(provider):
            for digest, item in self._env_digests(src).items():
                if now < self._env_cool.get(digest, 0.0):
                    continue
                weight = int(item.get("weight") or 1)
                if weight <= 0:
                    continue
                cands.append((digest, item["key"], weight))
                total += weight
        if not cands:
            return None
        best_digest, best_key, best_cw = "", "", 0
        for digest, key, weight in cands:
            cw = self._env_cw.get(digest, 0) + weight
            self._env_cw[digest] = cw
            if best_digest == "" or cw > best_cw:
                best_digest, best_key, best_cw = digest, key, cw
        self._env_cw[best_digest] = best_cw - total
        self._env_used[best_digest] = now
        return {"key": best_key, "id": best_digest}

    async def report_failure(self, provider: str, key: str) -> None:
        now = time.time()
        if self._redis is not None:
            for src in self._sources(provider):
                field = _key_id(src, key)
                try:
                    hit = await self._redis.eval(
                        _FAIL_SCRIPT,
                        1,
                        f"{LLM_KEY_HASH_PREFIX}{src}",
                        field,
                        str(now),
                        str(COOLDOWN_SOFT),
                        str(COOLDOWN_HARD),
                        str(FAIL_WINDOW),
                        str(FAIL_THRESHOLD),
                    )
                except Exception as exc:  # noqa: BLE001 - 记账失败不应打断调用方
                    logger.warning("KeyRing report_failure EVAL failed: %s", exc)
                    continue
                if hit is not None and int(hit) >= 0:
                    if int(hit) == 1:
                        logger.warning(
                            "KeyRing: key auto-cooled to hard window (fail threshold hit) "
                            "provider=%s digest=%s",
                            src,
                            field,
                        )
                    return
        async with self._lock:
            for src in self._sources(provider):
                digest = _key_id(src, key)
                if self._env.get(src):
                    until = now + COOLDOWN_SOFT
                    if until > self._env_cool.get(digest, 0.0):
                        self._env_cool[digest] = until
