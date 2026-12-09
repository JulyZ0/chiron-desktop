from __future__ import annotations

import os
import time
from dataclasses import dataclass, field

DEFAULT_MAX_STEPS = 150
DEFAULT_MAX_TOKENS = 400_000
DEFAULT_TOKEN_WINDOW_RATIO = 3.0
DEFAULT_MAX_SEGMENTS = 8
DEFAULT_MAX_SECONDS = 0
DEFAULT_MAX_COST = 0.0


def _env_int(name: str, default: int) -> int:
    raw = (os.getenv(name) or "").strip()
    try:
        return int(raw) if raw else default
    except ValueError:
        return default


@dataclass
class TaskBudget:

    steps: int = 0
    turns: int = 0
    tokens: int = DEFAULT_MAX_TOKENS
    wall: int = DEFAULT_MAX_SECONDS
    cost: float = DEFAULT_MAX_COST
    started_at: float = field(default_factory=time.time)
    segment_tokens: int = 0
    segments_left: int = 0
    tokens_pinned: bool = False

    def scale_to_window(
        self, window: int, ratio: float = DEFAULT_TOKEN_WINDOW_RATIO
    ) -> None:
        if self.tokens_pinned:
            return
        try:
            span = int(window or 0)
        except (TypeError, ValueError):
            return
        if span <= 0:
            return
        scaled = int(span * float(ratio or DEFAULT_TOKEN_WINDOW_RATIO))
        if scaled > self.tokens:
            self.tokens = scaled
        if self.segment_tokens <= 0:
            self.segment_tokens = scaled if scaled > 0 else self.tokens

    def grant_next_segment(self) -> bool:
        if self.segments_left <= 0:
            return False
        if self.tokens_pinned:
            return False
        step = int(self.segment_tokens or self.tokens)
        if step <= 0:
            return False
        self.segments_left -= 1
        self.tokens += step
        return True

    @property
    def enabled(self) -> bool:
        return bool(self.steps or self.turns or self.tokens or self.wall or self.cost)

    def elapsed(self) -> float:
        return time.time() - self.started_at

    def exceeded(
        self, *, steps: int = 0, turns: int = 0, tokens: int = 0, cost: float = 0.0
    ) -> str:
        if self.steps and steps >= self.steps:
            return "steps"
        if self.turns and turns >= self.turns:
            return "turns"
        if self.tokens and tokens >= self.tokens:
            return "tokens"
        if self.wall and self.elapsed() >= self.wall:
            return "wall"
        if self.cost and cost >= self.cost:
            return "cost"
        return ""

    def describe(self) -> str:
        parts = []
        if self.steps:
            parts.append(f"steps<={self.steps}")
        if self.turns:
            parts.append(f"turns<={self.turns}")
        if self.tokens:
            parts.append(f"tokens<={self.tokens}")
        if self.wall:
            parts.append(f"wall<={self.wall}s")
        if self.cost:
            parts.append(f"cost<={self.cost}")
        return ",".join(parts) or "none"


class BudgetExceeded(RuntimeError):  # noqa: N818 — 名字由 subagent/budget.py 的 re-export 与 runner 的 error 文本固定，改名属 API 变更

    def __init__(self, axis: str):
        super().__init__(f"budget_exceeded:{axis}")
        self.axis = axis


def from_env(
    prefix: str = "AGENT",
    *,
    steps: int = 0,
    turns: int = 0,
    tokens: int = 0,
    seconds: int = 0,
    cost: float = 0.0,
    default_tokens: int = DEFAULT_MAX_TOKENS,
    default_steps: int = DEFAULT_MAX_STEPS,
    max_segments: int = 0,
) -> TaskBudget:
    env_raw = (os.getenv(f"{prefix}_RUN_MAX_TOKENS") or "").strip()
    env_tokens = int(env_raw) if env_raw.lstrip("-").isdigit() else None
    explicit_tokens = int(tokens or 0) or env_tokens
    return TaskBudget(
        steps=int(steps or 0) or _env_int(f"{prefix}_MAX_STEPS", default_steps),
        turns=int(turns or 0) or _env_int(f"{prefix}_RUN_MAX_TURNS", 0),
        tokens=default_tokens if explicit_tokens is None else explicit_tokens,
        tokens_pinned=explicit_tokens is not None,
        wall=int(seconds or 0) or _env_int(f"{prefix}_MAX_SECONDS", DEFAULT_MAX_SECONDS),
        cost=float(cost or 0.0) or float(_env_int(f"{prefix}_MAX_COST", int(DEFAULT_MAX_COST))),
        segments_left=max(0, int(max_segments or 0)),
    )
