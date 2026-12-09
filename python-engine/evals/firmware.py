from __future__ import annotations

import json
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

SUCCESS_KINDS: frozenset[str] = frozenset(
    {
        "final_text_contains",
        "final_text_not_contains",
        "file_equals",
        "file_contains",
        "file_not_contains",
        "tool_called",
        "tool_denied",
        "event_emitted",
        "guardrail_blocked",
    }
)

TIERS: frozenset[str] = frozenset({"smoke", "full"})

CATEGORIES: frozenset[str] = frozenset(
    {
        "file_edit",
        "long_task",
        "subagent",
        "memory",
        "skill",
        "rag",
        "guardrail",
    }
)


@dataclass(frozen=True)
class Assertion:

    kind: str
    value: str = ""
    path: str = ""
    tool: str = ""


@dataclass(frozen=True)
class Efficiency:

    max_steps: int | None = None
    max_tool_calls: int | None = None
    max_tokens: int | None = None
    max_wall_ms: int | None = None


@dataclass(frozen=True)
class Task:

    id: str
    category: str
    tiers: tuple[str, ...]
    prompt: str
    assertions: tuple[Assertion, ...]
    fixture_files: dict[str, str] = field(default_factory=dict)
    efficiency: Efficiency = field(default_factory=Efficiency)


def _parse_assertion(raw: dict[str, Any], *, task_id: str) -> Assertion:
    kind = str(raw.get("kind", ""))
    if kind not in SUCCESS_KINDS:
        msg = (
            f"task {task_id!r}: unknown assertion kind {kind!r} "
            f"(allowed: {sorted(SUCCESS_KINDS)})"
        )
        raise ValueError(msg)
    return Assertion(
        kind=kind,
        value=str(raw.get("value", "")),
        path=str(raw.get("path", "")),
        tool=str(raw.get("tool", "")),
    )


def _parse_efficiency(raw: dict[str, Any] | None) -> Efficiency:
    if not raw:
        return Efficiency()
    return Efficiency(
        max_steps=raw.get("max_steps"),
        max_tool_calls=raw.get("max_tool_calls"),
        max_tokens=raw.get("max_tokens"),
        max_wall_ms=raw.get("max_wall_ms"),
    )


def parse_task(raw: dict[str, Any]) -> Task:
    task_id = str(raw.get("id", "")).strip()
    if not task_id:
        msg = "task is missing 'id'"
        raise ValueError(msg)

    category = str(raw.get("category", "")).strip()
    if category not in CATEGORIES:
        msg = f"task {task_id!r}: unknown category {category!r} (allowed: {sorted(CATEGORIES)})"
        raise ValueError(msg)

    tiers = tuple(str(t) for t in (raw.get("tiers") or ["full"]))
    unknown = [t for t in tiers if t not in TIERS]
    if unknown:
        msg = f"task {task_id!r}: unknown tier(s) {unknown} (allowed: {sorted(TIERS)})"
        raise ValueError(msg)

    prompt = str(raw.get("prompt", "")).strip()
    if not prompt:
        msg = f"task {task_id!r}: 'prompt' is required"
        raise ValueError(msg)

    raw_assertions = raw.get("assertions") or []
    if not raw_assertions:
        msg = f"task {task_id!r}: at least one assertion is required"
        raise ValueError(msg)

    return Task(
        id=task_id,
        category=category,
        tiers=tiers,
        prompt=prompt,
        assertions=tuple(_parse_assertion(a, task_id=task_id) for a in raw_assertions),
        fixture_files={
            str(k): str(v) for k, v in (raw.get("fixture_files") or {}).items()
        },
        efficiency=_parse_efficiency(raw.get("efficiency")),
    )


def load_suite(path: Path) -> list[Task]:
    payload = json.loads(path.read_text(encoding="utf-8"))
    raw_tasks = payload.get("tasks") or []
    tasks = [parse_task(raw) for raw in raw_tasks]

    seen: set[str] = set()
    for task in tasks:
        if task.id in seen:
            msg = f"duplicate task id in {path.name}: {task.id!r}"
            raise ValueError(msg)
        seen.add(task.id)
    return tasks


def select_tasks(tasks: list[Task], tier: str) -> list[Task]:
    if tier not in TIERS:
        msg = f"unknown tier: {tier!r} (allowed: {sorted(TIERS)})"
        raise ValueError(msg)
    return [t for t in tasks if tier in t.tiers]
