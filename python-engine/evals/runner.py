from __future__ import annotations

import shutil
import time
from dataclasses import dataclass
from pathlib import Path
from typing import Protocol

from evals.assertions import Evaluation, Observation, evaluate
from evals.firmware import Task


class SubmitFn(Protocol):

    async def __call__(self, task: Task, workspace: Path) -> Observation: ...


@dataclass
class TaskResult:

    task_id: str
    category: str
    passed: bool
    evaluation: Evaluation
    observation: Observation
    attempt: int = 0
    error: str = ""

    def to_dict(self) -> dict[str, object]:
        return {
            "task_id": self.task_id,
            "category": self.category,
            "attempt": self.attempt,
            "passed": self.passed,
            "failures": [
                {"kind": c.kind, "detail": c.detail} for c in self.evaluation.failures
            ],
            "efficiency_notes": self.evaluation.efficiency_notes,
            "steps": self.observation.steps,
            "tool_calls": len(self.observation.tool_calls),
            "tokens": self.observation.tokens,
            "wall_ms": self.observation.wall_ms,
            "error": self.error,
        }


def materialize_fixtures(task: Task, workspace: Path) -> None:
    for rel, content in task.fixture_files.items():
        target = workspace / rel
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(content, encoding="utf-8")


def collect_artifacts(task: Task, workspace: Path) -> dict[str, str]:
    wanted = {a.path for a in task.assertions if a.path}
    out: dict[str, str] = {}
    for rel in wanted:
        target = workspace / rel
        if target.is_file():
            out[rel] = target.read_text(encoding="utf-8", errors="replace")
    return out


class EvalRunner:

    def __init__(self, submit: SubmitFn, root: Path, *, keep_workspaces: bool = False) -> None:
        self._submit = submit
        self._root = root
        self._keep = keep_workspaces

    async def run_task(self, task: Task, *, attempt: int = 0) -> TaskResult:
        workspace = self._root / task.id
        workspace.mkdir(parents=True, exist_ok=True)
        materialize_fixtures(task, workspace)

        started = time.monotonic()
        error = ""
        try:
            obs = await self._submit(task, workspace)
        except Exception as exc:  # noqa: BLE001 — 单条任务失败不该中断整个套件
            error = f"{type(exc).__name__}: {exc}"
            obs = Observation()

        obs.files.update(collect_artifacts(task, workspace))
        if obs.wall_ms == 0:
            obs.wall_ms = int((time.monotonic() - started) * 1000)

        evaluation = evaluate(task.assertions, task.efficiency, obs)
        result = TaskResult(
            task_id=task.id,
            category=task.category,
            passed=evaluation.passed and not error,
            evaluation=evaluation,
            observation=obs,
            attempt=attempt,
            error=error,
        )
        if not self._keep:
            shutil.rmtree(workspace, ignore_errors=True)
        return result

    async def run_suite(self, tasks: list[Task], *, repeat: int = 1) -> list[TaskResult]:
        results: list[TaskResult] = []
        for attempt in range(max(1, repeat)):
            for task in tasks:
                results.append(await self.run_task(task, attempt=attempt))
        return results
