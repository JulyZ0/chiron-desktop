from __future__ import annotations

from dataclasses import asdict, dataclass, field
from typing import Any, Protocol

PHASE_CREATED = "child_created"
PHASE_RUNNING = "child_running"
PHASE_COMPLETED = "child_completed"
PHASE_PARTIAL = "child_partial"
PHASE_FAILED = "child_failed"
PHASE_CANCELLED = "child_cancelled"
PHASE_RESUME = "child_resume"

PHASES: tuple[str, ...] = (
    PHASE_CREATED,
    PHASE_RUNNING,
    PHASE_COMPLETED,
    PHASE_PARTIAL,
    PHASE_FAILED,
    PHASE_CANCELLED,
    PHASE_RESUME,
)

FORBIDDEN_FIELD_HINTS: tuple[str, ...] = (
    "content",
    "prompt",
    "text",
    "message",
    "output",
    "summary",
    "path",
    "arg",
    "reasoning",
    "thinking",
    "transcript",
)

ALLOWED_FIELD_NAMES: frozenset[str] = frozenset({"output_bytes"})


@dataclass(frozen=True)
class SubagentLifecycle:

    phase: str
    run_id: str
    parent_run_id: str = ""
    depth: int = 1
    profile: str = ""
    model: str = ""
    status: str = ""
    error_code: str = ""
    retryable: bool = False
    output_bytes: int = 0
    duration_ms: int = 0
    validator_mode: str = ""
    validator_outcome: str = ""
    validator_attempt: int = 0
    provider_request_id: str = ""
    extra: dict[str, Any] = field(default_factory=dict)

    def to_payload(self) -> dict[str, Any]:
        payload = asdict(self)
        payload.pop("extra", None)
        payload.update(self.extra or {})
        return payload


class LifecycleSink(Protocol):

    def emit(self, info: SubagentLifecycle) -> None: ...


_sink: LifecycleSink | None = None


def register_lifecycle_sink(sink: LifecycleSink | None) -> None:
    global _sink
    _sink = sink


def get_lifecycle_sink() -> LifecycleSink | None:
    return _sink


def reset_lifecycle_sink() -> None:
    register_lifecycle_sink(None)


def emit_lifecycle(info: SubagentLifecycle) -> None:
    sink = _sink
    if sink is None:
        return
    try:
        sink.emit(info)
    except Exception:  # noqa: BLE001 — 旁路失败绝不影响主流程
        pass


__all__ = [
    "ALLOWED_FIELD_NAMES",
    "FORBIDDEN_FIELD_HINTS",
    "PHASES",
    "PHASE_CANCELLED",
    "PHASE_COMPLETED",
    "PHASE_CREATED",
    "PHASE_FAILED",
    "PHASE_PARTIAL",
    "PHASE_RESUME",
    "PHASE_RUNNING",
    "LifecycleSink",
    "SubagentLifecycle",
    "emit_lifecycle",
    "get_lifecycle_sink",
    "register_lifecycle_sink",
    "reset_lifecycle_sink",
]
