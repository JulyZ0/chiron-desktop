from __future__ import annotations

import contextvars
from typing import Any

_MAX_TRACE_LEN = 64

_request_trace: contextvars.ContextVar[str] = contextvars.ContextVar(
    "chiron_request_trace_id", default=""
)


def current_trace_id() -> str:
    return _request_trace.get()


def set_request_trace_id(value: str) -> contextvars.Token[str]:
    text = str(value or "").strip()[:_MAX_TRACE_LEN]
    return _request_trace.set(text)


def reset_request_trace_id(token: contextvars.Token[str]) -> None:
    try:
        _request_trace.reset(token)
    except ValueError:
        pass


class TraceHeaderMiddleware:

    def __init__(self, app: Any) -> None:
        self.app = app

    async def __call__(self, scope: Any, receive: Any, send: Any) -> None:  # noqa: ANN401
        if scope.get("type") != "http":
            await self.app(scope, receive, send)
            return
        trace_id = ""
        for key, value in scope.get("headers") or []:
            if key.lower() == b"x-chiron-trace-id":
                trace_id = value.decode("latin-1", "ignore")
                break
        token = set_request_trace_id(trace_id)
        try:
            await self.app(scope, receive, send)
        finally:
            reset_request_trace_id(token)
