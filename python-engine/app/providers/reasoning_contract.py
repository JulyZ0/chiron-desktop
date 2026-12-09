from __future__ import annotations

from collections.abc import Mapping
from dataclasses import dataclass
from dataclasses import field as dc_field
from types import MappingProxyType
from typing import Any

from app.providers.effort import normalize_reasoning_effort

STYLE_TOP_LEVEL = "top-level"
STYLE_NESTED = "nested"
STYLE_NONE = "none"


@dataclass(frozen=True)
class ReasoningContract:

    prefixes: tuple[str, ...]
    style: str
    field: str = "reasoning_effort"
    nested_key: str = "effort"
    levels: Mapping[str, str] = dc_field(default_factory=lambda: MappingProxyType({}))
    notes: str = ""


_CONTRACTS: tuple[ReasoningContract, ...] = (
    ReasoningContract(
        prefixes=("openai", "o1", "o3", "o4", "gpt-5"),
        style=STYLE_TOP_LEVEL,
        field="reasoning_effort",
        levels=MappingProxyType({"minimal": "minimal", "low": "low", "medium": "medium", "high": "high"}),
        notes="OpenAI 兼容 chat/completions：顶层 reasoning_effort，无 max。",
    ),
    ReasoningContract(
        prefixes=("openai-responses", "responses"),
        style=STYLE_NESTED,
        field="reasoning",
        nested_key="effort",
        levels=MappingProxyType({"minimal": "minimal", "low": "low", "medium": "medium", "high": "high"}),
        notes="OpenAI Responses：reasoning 子对象（可另带 summary）。",
    ),
    ReasoningContract(
        prefixes=("anthropic", "claude"),
        style=STYLE_NESTED,
        field="thinking",
        nested_key="type",
        levels=MappingProxyType({"low": "enabled", "medium": "enabled", "high": "enabled"}),
        notes="Anthropic 用 thinking 开关 + budget_tokens 预算，而不是档位；"
        "档位只决定开不开，预算由调用方另行给。",
    ),
    ReasoningContract(
        prefixes=("deepseek",),
        style=STYLE_NONE,
        notes="DeepSeek 直连：思考是模型固有行为，没有档位参数 —— 发任何字段都可能被拒。",
    ),
)


def resolve_contract(provider: str = "", model: str = "") -> ReasoningContract | None:
    keys = [k.strip().lower() for k in (provider, model) if k and k.strip()]
    if not keys:
        return None
    best: ReasoningContract | None = None
    best_len = 0
    for contract in _CONTRACTS:
        for prefix in contract.prefixes:
            p = prefix.strip().lower()
            if not p:
                continue
            for key in keys:
                if key.startswith(p) and len(p) > best_len:
                    best, best_len = contract, len(p)
    return best


def resolve(effort: Any, *, provider: str = "", model: str = "") -> dict[str, Any]:
    contract = resolve_contract(provider, model)
    if contract is None or contract.style == STYLE_NONE:
        return {}

    level = normalize_reasoning_effort(effort)
    if not level:
        return {}
    mapped = contract.levels.get(level)
    if not mapped:
        return {}

    if contract.style == STYLE_TOP_LEVEL:
        return {contract.field: mapped}
    if contract.style == STYLE_NESTED:
        return {contract.field: {contract.nested_key: mapped}}
    return {}


def describe() -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    for c in _CONTRACTS:
        out.append({
            "prefixes": list(c.prefixes),
            "style": c.style,
            "field": c.field if c.style != STYLE_NONE else "",
            "nested_key": c.nested_key if c.style == STYLE_NESTED else "",
            "levels": dict(c.levels),
            "notes": c.notes,
        })
    return out
