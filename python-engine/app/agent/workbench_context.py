from __future__ import annotations

from typing import Any, TypeVar

T = TypeVar("T")

MAX_CONTEXT_KBS = 5


def _as_str_list(raw: Any) -> list[str]:
    if isinstance(raw, str):
        value = raw.strip()
        return [value] if value else []
    if isinstance(raw, (list, tuple)):
        out: list[str] = []
        for item in raw:
            if isinstance(item, dict):
                item = item.get("id")
            if not isinstance(item, str):
                continue
            value = item.strip()
            if value and value not in out:
                out.append(value)
        return out
    return []


DEFAULT_CONTEXT_WEIGHT = 1.0
MAX_CONTEXT_WEIGHT = 10.0


def _coerce_weight(raw: Any) -> float:
    try:
        value = float(raw)
    except (TypeError, ValueError):
        return DEFAULT_CONTEXT_WEIGHT
    if value <= 0 or value != value:
        return DEFAULT_CONTEXT_WEIGHT
    return min(value, MAX_CONTEXT_WEIGHT)


def context_weights(workbench_context: Any, name: str) -> dict[str, float]:
    ctx = workbench_context if isinstance(workbench_context, dict) else {}
    raw = ctx.get(f"{name}_ids")
    if not isinstance(raw, (list, tuple)):
        single = _as_str_list(ctx.get(f"{name}_id"))
        return {value: DEFAULT_CONTEXT_WEIGHT for value in single}
    out: dict[str, float] = {}
    for item in raw:
        if isinstance(item, dict):
            item_id = item.get("id")
            weight = _coerce_weight(item.get("weight", DEFAULT_CONTEXT_WEIGHT))
        else:
            item_id, weight = item, DEFAULT_CONTEXT_WEIGHT
        if not isinstance(item_id, str):
            continue
        key = item_id.strip()
        if not key:
            continue
        out.setdefault(key, weight)
    return out


def merge_weighted(groups: list[tuple[float, list[T]]], limit: int) -> list[T]:
    if limit <= 0:
        return []
    scored: list[tuple[float, int, T]] = []
    for weight, items in groups:
        effective = _coerce_weight(weight)
        for rank, item in enumerate(items):
            scored.append((effective / (rank + 1), rank, item))
    scored.sort(key=lambda entry: (-entry[0], entry[1]))
    return [item for _score, _rank, item in scored[:limit]]


def context_ids(workbench_context: Any, name: str) -> list[str]:
    ctx = workbench_context if isinstance(workbench_context, dict) else {}
    ids = _as_str_list(ctx.get(f"{name}_ids"))
    if ids:
        return ids
    return _as_str_list(ctx.get(f"{name}_id"))


def merge_by_quota(groups: list[list[T]], limit: int) -> list[T]:
    if limit <= 0:
        return []
    merged: list[T] = []
    index = 0
    while len(merged) < limit:
        progressed = False
        for group in groups:
            if index < len(group):
                merged.append(group[index])
                progressed = True
                if len(merged) >= limit:
                    break
        if not progressed:
            break
        index += 1
    return merged


def selected_memory_slots(workbench_context: Any) -> list[str]:
    slots = _as_str_list((workbench_context or {}).get("memory_slots"))
    if "all" in slots:
        return []
    return slots
