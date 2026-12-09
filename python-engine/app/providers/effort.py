from __future__ import annotations

_OFF = frozenset(
    {"disabled", "false", "no", "none", "nothink", "no-think", "no_think", "off", "0", "closed"}
)

_ON = frozenset({"enable", "enabled", "on", "true", "yes", "1", "auto", "default"})

_ALIASES = {"max": "high", "highest": "high", "lowest": "low", "min": "minimal"}

_SDK_LEVELS = frozenset({"minimal", "low", "medium", "high"})


def normalize_reasoning_effort(raw: object) -> str:
    if not isinstance(raw, str):
        return ""
    value = raw.strip().lower()
    if not value:
        return ""
    if value in _OFF:
        return ""
    if value in _ON:
        return "medium"
    value = _ALIASES.get(value, value)
    return value if value in _SDK_LEVELS else ""
