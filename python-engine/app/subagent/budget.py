from __future__ import annotations

from app.agent.task_budget import (  # noqa: F401 - 供既有调用方复用
    BudgetExceeded,
    TaskBudget,
)

__all__ = ["BudgetExceeded", "TaskBudget", "DEFAULT_MAX_TOKENS", "from_env"]

DEFAULT_MAX_TOKENS = 200_000
DEFAULT_MAX_SECONDS = 0
DEFAULT_MAX_COST = 0.0


def from_env(*, max_tokens: int = 0, max_seconds: int = 0, max_cost: float = 0.0) -> TaskBudget:
    from app.agent.task_budget import from_env as _from_env

    return _from_env(
        prefix="SUBAGENT",
        tokens=max_tokens,
        seconds=max_seconds,
        cost=max_cost,
        default_tokens=DEFAULT_MAX_TOKENS,
        default_steps=0,
    )
