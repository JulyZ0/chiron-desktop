from __future__ import annotations

import asyncio
import logging
import os
import re
import time
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any
from urllib.parse import urlsplit

from app.observability.metrics import MODEL_PRICE_SYNC

logger = logging.getLogger(__name__)

UNIT = "USD/1k"

DEFAULT_TOLERANCE = 0.05

DEFAULT_INTERVAL_SECONDS = 1800

SOURCES: tuple[tuple[str, str, str], ...] = (
    ("portkey", "https://configs.portkey.ai/pricing/openai.json", "openai"),
    ("portkey", "https://configs.portkey.ai/pricing/anthropic.json", "anthropic"),
    ("portkey", "https://configs.portkey.ai/pricing/google.json", "google"),
    ("portkey", "https://configs.portkey.ai/pricing/deepseek.json", "deepseek"),
    ("llmrates", "https://www.llmrates.ai/api/dataset", ""),
    ("pricetoken", "https://pricetoken.ai/api/v1/text", ""),
)


@dataclass(frozen=True)
class ModelPrice:

    model: str
    provider: str
    input_per_1k: float
    output_per_1k: float


ERROR_MAX_CHARS = 200

_SECRET_RE = re.compile(r"(?i)\b(api[_-]?key|token|secret|password|authorization)\b\s*[=:]\s*\S+")
_URL_RE = re.compile(r"https?://[^\s'\"<>]+")


def sanitize_reason(raw: object, *, limit: int = ERROR_MAX_CHARS) -> str:

    def _host_only(match: re.Match[str]) -> str:
        try:
            parts = urlsplit(match.group(0))
        except ValueError:
            return "<url>"
        host = parts.hostname or ""
        if not host:
            return "<url>"
        port = f":{parts.port}" if parts.port else ""
        return f"{parts.scheme}://{host}{port}"

    text = _URL_RE.sub(_host_only, str(raw))
    text = _SECRET_RE.sub(lambda m: f"{m.group(1)}=***", text)
    text = " ".join(text.split())
    if len(text) > limit:
        text = text[: limit - 1] + "…"
    return text


@dataclass(frozen=True)
class SourceStatus:

    source_key: str
    parser: str
    provider: str
    url_host: str
    status: str
    rows: int
    duration_ms: int
    error: str


def build_source_status(
    *,
    parser: str,
    provider: str,
    url: str,
    rows: int,
    duration_ms: int,
    error: str = "",
) -> SourceStatus:
    if error:
        status = "failed"
    elif rows > 0:
        status = "ok"
    else:
        status = "empty"
    try:
        host = urlsplit(url).hostname or ""
    except ValueError:
        host = ""
    return SourceStatus(
        source_key=f"{parser}:{provider}" if provider else parser,
        parser=parser,
        provider=provider,
        url_host=host,
        status=status,
        rows=max(int(rows), 0),
        duration_ms=max(int(duration_ms), 0),
        error=sanitize_reason(error) if error else "",
    )



def normalize_model(name: str) -> str:
    lowered = name.strip().lower()
    for sep in ("_", " ", ".", "/"):
        lowered = lowered.replace(sep, "-")
    parts = [p for p in lowered.split("-") if p]
    while parts and parts[-1].isdigit():
        parts.pop()
    return "-".join(parts)


def _to_float(raw: Any) -> float:
    try:
        value = float(raw)
    except (TypeError, ValueError):
        return 0.0
    return value if value > 0 else 0.0


def parse_portkey(
    payload: dict[str, Any], *, provider: str = "openai"
) -> dict[str, ModelPrice]:
    out: dict[str, ModelPrice] = {}
    for model, entry in payload.items():
        if not isinstance(entry, dict):
            continue
        payg = (entry.get("pricing_config") or {}).get("pay_as_you_go") or {}
        req = _to_float((payg.get("request_token") or {}).get("price"))
        resp = _to_float((payg.get("response_token") or {}).get("price"))
        if req <= 0 and resp <= 0:
            continue
        out[normalize_model(str(model))] = ModelPrice(
            model=str(model), provider=provider, input_per_1k=req * 10, output_per_1k=resp * 10
        )
    return out


def parse_llmrates(
    payload: dict[str, Any], *, provider: str = ""
) -> dict[str, ModelPrice]:
    out: dict[str, ModelPrice] = {}
    skipped_currency = 0
    for entry in payload.get("models") or []:
        if not isinstance(entry, dict):
            continue
        name = str(entry.get("name") or "")
        if not name:
            continue
        entry_provider = str((entry.get("provider") or {}).get("slug") or "") or provider
        for price in entry.get("prices") or []:
            if not isinstance(price, dict):
                continue
            if str(price.get("priceUnit") or "USD").upper() != "USD":
                skipped_currency += 1
                continue
            inp = _to_float(price.get("inputPricePerMillion"))
            outp = _to_float(price.get("outputPricePerMillion"))
            if inp <= 0 and outp <= 0:
                continue
            out[normalize_model(name)] = ModelPrice(
                model=name,
                provider=entry_provider,
                input_per_1k=inp / 1000,
                output_per_1k=outp / 1000,
            )
            break
    if skipped_currency:
        MODEL_PRICE_SYNC.labels(outcome="skipped_currency", source="llmrates").inc(skipped_currency)
    return out


def parse_pricetoken(
    payload: dict[str, Any], *, provider: str = ""
) -> dict[str, ModelPrice]:
    out: dict[str, ModelPrice] = {}
    for entry in payload.get("data") or []:
        if not isinstance(entry, dict):
            continue
        if str(entry.get("status") or "active").lower() != "active":
            continue
        name = str(entry.get("modelId") or entry.get("displayName") or "")
        if not name:
            continue
        inp = _to_float(entry.get("inputPerMTok"))
        outp = _to_float(entry.get("outputPerMTok"))
        if inp <= 0 and outp <= 0:
            continue
        out[normalize_model(name)] = ModelPrice(
            model=name,
            provider=str(entry.get("provider") or ""),
            input_per_1k=inp / 1000,
            output_per_1k=outp / 1000,
        )
    return out


PARSERS: dict[str, Any] = {
    "portkey": parse_portkey,
    "llmrates": parse_llmrates,
    "pricetoken": parse_pricetoken,
}
def _close_enough(a: ModelPrice, b: ModelPrice, tolerance: float) -> bool:
    for x, y in ((a.input_per_1k, b.input_per_1k), (a.output_per_1k, b.output_per_1k)):
        scale = max(abs(x), abs(y), 1e-9)
        if abs(x - y) / scale > tolerance:
            return False
    return True


def cross_validate(
    per_source: dict[str, dict[str, ModelPrice]], *, tolerance: float = DEFAULT_TOLERANCE
) -> tuple[list[ModelPrice], list[str]]:
    by_model: dict[str, list[tuple[str, ModelPrice]]] = {}
    for source, prices in per_source.items():
        for norm, price in prices.items():
            by_model.setdefault(norm, []).append((source, price))

    agreed: list[ModelPrice] = []
    disagreements: list[str] = []
    for norm, entries in sorted(by_model.items()):
        if len(entries) < 2:
            MODEL_PRICE_SYNC.labels(outcome="single_source", source=entries[0][0]).inc()
            continue
        first_source, first = entries[0]
        if all(_close_enough(first, other, tolerance) for _, other in entries[1:]):
            agreed.append(first)
            MODEL_PRICE_SYNC.labels(outcome="agreed", source=first_source).inc()
            continue
        detail = ", ".join(f"{src}={p.input_per_1k:.4f}/{p.output_per_1k:.4f}" for src, p in entries)
        disagreements.append(f"{norm}: {detail}")
        MODEL_PRICE_SYNC.labels(outcome="disagreement", source=first_source).inc()
    return agreed, disagreements


async def _fetch_source(
    name: str,
    url: str,
    *,
    provider: str = "",
    timeout: float = 20.0,
    record_error: Callable[[str], None] | None = None,
) -> dict[str, Any] | None:
    import httpx

    from app.tools.ssrf import fetch_url_safe

    def _report(reason: str) -> None:
        if record_error is not None:
            record_error(reason)

    parser = PARSERS.get(name)
    if parser is None:
        _report(f"no parser for source {name}")
        return None
    try:
        async with httpx.AsyncClient(follow_redirects=False, timeout=timeout) as client:
            resp = await fetch_url_safe(client, url)
            resp.raise_for_status()
            payload = resp.json()
    except Exception as exc:  # noqa: BLE001 — 外部数据源的任何问题都不该打断同步循环
        MODEL_PRICE_SYNC.labels(outcome="fetch_failed", source=name).inc()
        logger.warning("model price fetch failed (%s): %s", name, sanitize_reason(exc, limit=160))
        _report(f"{type(exc).__name__}: {exc}")
        return None
    if not isinstance(payload, dict):
        MODEL_PRICE_SYNC.labels(outcome="bad_payload", source=name).inc()
        _report(f"unexpected payload type: {type(payload).__name__}")
        return None
    try:
        parsed = parser(payload, provider=provider)
    except Exception as exc:  # noqa: BLE001 — 源改了结构 = 解析失败，按"这轮没数据"处理
        MODEL_PRICE_SYNC.labels(outcome="parse_failed", source=name).inc()
        logger.warning("model price parse failed (%s): %s", name, sanitize_reason(exc, limit=160))
        _report(f"parse: {type(exc).__name__}: {exc}")
        return None
    if not isinstance(parsed, dict):
        MODEL_PRICE_SYNC.labels(outcome="bad_payload", source=name).inc()
        _report(f"parser returned {type(parsed).__name__}, expected dict")
        return None
    return parsed


async def sync_once() -> tuple[int, list[str]]:
    fetched: dict[str, dict[str, ModelPrice]] = {}
    base_sources: set[str] = set()
    statuses: list[SourceStatus] = []
    for name, url, provider in SOURCES:
        reason: list[str] = []
        started = time.monotonic()
        prices = await _fetch_source(
            name, url, provider=provider, record_error=reason.append
        )
        duration_ms = int((time.monotonic() - started) * 1000)
        statuses.append(
            build_source_status(
                parser=name,
                provider=provider,
                url=url,
                rows=len(prices) if prices else 0,
                duration_ms=duration_ms,
                error=reason[0] if reason else "",
            )
        )
        if prices:
            fetched[f"{name}:{provider}" if provider else name] = prices
            base_sources.add(name)

    await _write_source_status(statuses)

    if not fetched:
        MODEL_PRICE_SYNC.labels(outcome="no_source", source="-").inc()
        return 0, []

    agreed, disagreements = cross_validate(fetched)
    if disagreements:
        logger.warning("model price disagreements (%d): %s", len(disagreements), "; ".join(disagreements[:5]))

    written = await _upsert(agreed, sources=sorted(base_sources))
    return written, disagreements


async def _write_source_status(statuses: list[SourceStatus]) -> None:
    if not statuses:
        return
    try:
        from app.db import get_pool

        pool = get_pool()
    except Exception:  # noqa: BLE001 — 池未初始化（RuntimeError）也走这里
        return
    if pool is None:
        return
    keys = [s.source_key for s in statuses]
    try:
        async with pool.acquire() as conn:
            for s in statuses:
                await conn.execute(
                    """
                    INSERT INTO price_source_status
                        (source_key, parser, provider, url_host, status, rows,
                         duration_ms, error, checked_at)
                    VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now())
                    ON CONFLICT (source_key) DO UPDATE SET
                        parser      = EXCLUDED.parser,
                        provider    = EXCLUDED.provider,
                        url_host    = EXCLUDED.url_host,
                        status      = EXCLUDED.status,
                        rows        = EXCLUDED.rows,
                        duration_ms = EXCLUDED.duration_ms,
                        error       = EXCLUDED.error,
                        checked_at  = now()
                    """,
                    s.source_key,
                    s.parser,
                    s.provider,
                    s.url_host,
                    s.status,
                    s.rows,
                    s.duration_ms,
                    s.error,
                )
            await conn.execute(
                "DELETE FROM price_source_status WHERE source_key <> ALL($1::text[])", keys
            )
    except Exception as exc:  # noqa: BLE001 — 诊断写入失败不该影响同步结果
        logger.debug("price source status write skipped: %s", sanitize_reason(exc))



async def _upsert(prices: list[ModelPrice], *, sources: list[str]) -> int:
    if not prices:
        return 0
    from app.db import get_pool

    try:
        pool = get_pool()
    except RuntimeError as exc:
        MODEL_PRICE_SYNC.labels(outcome="db_unavailable", source="-").inc()
        logger.warning("model price upsert skipped (db pool not ready): %s", str(exc)[:160])
        return 0
    if pool is None:
        MODEL_PRICE_SYNC.labels(outcome="db_unavailable", source="-").inc()
        return 0
    src = ",".join(sources)
    written = 0
    try:
        async with pool.acquire() as conn:
            for price in prices:
                await conn.execute(
                    """
                    INSERT INTO model_prices
                        (model, provider, input_per_1k, output_per_1k, sources, source_count,
                         verified_at, updated_at)
                    VALUES ($1, $2, $3, $4, $5, $6, now(), now())
                    ON CONFLICT (model, provider) DO UPDATE SET
                        input_per_1k = EXCLUDED.input_per_1k,
                        output_per_1k = EXCLUDED.output_per_1k,
                        sources = EXCLUDED.sources,
                        source_count = EXCLUDED.source_count,
                        verified_at = now(),
                        updated_at = now()
                    """,
                    price.model,
                    price.provider,
                    price.input_per_1k,
                    price.output_per_1k,
                    src,
                    len(sources),
                )
                written += 1
    except Exception as exc:  # noqa: BLE001 — 未迁移的库只该丢这张表，不该让任务崩
        MODEL_PRICE_SYNC.labels(outcome="write_failed", source="-").inc()
        logger.warning("model price upsert failed（请执行迁移 0029_model_prices）: %s", str(exc)[:160])
        return 0
    MODEL_PRICE_SYNC.labels(outcome="written", source="-").inc(written)
    return written


def sync_enabled() -> bool:
    raw = (os.getenv("MODEL_PRICE_SYNC") or "").strip().lower()
    return raw not in ("0", "off", "false", "no")


def sync_interval_seconds() -> int:
    raw = (os.getenv("MODEL_PRICE_SYNC_INTERVAL_SECONDS") or "").strip()
    try:
        value = int(raw)
    except (TypeError, ValueError):
        return DEFAULT_INTERVAL_SECONDS
    return value if value >= 60 else DEFAULT_INTERVAL_SECONDS


async def start_price_sync() -> None:
    if not sync_enabled():
        logger.info("model price sync disabled (MODEL_PRICE_SYNC=off)")
        return
    interval = sync_interval_seconds()
    logger.info("model price sync started (immediate first run, then every %ss)", interval)
    while True:
        try:
            written, disagreements = await sync_once()
            logger.info("model price sync: wrote %d rows, %d disagreements", written, len(disagreements))
        except asyncio.CancelledError:
            raise
        except Exception as exc:  # noqa: BLE001 — 一轮失败不该让循环死掉
            MODEL_PRICE_SYNC.labels(outcome="cycle_failed", source="-").inc()
            logger.warning("model price sync cycle failed: %s", str(exc)[:160])
        try:
            await asyncio.sleep(interval)
        except asyncio.CancelledError:
            raise
