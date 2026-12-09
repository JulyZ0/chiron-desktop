from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any

MAX_STEPS = 50
VALID_STATUSES: frozenset[str] = frozenset({"pending", "in_progress", "completed"})


@dataclass(frozen=True)
class PlanStep:

    id: str
    content: str
    status: str = "pending"
    candidate_files: tuple[str, ...] = ()
    verified_files: tuple[str, ...] = ()
    owner: str = ""
    depends_on: tuple[str, ...] = ()


@dataclass
class Plan:

    steps: list[PlanStep] = field(default_factory=list)
    revision: int = 0


def _as_str_tuple(value: Any) -> tuple[str, ...]:
    if value is None:
        return ()
    if isinstance(value, str):
        value = [value]
    if not isinstance(value, (list, tuple)):
        return ()
    out: list[str] = []
    for item in value:
        text = str(item).strip()
        if text and text not in out:
            out.append(text)
    return tuple(out)


def normalize(raw: Any, *, revision: int = 0) -> tuple[Plan, list[str]]:
    errors: list[str] = []
    if raw is None:
        return Plan(steps=[], revision=revision), errors
    if not isinstance(raw, list):
        return Plan(steps=[], revision=revision), ["plan must be a list of steps"]
    if len(raw) > MAX_STEPS:
        errors.append(f"too many steps ({len(raw)} > {MAX_STEPS})")

    steps: list[PlanStep] = []
    raw_depends: list[tuple[str, ...]] = []
    for index, item in enumerate(raw):
        if not isinstance(item, dict):
            errors.append(f"step[{index}] must be an object")
            continue
        content = str(item.get("content", "")).strip()
        if not content:
            errors.append(f"step[{index}] is missing 'content'")
            continue
        status = str(item.get("status", "pending")).strip() or "pending"
        if status not in VALID_STATUSES:
            errors.append(
                f"step[{index}] has invalid status {status!r} (allowed: {sorted(VALID_STATUSES)})"
            )
            status = "pending"

        candidates = _as_str_tuple(item.get("files") or item.get("candidate_files"))
        verified = _as_str_tuple(item.get("verified") or item.get("verified_files"))
        stray = [f for f in verified if f not in candidates]
        if stray:
            errors.append(
                f"step[{index}] lists verified files not among its candidates: {stray}"
            )

        steps.append(
            PlanStep(
                id=f"t{index + 1}",
                content=content,
                status=status,
                candidate_files=candidates,
                verified_files=verified,
                owner=str(item.get("owner", "")).strip(),
            )
        )
        raw_depends.append(_as_str_tuple(item.get("depends_on") or item.get("depends")))

    known_ids = {s.id for s in steps}
    resolved: list[PlanStep] = []
    for step, deps in zip(steps, raw_depends, strict=True):
        cleaned: list[str] = []
        for dep in deps:
            if dep == step.id:
                errors.append(f"step {step.id} depends on itself")
                continue
            if dep not in known_ids:
                errors.append(f"step {step.id} depends on unknown step {dep!r}")
                continue
            cleaned.append(dep)
        resolved.append(
            PlanStep(
                id=step.id,
                content=step.content,
                status=step.status,
                candidate_files=step.candidate_files,
                verified_files=step.verified_files,
                owner=step.owner,
                depends_on=tuple(cleaned),
            )
        )
    steps = resolved

    errors.extend(_dependency_cycle_errors(steps))

    by_owner: dict[str, int] = {}
    for s in steps:
        if s.status == "in_progress" and s.owner:
            by_owner[s.owner] = by_owner.get(s.owner, 0) + 1
    for owner, count in sorted(by_owner.items()):
        if count > 1:
            errors.append(
                f"owner {owner!r} has {count} steps in_progress (at most one per owner)"
            )
    unowned_in_progress = sum(
        1 for s in steps if s.status == "in_progress" and not s.owner
    )
    if unowned_in_progress > 1:
        errors.append(
            f"at most one unowned step may be in_progress, found {unowned_in_progress}"
        )

    return Plan(steps=steps, revision=revision), errors


def _dependency_cycle_errors(steps: list[PlanStep]) -> list[str]:
    graph = {s.id: list(s.depends_on) for s in steps}
    color: dict[str, int] = {sid: 0 for sid in graph}
    stack: list[str] = []
    errors: list[str] = []

    def visit(node: str) -> bool:
        color[node] = 1
        stack.append(node)
        for dep in graph.get(node, []):
            if color.get(dep, 2) == 1:
                at = stack.index(dep)
                cycle = " -> ".join([*stack[at:], dep])
                errors.append(f"dependency cycle: {cycle}")
                return True
            if color.get(dep, 2) == 0 and visit(dep):
                return True
        stack.pop()
        color[node] = 2
        return False

    for sid in graph:
        if color[sid] == 0 and visit(sid):
            break
    return errors


def validate(plan: Plan) -> list[str]:
    errors: list[str] = []
    if len(plan.steps) > MAX_STEPS:
        errors.append(f"too many steps ({len(plan.steps)} > {MAX_STEPS})")
    known_ids = {s.id for s in plan.steps}
    for step in plan.steps:
        if not step.content.strip():
            errors.append(f"step {step.id} has empty content")
        if step.status not in VALID_STATUSES:
            errors.append(f"step {step.id} has invalid status {step.status!r}")
        stray = [f for f in step.verified_files if f not in step.candidate_files]
        if stray:
            errors.append(f"step {step.id} verifies files it never listed: {stray}")
        for dep in step.depends_on:
            if dep == step.id:
                errors.append(f"step {step.id} depends on itself")
            elif dep not in known_ids:
                errors.append(f"step {step.id} depends on unknown step {dep!r}")

    errors.extend(_dependency_cycle_errors(plan.steps))

    by_owner: dict[str, int] = {}
    for s in plan.steps:
        if s.status == "in_progress" and s.owner:
            by_owner[s.owner] = by_owner.get(s.owner, 0) + 1
    for owner, count in sorted(by_owner.items()):
        if count > 1:
            errors.append(
                f"owner {owner!r} has {count} steps in_progress (at most one per owner)"
            )
    if sum(1 for s in plan.steps if s.status == "in_progress" and not s.owner) > 1:
        errors.append("at most one unowned step may be in_progress")
    return errors


def render(plan: Plan) -> str:
    marks = {"pending": "[ ]", "in_progress": "[~]", "completed": "[x]"}
    lines: list[str] = []
    for step in plan.steps:
        suffix = ""
        if step.verified_files:
            suffix = " ✔" + ",".join(step.verified_files)
        elif step.candidate_files:
            suffix = " ?" + ",".join(step.candidate_files)
        if step.owner:
            suffix += f" @{step.owner}"
        if step.depends_on:
            suffix += " ← " + ",".join(step.depends_on)
        lines.append(f"{marks.get(step.status, '[ ]')} {step.content}{suffix}")
    return "\n".join(lines)


def to_todos(plan: Plan) -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    for s in plan.steps:
        item: dict[str, Any] = {"id": s.id, "content": s.content, "status": s.status}
        if s.candidate_files:
            item["files"] = list(s.candidate_files)
        if s.verified_files:
            item["verified"] = list(s.verified_files)
        if s.owner:
            item["owner"] = s.owner
        if s.depends_on:
            item["depends_on"] = list(s.depends_on)
        out.append(item)
    return out


def ordered(plan: Plan) -> list[PlanStep]:
    return list(plan.steps)
