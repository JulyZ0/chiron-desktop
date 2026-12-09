from __future__ import annotations

from collections.abc import Mapping
from dataclasses import dataclass, field
from types import MappingProxyType
from typing import Any


@dataclass(frozen=True)
class HarnessProfile:

    name: str
    model_prefixes: tuple[str, ...]
    system_prompt_suffix: str = ""
    params: Mapping[str, Any] = field(default_factory=lambda: MappingProxyType({}))


_registry: list[HarnessProfile] = []


def register_harness_profile(profile: HarnessProfile) -> None:
    global _registry
    _registry = [p for p in _registry if p.name != profile.name]
    _registry.append(profile)


def reset_harness_profiles() -> None:
    global _registry
    _registry = []


def registered_harness_profiles() -> tuple[HarnessProfile, ...]:
    return tuple(_registry)


def match_harness_profile(model: str) -> HarnessProfile | None:
    name = (model or "").strip().lower()
    if not name:
        return None
    best: HarnessProfile | None = None
    best_len = 0
    for profile in _registry:
        for prefix in profile.model_prefixes:
            p = prefix.strip().lower()
            if p and name.startswith(p) and len(p) > best_len:
                best, best_len = profile, len(p)
    return best


def apply_harness_suffix(system_prompt: str, *, model: str) -> str:
    profile = match_harness_profile(model)
    if profile is None or not profile.system_prompt_suffix:
        return system_prompt
    suffix = profile.system_prompt_suffix
    if not system_prompt:
        return suffix
    return f"{system_prompt}\n\n{suffix}"


__all__ = [
    "HarnessProfile",
    "apply_harness_suffix",
    "match_harness_profile",
    "register_harness_profile",
    "registered_harness_profiles",
    "reset_harness_profiles",
]
