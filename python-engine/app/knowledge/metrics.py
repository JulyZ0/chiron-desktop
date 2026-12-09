from __future__ import annotations

import logging
import time
from datetime import UTC, datetime, timedelta
from typing import Any

logger = logging.getLogger(__name__)

TTL_SECONDS = 7 * 24 * 3600

MAX_ERROR_MESSAGE = 120

MAX_ERROR_FIELDS = 40

CATEGORY_DISABLED = "disabled"
CATEGORY_NOT_FOUND = "not_found"
CATEGORY_PROVIDER_UNAVAILABLE = "provider_unavailable"
CATEGORY_SERVICE_ERROR = "service_error"
CATEGORY_TIMEOUT = "timeout"
CATEGORY_UNKNOWN = "unknown"

CATEGORY_HINTS: dict[str, str] = {
    CATEGORY_DISABLED: "知识库处于停用状态，检索被直接拦下；去详情页重新启用",
    CATEGORY_NOT_FOUND: "知识库已不存在（可能已被删除）；刷新列表",
    CATEGORY_PROVIDER_UNAVAILABLE: "检索服务不可用（未启动 / 未配 key / 网络不通）；检查知识库设置",
    CATEGORY_SERVICE_ERROR: "检索服务返回了错误；看失败原因 Top5 里的消息",
    CATEGORY_TIMEOUT: "检索超时（推理式检索耗时较长）；可缩小问题范围或重建索引",
    CATEGORY_UNKNOWN: "未归类的检索失败；看失败原因 Top5",
}

_HOUR_FORMAT = "%Y%m%d%H"




def classify_error(exc: BaseException) -> str:
    from app.knowledge import errors as kb_errors

    if type(exc).__name__ == "KnowledgeBaseDisabledError":
        return CATEGORY_DISABLED
    if isinstance(exc, kb_errors.ProviderUnavailableError):
        return CATEGORY_PROVIDER_UNAVAILABLE
    if isinstance(exc, kb_errors.ProviderFailedError):
        return CATEGORY_SERVICE_ERROR
    if isinstance(exc, kb_errors.KnowledgeError):
        if str(exc).startswith("knowledge base not found"):
            return CATEGORY_NOT_FOUND
        return CATEGORY_UNKNOWN
    if isinstance(exc, TimeoutError):
        return CATEGORY_TIMEOUT
    name = type(exc).__name__.lower()
    if "timeout" in name:
        return CATEGORY_TIMEOUT
    return CATEGORY_UNKNOWN


def error_message(exc: BaseException | str) -> str:
    text = str(exc) if isinstance(exc, BaseException) else str(exc or "")
    text = " ".join(text.split())
    if len(text) > MAX_ERROR_MESSAGE:
        text = text[:MAX_ERROR_MESSAGE] + "…"
    return text or (type(exc).__name__ if isinstance(exc, BaseException) else "")


def describe_failure(exc: BaseException) -> dict[str, str]:
    return {"category": classify_error(exc), "message": error_message(exc)}




def _prefix() -> str:
    from app.redis_keys import rkey

    return rkey("engine:kb:stats:")


def hour_key(kb_id: str, dim: str, moment: datetime) -> str:
    return f"{_prefix()}{kb_id}:{dim}:{moment.astimezone(UTC).strftime(_HOUR_FORMAT)}"


def errors_key(kb_id: str, dim: str) -> str:
    return f"{_prefix()}{kb_id}:{dim}:errors"


def dim_of(user_id: str) -> str:
    user = str(user_id or "").strip()
    return f"u:{user}" if user else "all"


def dimensions(user_id: str = "") -> list[str]:
    dims = ["all"]
    user_dim = dim_of(user_id)
    if user_dim != "all":
        dims.append(user_dim)
    return dims




async def _redis_or_none() -> Any:
    try:
        from app.redis_client import get_redis

        return await get_redis()
    except Exception as exc:  # noqa: BLE001
        logger.debug("kb metrics: redis unavailable: %s", exc)
        return None


async def record_retrieval(
    *,
    kb_id: str,
    user_id: str = "",
    hits: int = 0,
    zero_hit: bool = False,
    latency_ms: int = 0,
    error: BaseException | None = None,
    redis: Any = None,
    now: datetime | None = None,
) -> None:
    if not str(kb_id or ""):
        return
    moment = now or datetime.now(UTC)
    client = redis if redis is not None else await _redis_or_none()
    if client is None:
        return
    try:
        fields: dict[str, int] = {"queries": 1, "latency_ms_total": max(0, int(latency_ms)), "latency_count": 1}
        if hits:
            fields["hits"] = int(hits)
        if zero_hit:
            fields["zero_hit"] = 1
        if error is not None:
            fields["errors"] = 1
        key_suffix = moment.astimezone(UTC).strftime(_HOUR_FORMAT)
        for dim in dimensions(user_id):
            key = f"{_prefix()}{kb_id}:{dim}:{key_suffix}"
            for name, amount in fields.items():
                await client.hincrby(key, name, amount)
            await client.expire(key, TTL_SECONDS)
            if error is not None:
                await _record_error(client, kb_id, dim, error)
    except Exception as exc:  # noqa: BLE001 — 观测失败绝不影响检索
        logger.debug("kb metrics: record failed kb=%s: %s", kb_id, exc)


async def _record_error(client: Any, kb_id: str, dim: str, error: BaseException) -> None:
    detail = describe_failure(error)
    field = f"{detail['category']}|{detail['message']}"
    key = errors_key(kb_id, dim)
    try:
        length = await client.hlen(key)
    except Exception:  # noqa: BLE001 — 不支持 hlen 的客户端（或假实现）就跳过上限保护
        length = 0
    if length and int(length) >= MAX_ERROR_FIELDS:
        return
    await client.hincrby(key, field, 1)
    await client.expire(key, TTL_SECONDS)




def _hour_buckets(hours: int, *, now: datetime) -> list[datetime]:
    base = now.astimezone(UTC).replace(minute=0, second=0, microsecond=0)
    return [base - timedelta(hours=i) for i in range(max(0, int(hours)) - 1, -1, -1)]


async def _sum_dim(redis: Any, kb_id: str, dim: str, buckets: list[datetime]) -> dict[str, Any]:
    totals = {
        "queries": 0,
        "hits": 0,
        "zero_hit": 0,
        "errors": 0,
        "latency_ms_total": 0,
        "latency_count": 0,
    }
    for bucket in buckets:
        try:
            raw = await redis.hgetall(hour_key(kb_id, dim, bucket))
        except Exception:  # noqa: BLE001 — 单个桶读失败按 0 处理（不要整个统计 500）
            continue
        if not isinstance(raw, dict):
            continue
        for name in totals:
            key = name.encode() if _bytes_keys(raw) else name
            try:
                totals[name] += int(raw.get(key, 0) or 0)
            except (TypeError, ValueError):
                continue
    queries = totals.pop("queries")
    lat_total = totals.pop("latency_ms_total")
    lat_count = totals.pop("latency_count")
    avg = int(round(lat_total / lat_count)) if lat_count else 0
    hits = totals["hits"]
    return {
        "queries": queries,
        "hits": hits,
        "zero_hit": totals["zero_hit"],
        "errors": totals["errors"],
        "avg_latency_ms": avg,
        "zero_hit_rate": round(totals["zero_hit"] / max(0, queries - totals["errors"]), 4)
        if queries - totals["errors"] > 0
        else 0.0,
    }


def _bytes_keys(raw: dict[Any, Any]) -> bool:
    return bool(raw) and all(isinstance(k, bytes) for k in raw)


async def _top_failures(redis: Any, kb_id: str, dim: str, limit: int = 5) -> list[dict[str, Any]]:
    try:
        raw = await redis.hgetall(errors_key(kb_id, dim))
    except Exception:  # noqa: BLE001
        return []
    if not isinstance(raw, dict):
        return []
    items: list[tuple[int, str]] = []
    for field, count in raw.items():
        name = field.decode() if isinstance(field, bytes) else str(field)
        try:
            number = int(count)
        except (TypeError, ValueError):
            continue
        items.append((number, name))
    items.sort(key=lambda item: item[0], reverse=True)
    out: list[dict[str, Any]] = []
    for count, name in items[: max(0, limit)]:
        category, _, message = name.partition("|")
        out.append({"category": category, "message": message, "count": count})
    return out


def _diagnosis(*, last_24h: dict[str, Any], last_7d: dict[str, Any], failures: list[dict[str, Any]]) -> list[str]:
    hints: list[str] = []
    if int(last_7d.get("queries") or 0) == 0:
        hints.append("近 7 天没有任何检索记录：先确认对话里是否真的选中了这个库（@ 知识库）")
        return hints
    errors = int(last_7d.get("errors") or 0)
    if errors and failures:
        hints.append(f"近 7 天 {errors} 次检索报错，最常见原因：{failures[0]['category']}")
    if int(last_24h.get("queries") or 0) == 0:
        hints.append("近 24 小时没有检索：这个库可能刚被停用，或最近没人在对话里引用它")
    elif int(last_24h.get("zero_hit") or 0) and not int(last_24h.get("hits") or 0):
        hints.append("近 24 小时检索全部 0 命中：换个关键词，或确认文档已索引完成（状态 ready）")
    if not hints:
        hints.append("近 24 小时检索正常（有命中且无报错）")
    return hints


async def summary(
    *,
    kb_id: str,
    user_id: str = "",
    redis: Any = None,
    now: datetime | None = None,
) -> dict[str, Any]:
    moment = now or datetime.now(UTC)
    client = redis if redis is not None else await _redis_or_none()
    empty = {"queries": 0, "hits": 0, "zero_hit": 0, "errors": 0, "avg_latency_ms": 0, "zero_hit_rate": 0.0}
    if client is None:
        return {
            "kb_id": kb_id,
            "window_hours_24": empty,
            "window_days_7": empty,
            "recent_failures": [],
            "diagnosis": ["Redis 不可用，检索观测暂不可读"],
            "available": False,
        }
    h24 = _hour_buckets(24, now=moment)
    d7 = _hour_buckets(7 * 24, now=moment)
    try:
        last_24h = await _sum_dim(client, kb_id, "all", h24)
        last_7d = await _sum_dim(client, kb_id, "all", d7)
        failures = await _top_failures(client, kb_id, "all")
    except Exception as exc:  # noqa: BLE001 — 统计故障 ≠ 500
        logger.debug("kb metrics: summary failed kb=%s: %s", kb_id, exc)
        return {
            "kb_id": kb_id,
            "window_hours_24": empty,
            "window_days_7": empty,
            "recent_failures": [],
            "diagnosis": [f"检索观测读取失败：{error_message(exc)}"],
            "available": False,
        }
    payload: dict[str, Any] = {
        "kb_id": kb_id,
        "window_hours_24": last_24h,
        "window_days_7": last_7d,
        "recent_failures": failures,
        "diagnosis": _diagnosis(last_24h=last_24h, last_7d=last_7d, failures=failures),
        "available": True,
        "ttl_days": TTL_SECONDS // 86400,
    }
    if str(user_id or "").strip():
        mine_dim = dim_of(user_id)
        payload["mine"] = {
            "window_hours_24": await _sum_dim(client, kb_id, mine_dim, h24),
            "window_days_7": await _sum_dim(client, kb_id, mine_dim, d7),
        }
    return payload


class RetrievalTimer:

    def __init__(self) -> None:
        self._start = time.monotonic()

    @property
    def elapsed_ms(self) -> int:
        return max(0, int((time.monotonic() - self._start) * 1000))

    def __enter__(self) -> RetrievalTimer:
        self._start = time.monotonic()
        return self

    def __exit__(self, *exc_info: Any) -> None:
        return None


__all__ = [
    "CATEGORY_DISABLED",
    "CATEGORY_HINTS",
    "CATEGORY_NOT_FOUND",
    "CATEGORY_PROVIDER_UNAVAILABLE",
    "CATEGORY_SERVICE_ERROR",
    "CATEGORY_TIMEOUT",
    "CATEGORY_UNKNOWN",
    "MAX_ERROR_MESSAGE",
    "TTL_SECONDS",
    "classify_error",
    "describe_failure",
    "dim_of",
    "error_message",
    "record_retrieval",
    "summary",
]
