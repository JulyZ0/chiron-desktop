from __future__ import annotations

from enum import StrEnum


class FaultType(StrEnum):

    LATENCY = "latency"
    ERROR = "error"
    TIMEOUT = "timeout"
    RESOURCE = "resource"


class ExperimentStatus(StrEnum):

    PENDING = "pending"
    RUNNING = "running"
    COMPLETED = "completed"
    FAILED = "failed"
    ROLLED_BACK = "rolled_back"


ACTIVE_STATUSES = frozenset({ExperimentStatus.PENDING, ExperimentStatus.RUNNING})


__all__ = ["ACTIVE_STATUSES", "ExperimentStatus", "FaultType"]
