from __future__ import annotations

from contextvars import ContextVar

from app.backends.local import LocalWorkspaceBackend
from app.backends.protocol import BackendProtocol

_current: ContextVar[BackendProtocol | None] = ContextVar("chiron_backend", default=None)
_default: BackendProtocol | None = None


def set_backend(backend: BackendProtocol | None) -> None:
    _current.set(backend)


def set_default_backend(backend: BackendProtocol | None) -> None:
    global _default  # noqa: PLW0603 — 进程级配置，故意可变
    _default = backend


def get_backend() -> BackendProtocol:
    backend = _current.get()
    if backend is not None:
        return backend
    global _default  # noqa: PLW0603 — 进程内惰性单例，避免每次调用都构造
    if _default is None:
        _default = LocalWorkspaceBackend()
    return _default
