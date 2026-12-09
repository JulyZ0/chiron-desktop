from __future__ import annotations

import uuid
from collections.abc import Iterator
from contextlib import contextmanager
from contextvars import ContextVar, Token

_llm_session_id: ContextVar[str] = ContextVar("chiron_llm_session_id", default="")

_PROCESS_SESSION = f"chiron-{uuid.uuid4().hex[:12]}"


def set_llm_session_id(value: str) -> Token[str]:
    return _llm_session_id.set(str(value or ""))


def reset_llm_session_id(token: Token[str]) -> None:
    _llm_session_id.reset(token)


def get_llm_session_id() -> str:
    return _llm_session_id.get() or ""


def opencode_session_id() -> str:
    explicit = get_llm_session_id().strip()
    if explicit:
        return explicit
    try:
        from app.observability.trace_context import current_trace_id

        trace = current_trace_id().strip()
        if trace:
            return trace
    except Exception:  # noqa: BLE001 - trace 不可用不该影响请求
        pass
    return _PROCESS_SESSION


def stable_key(value: str) -> str:
    import hashlib

    return hashlib.sha1((value or "").encode("utf-8")).hexdigest()[:16]


@contextmanager
def llm_session_scope(scope: str, *, key: str = "") -> Iterator[None]:
    if get_llm_session_id().strip():
        yield
        return

    trace = ""
    try:
        from app.observability.trace_context import current_trace_id

        trace = current_trace_id().strip()
    except Exception:  # noqa: BLE001 - trace 不可用不该影响请求
        pass
    seed = f"{scope}:{key}" if key else scope
    token = set_llm_session_id(f"{seed}:{trace or _PROCESS_SESSION}"[:128])
    try:
        yield
    finally:
        reset_llm_session_id(token)


_llm_effort: ContextVar[str] = ContextVar("chiron_llm_effort", default="")


def set_llm_effort(value: str) -> None:
    _llm_effort.set(str(value or ""))


def get_llm_effort() -> str:
    return _llm_effort.get() or ""
