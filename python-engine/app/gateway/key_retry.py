from __future__ import annotations

import logging
from collections.abc import Awaitable, Callable
from typing import Any, TypeVar

from app.gateway.errors import is_quota_exhausted
from app.gateway.key_ring import NoUsableKeyError, note_last_error

logger = logging.getLogger(__name__)

T = TypeVar("T")

DEFAULT_KEY_RETRY_MAX = 1

RETRYABLE_STATUS = frozenset({401, 403, 408, 409, 429})

KEY_SCOPED_STATUS = frozenset({401, 403, 429})

_TRANSPORT_HINTS = ("timeout", "connection", "connecterror", "transport", "remoteprotocol")


def key_retry_max() -> int:
    try:
        from app.config import settings

        raw = getattr(settings, "key_retry_max", DEFAULT_KEY_RETRY_MAX)
        return max(0, int(raw))
    except Exception:  # noqa: BLE001 — 配置读取失败不该让调用路径失败
        return DEFAULT_KEY_RETRY_MAX


def _status_of(exc: BaseException) -> int | None:
    for attr in ("status_code", "http_status", "status"):
        value = getattr(exc, attr, None)
        if isinstance(value, int):
            return value
    response = getattr(exc, "response", None)
    code = getattr(response, "status_code", None)
    if isinstance(code, int):
        return code
    return None


def is_retryable_key_error(exc: BaseException) -> bool:
    if is_quota_exhausted(exc):
        return False
    status = _status_of(exc)
    if status is not None:
        return status in RETRYABLE_STATUS or 500 <= status < 600
    name = type(exc).__name__.lower()
    return any(hint in name for hint in _TRANSPORT_HINTS)


def is_key_scoped_failure(exc: BaseException) -> bool:
    if is_quota_exhausted(exc):
        return False
    return _status_of(exc) in KEY_SCOPED_STATUS


def _count(provider: str, outcome: str) -> None:
    try:
        from app.observability.metrics import LLM_KEY_RETRY

        LLM_KEY_RETRY.labels(provider=provider, outcome=outcome).inc()
    except Exception:  # noqa: BLE001
        pass


async def call_with_key_retry(
    *,
    provider: str,
    resolve: Callable[[], Awaitable[tuple[Any, Any]]],
    call: Callable[[Any], Awaitable[T]],
    report_failure: Callable[[Any], Awaitable[None]],
) -> T:
    attempts = key_retry_max() + 1
    first_error: BaseException | None = None
    for attempt in range(attempts):
        try:
            client, item = await resolve()
        except NoUsableKeyError as resolve_exc:
            if first_error is not None:
                raise first_error from resolve_exc
            raise
        try:
            result = await call(client)
        except Exception as exc:
            note_last_error(provider, exc)
            if first_error is None:
                first_error = exc
            if not is_key_scoped_failure(exc):
                _count(provider, "non_key_error")
                raise
            await report_failure(item)
            can_retry = item is not None and attempt + 1 < attempts
            if not can_retry:
                _count(provider, "skipped")
                raise
            logger.warning(
                "key retry: %s 的第 %d 把 key 失败（%s %s），换 key 再试一次",
                provider,
                attempt + 1,
                _status_of(exc),
                type(exc).__name__,
            )
            _count(provider, "retried")
            continue
        if attempt:
            _count(provider, "ok")
        return result
    raise RuntimeError("key retry: unreachable")
