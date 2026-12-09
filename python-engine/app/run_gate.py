from __future__ import annotations

import threading


class InstanceRunGate:

    def __init__(self, limit: int) -> None:
        self._limit = max(0, int(limit))
        self._in_use = 0
        self._mu = threading.Lock()

    @property
    def limit(self) -> int:
        return self._limit

    @property
    def in_use(self) -> int:
        with self._mu:
            return self._in_use

    def try_acquire(self) -> bool:
        if self._limit <= 0:
            return True
        with self._mu:
            if self._in_use >= self._limit:
                return False
            self._in_use += 1
            return True

    def release(self) -> None:
        if self._limit <= 0:
            return
        with self._mu:
            if self._in_use > 0:
                self._in_use -= 1


_gate: InstanceRunGate | None = None
_gate_mu = threading.Lock()


def instance_run_gate() -> InstanceRunGate:
    global _gate
    if _gate is None:
        from app.config import settings

        with _gate_mu:
            if _gate is None:
                _gate = InstanceRunGate(
                    int(getattr(settings, "engine_max_concurrent_runs", 0) or 0)
                )
    return _gate


def reset_instance_run_gate_for_tests() -> None:
    global _gate
    with _gate_mu:
        _gate = None
