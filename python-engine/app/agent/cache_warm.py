from __future__ import annotations

from dataclasses import dataclass


IDLE_APPROVAL = "approval_wait"
IDLE_STEER = "steer_wait"
IDLE_SUBAGENT_REPORT = "subagent_report"
IDLE_TURN = "turn_boundary"

CACHE_TTL_SECONDS = 300.0

MIN_REPORTABLE_IDLE_SECONDS = 1.0


@dataclass(frozen=True)
class CacheUsage:

    read_tokens: int = 0
    write_tokens: int = 0

    @property
    def total(self) -> int:
        return self.read_tokens + self.write_tokens

    @property
    def hit_rate(self) -> float:
        total = self.total
        return (self.read_tokens / total) if total else 0.0


@dataclass(frozen=True)
class IdleGap:

    seconds: float
    reason: str
    usage: CacheUsage
    ttl_seconds: float = CACHE_TTL_SECONDS

    @property
    def expired(self) -> bool:
        return self.seconds >= self.ttl_seconds

    @property
    def would_warm(self) -> bool:
        return self.expired and self.usage.total > 0

    @property
    def worth_reporting(self) -> bool:
        return self.seconds >= MIN_REPORTABLE_IDLE_SECONDS

    def as_metadata(self, model: str = "") -> dict[str, object]:
        return {
            "reason": self.reason,
            "idle_seconds": round(self.seconds, 3),
            "ttl_seconds": self.ttl_seconds,
            "expired": self.expired,
            "would_warm": self.would_warm,
            "cache_read_tokens": self.usage.read_tokens,
            "cache_write_tokens": self.usage.write_tokens,
            "cache_hit_rate": round(self.usage.hit_rate, 4),
            "model": model,
        }


def classify_idle_gap(
    seconds: float,
    usage: CacheUsage,
    *,
    reason: str = IDLE_TURN,
    ttl_seconds: float = CACHE_TTL_SECONDS,
) -> IdleGap:
    return IdleGap(
        seconds=max(0.0, float(seconds)),
        reason=reason,
        usage=usage,
        ttl_seconds=ttl_seconds,
    )
