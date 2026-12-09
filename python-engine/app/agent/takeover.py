from __future__ import annotations

from dataclasses import dataclass
from enum import StrEnum

ESTIMATED_RUN_TOKENS = 30_000

KIND_ONCE = "once"
KIND_INTERVAL = "interval"
VALID_KINDS: frozenset[str] = frozenset({KIND_ONCE, KIND_INTERVAL})

MAX_ONCE_HORIZON_SECONDS = 24 * 3600
MIN_INTERVAL_SECONDS = 15 * 60
MAX_TAKEOVER_SESSIONS = 5

MELT_AFTER_FAILURES = 3

UNATTENDED_UNSAFE_MODE = "yolo"
UNATTENDED_FALLBACK_MODE = "auto"

MELT_BUDGET = "budget"
MELT_ERRORS = "errors"


class SkipReason(StrEnum):

    DISABLED = "disabled"
    NOT_DUE = "not_due"
    COOLDOWN = "cooldown"
    MELTED = "melted"
    BUDGET = "budget"
    BUSY = "busy"
    USER_ACTIVE = "user_active"
    IDLE = "idle"


BENIGN_SKIPS: frozenset[SkipReason] = frozenset(
    {
        SkipReason.DISABLED,
        SkipReason.NOT_DUE,
        SkipReason.COOLDOWN,
        SkipReason.BUDGET,
        SkipReason.BUSY,
        SkipReason.USER_ACTIVE,
        SkipReason.IDLE,
    }
)


@dataclass(frozen=True)
class Signal:

    now: float = 0.0

    user_enabled: bool = False
    session_enabled: bool = False

    schedule_kind: str = KIND_INTERVAL
    once_at: float | None = None
    interval_seconds: int = 0
    last_run_at: float | None = None

    cooldown_until: float | None = None

    melt_state: str = ""
    consecutive_failures: int = 0

    tokens_used_today: int = 0
    daily_token_budget: int = 0

    has_active_run: bool = False
    presence_at: float | None = None
    last_message_at: float | None = None
    idle_minutes: int = 10

    has_pending_work: bool = True


@dataclass(frozen=True)
class Decision:

    run: bool = False
    reason: SkipReason | None = None
    due_at: float | None = None
    detail: str = ""

    @property
    def benign(self) -> bool:
        return self.reason is None or self.reason in BENIGN_SKIPS


def idle_seconds(signal: Signal) -> float:
    stamps: list[float] = []
    if signal.presence_at is not None:
        stamps.append(signal.presence_at)
    if signal.last_message_at is not None:
        stamps.append(signal.last_message_at)
    if signal.has_active_run:
        stamps.append(signal.now)
    if not stamps:
        return float("inf")
    return max(0.0, signal.now - max(stamps))


def is_user_active(signal: Signal) -> bool:
    if signal.has_active_run:
        return True
    window = max(1, int(signal.idle_minutes)) * 60
    return idle_seconds(signal) < window


def next_due_at(signal: Signal) -> float | None:
    if signal.schedule_kind == KIND_ONCE:
        if signal.once_at is None:
            return None
        if signal.last_run_at is not None and signal.last_run_at >= signal.once_at:
            return None
        return signal.once_at
    if signal.schedule_kind == KIND_INTERVAL:
        interval = int(signal.interval_seconds or 0)
        if interval < MIN_INTERVAL_SECONDS:
            return None
        if signal.last_run_at is None:
            return signal.now
        return signal.last_run_at + interval
    return None


def decide(signal: Signal) -> Decision:
    if not signal.user_enabled:
        return Decision(reason=SkipReason.DISABLED, detail="user-level takeover disabled")
    if not signal.session_enabled:
        return Decision(reason=SkipReason.DISABLED, detail="session-level takeover disabled")

    if signal.melt_state:
        return Decision(
            reason=SkipReason.MELTED,
            detail=f"melted ({signal.melt_state}); manual reset required",
        )
    if int(signal.consecutive_failures or 0) >= MELT_AFTER_FAILURES:
        return Decision(
            reason=SkipReason.MELTED,
            detail=f"{signal.consecutive_failures} consecutive failures",
        )

    if signal.cooldown_until is not None and signal.now < signal.cooldown_until:
        return Decision(
            reason=SkipReason.COOLDOWN,
            due_at=signal.cooldown_until,
            detail="cancelled by user; waiting for cooldown",
        )

    due_at = next_due_at(signal)
    if due_at is None:
        return Decision(reason=SkipReason.NOT_DUE, detail="schedule exhausted or invalid")
    if signal.now < due_at:
        return Decision(reason=SkipReason.NOT_DUE, due_at=due_at, detail="not due yet")

    budget = int(signal.daily_token_budget or 0)
    used = int(signal.tokens_used_today or 0)
    if budget <= 0:
        return Decision(reason=SkipReason.BUDGET, due_at=due_at, detail="budget not configured")
    if used >= budget:
        return Decision(
            reason=SkipReason.BUDGET,
            due_at=due_at,
            detail=f"daily budget exhausted ({used}/{budget})",
        )

    if signal.has_active_run:
        return Decision(
            reason=SkipReason.BUSY,
            due_at=signal.now,
            detail="another run holds the session lock",
        )
    if is_user_active(signal):
        return Decision(
            reason=SkipReason.USER_ACTIVE,
            due_at=signal.now,
            detail=f"user active (idle {int(idle_seconds(signal))}s < {signal.idle_minutes}m)",
        )

    if not signal.has_pending_work:
        return Decision(reason=SkipReason.IDLE, due_at=due_at, detail="no pending work")

    return Decision(run=True, due_at=signal.now, detail="proceed")


def should_melt(
    *, consecutive_failures: int, tokens_used_today: int, daily_token_budget: int
) -> str:
    if int(consecutive_failures or 0) >= MELT_AFTER_FAILURES:
        return MELT_ERRORS
    budget = int(daily_token_budget or 0)
    if budget > 0 and int(tokens_used_today or 0) >= budget:
        return MELT_BUDGET
    return ""


def safe_tools_mode(raw: object) -> str:
    if not isinstance(raw, str) or not raw.strip():
        return UNATTENDED_FALLBACK_MODE
    mode = raw.strip()
    if mode == UNATTENDED_UNSAFE_MODE:
        return UNATTENDED_FALLBACK_MODE
    if mode in {"ask", "auto"}:
        return mode
    return UNATTENDED_FALLBACK_MODE


def apply_interrupt(signal: Signal, *, cancelled_at: float) -> float:
    if signal.schedule_kind == KIND_ONCE:
        return float("inf")
    interval = int(signal.interval_seconds or 0)
    if interval < MIN_INTERVAL_SECONDS:
        return float("inf")
    return cancelled_at + interval


def validate_schedule(
    *, schedule_kind: object, once_at: float | None, interval_seconds: object, now: float
) -> list[str]:
    errors: list[str] = []
    kind = schedule_kind if isinstance(schedule_kind, str) else ""
    if kind not in VALID_KINDS:
        errors.append(f"schedule_kind must be one of {sorted(VALID_KINDS)}")

    if kind == KIND_ONCE:
        if once_at is None:
            errors.append("once_at is required for once schedule")
        elif once_at <= now:
            errors.append("once_at must be in the future")
        elif once_at - now > MAX_ONCE_HORIZON_SECONDS:
            errors.append("once_at must be within 24 hours")
    elif kind == KIND_INTERVAL:
        interval = 0
        if isinstance(interval_seconds, (int, float, str)):
            try:
                interval = int(interval_seconds)
            except (TypeError, ValueError):
                interval = 0
        if interval < MIN_INTERVAL_SECONDS:
            errors.append(f"interval_seconds must be >= {MIN_INTERVAL_SECONDS}")
    return errors
