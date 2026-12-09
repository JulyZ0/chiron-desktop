from __future__ import annotations

import hashlib
import json
from dataclasses import dataclass, field
from enum import StrEnum
from typing import Any

SAFE_RETRY_BUDGET = 1

_READONLY_LEVELS = frozenset({"read"})


class Action(StrEnum):

    ALLOW = "allow"
    REVIEW = "review"
    DENY = "deny"


class FailureKind(StrEnum):

    NONE = "none"
    SAME_OPERATION = "same-operation"
    DIFFERENT_OPERATION = "different-operation"
    EXPANDED_SCOPE = "expanded-scope"

    @property
    def is_repeat(self) -> bool:
        return self is FailureKind.SAME_OPERATION


@dataclass(frozen=True)
class Failure:

    fingerprint: str
    tool_name: str
    level: str
    reason: str = ""


@dataclass
class Decision:

    action: Action
    kind: FailureKind
    reason: str


@dataclass
class RecoveryState:

    last_failure: Failure | None = None
    retries_used: int = 0
    reviewed: set[str] = field(default_factory=set)

    def record_failure(self, failure: Failure) -> None:
        if self.last_failure is not None and self.last_failure.fingerprint == failure.fingerprint:
            self.retries_used += 1
        else:
            self.retries_used = 0
        self.last_failure = failure

    def record_success(self) -> None:
        self.last_failure = None
        self.retries_used = 0


def fingerprint(tool_name: str, args: dict[str, Any] | None) -> str:
    try:
        normalized = json.dumps(args or {}, sort_keys=True, ensure_ascii=False, default=str)
    except (TypeError, ValueError):
        normalized = repr(args)
    raw = f"{tool_name}\x00{normalized}".encode()
    return hashlib.sha256(raw).hexdigest()[:16]


def decide(
    *,
    tool_name: str,
    level: str,
    args: dict[str, Any] | None,
    state: RecoveryState,
) -> Decision:
    if level in _READONLY_LEVELS:
        return Decision(Action.ALLOW, FailureKind.NONE, "read-only action: retry is safe")

    last = state.last_failure
    if last is None:
        return Decision(Action.ALLOW, FailureKind.NONE, "no active failure to recover from")

    fp = fingerprint(tool_name, args)
    if fp != last.fingerprint:
        return Decision(
            Action.ALLOW,
            FailureKind.DIFFERENT_OPERATION,
            "a different operation was proposed (previous failure does not apply)",
        )

    if state.retries_used < SAFE_RETRY_BUDGET and fp not in state.reviewed:
        return Decision(
            Action.ALLOW,
            FailureKind.SAME_OPERATION,
            f"safe retry #{state.retries_used + 1} of the same failed operation",
        )

    state.reviewed.add(fp)
    return Decision(
        Action.REVIEW,
        FailureKind.SAME_OPERATION,
        (
            "the same operation already failed and its retry budget is spent — "
            f"change the approach (previous failure: {last.reason[:160]})"
        ),
    )
