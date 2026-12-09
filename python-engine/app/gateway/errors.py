from __future__ import annotations

_OVERFLOW_MARKERS: tuple[str, ...] = (
    "context_length_exceeded",
    "maximum context length",
    "context window",
    "prompt is too long",
    "too many tokens",
    "reduce the length",
    "input is too long",
)


def is_context_overflow(exc: BaseException, provider: str = "") -> bool:
    text = _flatten(exc).lower()
    return any(marker in text for marker in _OVERFLOW_MARKERS)


_QUOTA_MARKERS: tuple[str, ...] = (
    "insufficient_quota",
    "exceeded your current quota",
    "billing_hard_limit_reached",
    "billing hard limit",
    "credit balance is too low",
    "insufficient_balance",
    "insufficient balance",
    "account_deactivated",
    "account is deactivated",
    "额度不足",
    "余额不足",
    "配额已用尽",
)


def is_quota_exhausted(exc: BaseException) -> bool:
    for attr in ("status_code", "http_status", "status"):
        if getattr(exc, attr, None) == 402:
            return True
    text = _flatten(exc).lower()
    return any(marker in text for marker in _QUOTA_MARKERS)


_NOT_INCLUDED_MARKERS: tuple[str, ...] = (
    "isn't included in",
    "is not included in",
    "not included in",
    "isn't available in",
    "is not available in",
    "not available in your plan",
    "not available on your plan",
    "isn't supported by this plan",
)

_MODEL_NOT_FOUND_MARKERS: tuple[str, ...] = (
    "model_not_found",
    "model not found",
    "no such model",
    "unknown model",
    "invalid model",
    "unsupported model",
    "model does not exist",
    "model not supported",
    "model is not supported",
    "does not exist or you do not have access",
)


def status_of(exc: BaseException) -> int | None:
    for attr in ("status_code", "http_status", "status"):
        value = getattr(exc, attr, None)
        if isinstance(value, int):
            return value
    response = getattr(exc, "response", None)
    code = getattr(response, "status_code", None)
    if isinstance(code, int):
        return code
    return None


def is_model_unavailable(exc: BaseException) -> bool:
    status = status_of(exc)
    if status is not None and status not in (400, 403, 404, 422):
        return False
    text = _flatten(exc).lower()
    return any(m in text for m in _NOT_INCLUDED_MARKERS) or any(
        m in text for m in _MODEL_NOT_FOUND_MARKERS
    )


_DETERMINISTIC_STATUS: frozenset[int] = frozenset({400, 404, 405, 413, 422})


def is_deterministic_client_error(exc: BaseException) -> bool:
    if is_model_unavailable(exc):
        return True
    status = status_of(exc)
    return status in _DETERMINISTIC_STATUS


def _flatten(exc: BaseException) -> str:
    parts: list[str] = [type(exc).__name__, str(exc)]
    for attr in ("body", "code", "error", "message", "response", "status_code"):
        value = getattr(exc, attr, None)
        if value is not None:
            parts.append(str(value))
    cause = exc.__cause__
    if cause is not None:
        parts.append(_flatten(cause))
    return " ".join(parts)
