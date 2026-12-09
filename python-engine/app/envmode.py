from __future__ import annotations

import os

ENV_VARS: tuple[str, ...] = ("CHIRON_ENV", "APP_ENV", "PYTHON_ENV")

_PRODUCTION_NAMES = frozenset({"production", "prod"})


def env_name() -> str:
    for var in ENV_VARS:
        value = (os.getenv(var) or "").strip()
        if value:
            return value.lower()
    return ""


def is_production() -> bool:
    return any(
        (os.getenv(var) or "").strip().lower() in _PRODUCTION_NAMES for var in ENV_VARS
    )
