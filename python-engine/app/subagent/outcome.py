from __future__ import annotations

from dataclasses import dataclass
from typing import Any

CODE_CANCELLED = "cancelled"
CODE_BUDGET_EXCEEDED = "budget_exceeded"
CODE_CONTEXT_OVERFLOW = "context_overflow"
CODE_PROVIDER_RETRY = "provider_retry"
CODE_TIMEOUT = "timeout"
CODE_CONNECTION_RESET = "connection_reset"
CODE_TOOL_FAILURE = "tool_failure"
CODE_INVALID_INPUT = "invalid_input"
CODE_NOT_FOUND = "not_found"
CODE_UNKNOWN = "unknown"

ERROR_CODES: tuple[str, ...] = (
    CODE_CANCELLED,
    CODE_BUDGET_EXCEEDED,
    CODE_CONTEXT_OVERFLOW,
    CODE_PROVIDER_RETRY,
    CODE_TIMEOUT,
    CODE_CONNECTION_RESET,
    CODE_TOOL_FAILURE,
    CODE_INVALID_INPUT,
    CODE_NOT_FOUND,
    CODE_UNKNOWN,
)

RETRYABLE_CODES: frozenset[str] = frozenset(
    {
        CODE_CONTEXT_OVERFLOW,
        CODE_PROVIDER_RETRY,
        CODE_TIMEOUT,
        CODE_CONNECTION_RESET,
    }
)


def _is_budget_exceeded(exc: BaseException) -> bool:
    try:
        from app.subagent.budget import BudgetExceeded
    except Exception:  # noqa: BLE001 — 拿不到类型时退化为名字匹配（不能因此失去分类能力）
        return type(exc).__name__ == "BudgetExceeded"
    return isinstance(exc, BudgetExceeded)


def _is_tool_error(exc: BaseException) -> bool:
    try:
        from app.tools.run_code import ToolCallError
    except Exception:  # noqa: BLE001
        return type(exc).__name__ == "ToolCallError"
    return isinstance(exc, ToolCallError)


def classify_error(exc: BaseException | None) -> tuple[str, bool]:
    if exc is None:
        return CODE_UNKNOWN, False

    import asyncio

    if isinstance(exc, asyncio.CancelledError):
        return CODE_CANCELLED, False

    if _is_budget_exceeded(exc):
        return CODE_BUDGET_EXCEEDED, False

    try:
        from app.gateway.errors import is_context_overflow

        if is_context_overflow(exc):
            return CODE_CONTEXT_OVERFLOW, True
    except Exception:  # noqa: BLE001 — 判定不可用时跳过，不影响其余分类
        pass

    if type(exc).__name__ == "RetryLaterError":
        return CODE_PROVIDER_RETRY, True

    if _is_tool_error(exc):
        return CODE_TOOL_FAILURE, False

    if isinstance(exc, TimeoutError):
        return CODE_TIMEOUT, True

    if isinstance(exc, (ValueError, TypeError, KeyError)):
        return CODE_INVALID_INPUT, False

    if isinstance(exc, (ConnectionResetError, BrokenPipeError)):
        return CODE_CONNECTION_RESET, True

    return CODE_UNKNOWN, False


@dataclass(frozen=True)
class SubagentOutcome:

    status: str
    error_code: str = CODE_UNKNOWN
    retryable: bool = False
    partial_output: str = ""
    ref: str = ""
    detail: str = ""

    @property
    def failed(self) -> bool:
        return self.status in ("failed", "lost")

    def to_payload(self) -> dict[str, Any]:
        return {
            "status": self.status,
            "error_code": self.error_code,
            "retryable": self.retryable,
            "partial_output": self.partial_output,
            "result_ref": self.ref,
            "detail": self.detail,
        }


_STATUS_DEFAULT_CODES: dict[str, str] = {
    "completed": "",
    "partial": "",
    "cancelled": CODE_CANCELLED,
    "failed": CODE_UNKNOWN,
    "lost": CODE_TIMEOUT,
}


def outcome_of(
    *,
    status: str,
    run_id: str = "",
    error: str = "",
    partial_output: str = "",
    exc: BaseException | None = None,
) -> SubagentOutcome:
    if exc is not None:
        code, retryable = classify_error(exc)
    else:
        code = _STATUS_DEFAULT_CODES.get(status, CODE_UNKNOWN)
        retryable = code in RETRYABLE_CODES and status in ("failed", "lost")
    if status in ("completed", "partial"):
        retryable = False
    return SubagentOutcome(
        status=status,
        error_code=code,
        retryable=retryable,
        partial_output=partial_output,
        ref=run_id,
        detail=(error or "")[:200],
    )


def format_outcome(outcome: SubagentOutcome) -> str:
    parts = [f"status={outcome.status}", f"code={outcome.error_code or '-'}"]
    parts.append("retryable=yes" if outcome.retryable else "retryable=no")
    if outcome.detail:
        parts.append(outcome.detail)
    return " ".join(parts)


__all__ = [
    "CODE_BUDGET_EXCEEDED",
    "CODE_CANCELLED",
    "CODE_CONNECTION_RESET",
    "CODE_CONTEXT_OVERFLOW",
    "CODE_INVALID_INPUT",
    "CODE_NOT_FOUND",
    "CODE_PROVIDER_RETRY",
    "CODE_TIMEOUT",
    "CODE_TOOL_FAILURE",
    "CODE_UNKNOWN",
    "ERROR_CODES",
    "RETRYABLE_CODES",
    "SubagentOutcome",
    "classify_error",
    "format_outcome",
    "outcome_of",
]
