from __future__ import annotations

import base64
import hashlib
import logging
from typing import Any

import httpx
from fastapi import APIRouter
from pydantic import BaseModel

logger = logging.getLogger(__name__)

router = APIRouter(tags=["internal"])

MAX_DOCUMENT_BYTES = 1_048_576

MAX_COLLECTION_DOCUMENT_BYTES = 64 * 1024 * 1024

_MAX_REDIRECTS = 5

_REDIRECT_STATUS = {301, 302, 303, 307, 308}


class MarketFetchRequest(BaseModel):

    url: str
    max_bytes: int = MAX_DOCUMENT_BYTES


class MarketKbImportRequest(BaseModel):

    kb_id: str = ""
    user_id: str = ""
    name: str = ""
    file_type: str = ""
    url: str = ""


def _kb_error_code(status_code: int) -> str:
    return {
        400: "unsupported_document",
        403: "kb_forbidden",
        404: "kb_not_found",
        409: "provider_mismatch",
        413: "payload_too_large",
        503: "provider_unavailable",
    }.get(status_code, "kb_upload_failed")


def _classify(exc: Exception) -> str:
    if isinstance(exc, (ValueError, httpx.InvalidURL)):
        msg = str(exc).lower()
        if "blocked scheme" in msg:
            return "insecure_scheme"
        if "cannot resolve" in msg:
            return "source_unreachable"
        if "blocked" in msg:
            return "blocked_url"
        if "too many redirects" in msg:
            return "too_many_redirects"
        return "invalid_url"
    if isinstance(exc, (httpx.TimeoutException, TimeoutError)):
        return "source_timeout"
    if isinstance(exc, PayloadTooLargeError):
        return "payload_too_large"
    if isinstance(exc, httpx.HTTPStatusError):
        return "bad_status"
    return "source_unreachable"


class PayloadTooLargeError(RuntimeError):
    pass


def _require_https(url: str) -> None:
    import os
    from urllib.parse import urlparse

    parsed = urlparse(url)
    if parsed.scheme == "https":
        return
    host = (parsed.hostname or "").lower()
    allowed = {
        h.strip().lower()
        for h in os.getenv("SSRF_ALLOW_PRIVATE_HOSTS", "").split(",")
        if h.strip()
    }
    if parsed.scheme == "http" and host and host in allowed:
        return
    raise ValueError(f"blocked scheme: {parsed.scheme} (market sources must use https)")


async def _fetch_document(
    url: str, max_bytes: int, timeout: float | None = None
) -> tuple[bytes, str]:
    from app.config import settings
    from app.http_client import shared_client
    from app.tools.ssrf import assert_safe_url

    _require_https(url)

    effective_timeout = timeout if timeout and timeout > 0 else settings.http_timeout_default

    current = url
    for _ in range(_MAX_REDIRECTS + 1):
        assert_safe_url(current)
        async with shared_client(timeout=effective_timeout) as client:
            async with client.stream("GET", current, follow_redirects=False) as resp:
                if resp.status_code in _REDIRECT_STATUS:
                    location = resp.headers.get("location")
                    if not location:
                        raise ValueError("redirect without location header")
                    current = str(httpx.URL(current).join(location))
                    continue
                resp.raise_for_status()
                declared = resp.headers.get("content-length")
                if declared and declared.isdigit() and int(declared) > max_bytes:
                    raise PayloadTooLargeError(
                        f"declared size {declared} exceeds limit {max_bytes}"
                    )
                total = 0
                chunks: list[bytes] = []
                async for chunk in resp.aiter_bytes():
                    total += len(chunk)
                    if total > max_bytes:
                        raise PayloadTooLargeError(f"payload exceeds {max_bytes} bytes")
                    chunks.append(chunk)
                return b"".join(chunks), resp.headers.get("content-type", "")
    raise ValueError(f"too many redirects: {url}")


@router.post("/v1/internal/market/fetch")
async def internal_market_fetch(body: MarketFetchRequest) -> dict[str, Any]:
    url = (body.url or "").strip()
    if not url:
        return {"ok": False, "error": "invalid_url", "detail": "url is empty"}

    try:
        requested = int(body.max_bytes or MAX_DOCUMENT_BYTES)
    except (TypeError, ValueError):
        return {"ok": False, "error": "invalid_url", "detail": "max_bytes must be an integer"}
    max_bytes = max(1, min(requested, MAX_DOCUMENT_BYTES))

    try:
        raw, content_type = await _fetch_document(url, max_bytes)
    except Exception as exc:  # noqa: BLE001 — 失败原因分类后回给网关，不抛栈
        code = _classify(exc)
        level = logging.WARNING if code != "blocked_url" else logging.INFO
        logger.log(level, "market fetch failed (%s): %s", code, str(exc)[:200])
        return {
            "ok": False,
            "error": code,
            "detail": str(exc)[:300],
            "max_bytes": max_bytes,
        }

    return {
        "ok": True,
        "body": base64.b64encode(raw).decode("ascii"),
        "sha256": hashlib.sha256(raw).hexdigest(),
        "content_type": content_type,
        "bytes": len(raw),
    }


@router.post("/v1/internal/market/kb-import")
async def internal_market_kb_import(body: MarketKbImportRequest) -> dict[str, Any]:
    kb_id = (body.kb_id or "").strip()
    user_id = (body.user_id or "").strip()
    name = (body.name or "").strip()
    if not kb_id or not user_id or not name:
        return {
            "ok": False,
            "error": "invalid_request",
            "detail": "kb_id, user_id and name are required",
        }

    url = (body.url or "").strip()
    if not url:
        return {
            "ok": False,
            "error": "invalid_request",
            "detail": "url is required",
        }

    from app.config import settings

    try:
        raw, _content_type = await _fetch_document(
            url, MAX_COLLECTION_DOCUMENT_BYTES, timeout=settings.http_timeout_long
        )
    except Exception as exc:  # noqa: BLE001 — 失败原因分类后回给网关，不抛栈
        code = _classify(exc)
        level = logging.WARNING if code != "blocked_url" else logging.INFO
        logger.log(level, "market kb-import fetch failed (%s): %s", code, str(exc)[:200])
        return {"ok": False, "error": code, "detail": str(exc)[:300]}

    from fastapi import HTTPException

    from app.api.knowledge import upload_document

    try:
        doc = await upload_document(
            kb_id=kb_id,
            user_id=user_id,
            name=name,
            file_type=(body.file_type or "").strip(),
            file_size_bytes=len(raw),
            content=raw,
        )
    except HTTPException as exc:
        code = _kb_error_code(exc.status_code)
        logger.warning("market kb-import rejected (%s): %s", code, str(exc.detail)[:200])
        return {"ok": False, "error": code, "detail": str(exc.detail)[:300]}
    except Exception as exc:  # noqa: BLE001 — 存储/DB 故障是上游问题，不是调用方错误
        logger.error("market kb-import failed: %s", exc, exc_info=True)
        return {"ok": False, "error": "kb_upload_failed", "detail": str(exc)[:300]}

    return {"ok": True, "document": doc, "bytes": len(raw)}

