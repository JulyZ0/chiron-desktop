from __future__ import annotations

from collections.abc import Awaitable, Callable
from dataclasses import dataclass, field
from typing import TYPE_CHECKING, Any, Protocol, runtime_checkable

if TYPE_CHECKING:
    from app.agent.subagent_runner import SubagentRunResult


@dataclass(frozen=True)
class SubagentContext:

    task: str = ""
    tenant_id: int = 0
    user_id: str = ""
    session_id: str = ""
    depth: int = 0
    mode: str = "normal"
    run_child: Callable[..., Awaitable[Any]] | None = None
    args: dict[str, Any] = field(default_factory=dict)


@runtime_checkable
class SubagentTarget(Protocol):

    @property
    def name(self) -> str:
        ...

    @property
    def description(self) -> str: ...

    async def run(self, task: str, ctx: SubagentContext) -> SubagentRunResult: ...


def parse_target_spec(spec: str) -> tuple[str, str]:
    text = (spec or "").strip()
    if not text:
        return "", ""
    if ":" not in text:
        return "", text
    prefix, rest = text.split(":", 1)
    return prefix.strip().lower(), rest.strip()
