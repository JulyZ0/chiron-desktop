from __future__ import annotations

import logging
import threading
import time
from dataclasses import dataclass, field
from enum import Enum

logger = logging.getLogger(__name__)


class CircuitState(Enum):
    CLOSED = "closed"
    OPEN = "open"
    HALF_OPEN = "half_open"


_STATE_VALUES = {
    CircuitState.CLOSED: 0.0,
    CircuitState.HALF_OPEN: 1.0,
    CircuitState.OPEN: 2.0,
}


@dataclass
class CircuitBreaker:
    failure_threshold: int = 5
    recovery_timeout: float = 30.0
    provider: str = ""
    kind: str = "chat"
    _failure_count: int = field(default=0, init=False, repr=False)
    _state: CircuitState = field(default=CircuitState.CLOSED, init=False, repr=False)
    _last_failure_time: float = field(default=0.0, init=False, repr=False)
    _probe_in_flight: bool = field(default=False, init=False, repr=False)
    _probe_started_at: float = field(default=0.0, init=False, repr=False)
    _lock: threading.Lock = field(
        default_factory=threading.Lock, init=False, repr=False
    )

    def __post_init__(self) -> None:
        self._publish_state()

    @property
    def state(self) -> CircuitState:
        return self._state

    def _publish_state(self) -> None:
        if not self.provider:
            return
        try:
            from app.observability.metrics import LLM_CIRCUIT_STATE

            LLM_CIRCUIT_STATE.labels(provider=self.provider, kind=self.kind).set(
                _STATE_VALUES[self._state]
            )
        except Exception:  # pragma: no cover - 指标不可用不该拖垮熔断
            logger.debug("circuit breaker metric publish failed", exc_info=True)

    def allow(self) -> bool:
        with self._lock:
            now = time.monotonic()
            if self._state is CircuitState.CLOSED:
                return True
            if self._state is CircuitState.OPEN:
                if now - self._last_failure_time <= self.recovery_timeout:
                    return False
                self._state = CircuitState.HALF_OPEN
                self._probe_in_flight = False
                self._publish_state()
                logger.info("Circuit breaker HALF_OPEN — allowing probe request")
            return self._claim_probe(now)

    def _claim_probe(self, now: float) -> bool:
        if self._probe_in_flight:
            stalled = now - self._probe_started_at
            if stalled <= self.recovery_timeout:
                return False
            logger.warning(
                "Circuit breaker probe lost after %.1fs — re-issuing one", stalled
            )
        self._probe_in_flight = True
        self._probe_started_at = now
        return True

    def record_success(self) -> None:
        with self._lock:
            if self._state is CircuitState.HALF_OPEN:
                self._state = CircuitState.CLOSED
                self._publish_state()
                logger.info("Circuit breaker CLOSED — recovered")
            self._failure_count = 0
            self._probe_in_flight = False

    def record_failure(self) -> None:
        with self._lock:
            self._failure_count += 1
            self._last_failure_time = time.monotonic()
            self._probe_in_flight = False
            if self._failure_count >= self.failure_threshold:
                self._state = CircuitState.OPEN
                self._publish_state()
                logger.warning(
                    "Circuit breaker OPEN — %d consecutive failures",
                    self._failure_count,
                )

    def reset(self) -> None:
        with self._lock:
            self._failure_count = 0
            self._state = CircuitState.CLOSED
            self._probe_in_flight = False
            self._publish_state()
