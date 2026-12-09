from __future__ import annotations

STATUS_DISABLED = "disabled"
STATUS_INDEXING = "indexing"
STATUS_READY = "ready"
STATUS_ERROR = "error"

KB_STATUSES: tuple[str, ...] = (STATUS_DISABLED, STATUS_INDEXING, STATUS_READY, STATUS_ERROR)

BUILDING_STATUSES: frozenset[str] = frozenset({STATUS_INDEXING})

TERMINAL_STATUSES: frozenset[str] = frozenset({STATUS_READY, STATUS_ERROR})


def is_building(status: str | None) -> bool:
    return str(status or "") in BUILDING_STATUSES


def is_terminal(status: str | None) -> bool:
    return str(status or "") in TERMINAL_STATUSES
