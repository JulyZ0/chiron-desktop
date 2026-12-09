from __future__ import annotations

import logging
from collections import defaultdict
from dataclasses import dataclass, field

from evals.runner import TaskResult

logger = logging.getLogger(__name__)


def _redact(text: str) -> str:
    try:
        from app.subagent.redact import redact_text
    except ImportError:
        logger.warning("redact 规则集不可用，报告未脱敏（%d chars）", len(text))
        return text
    safe, _hits = redact_text(text)
    return safe


@dataclass
class TaskSummary:

    task_id: str
    category: str
    attempts: int
    passes: int
    avg_steps: float
    avg_tool_calls: float
    avg_tokens: float
    avg_wall_ms: float
    failures: list[str] = field(default_factory=list)

    @property
    def pass_rate(self) -> float:
        return self.passes / self.attempts if self.attempts else 0.0

    @property
    def ever_passed(self) -> bool:
        return self.passes > 0

    def to_dict(self) -> dict[str, object]:
        return {
            "task_id": self.task_id,
            "category": self.category,
            "attempts": self.attempts,
            "passes": self.passes,
            "pass_rate": round(self.pass_rate, 4),
            "avg_steps": round(self.avg_steps, 2),
            "avg_tool_calls": round(self.avg_tool_calls, 2),
            "avg_tokens": round(self.avg_tokens, 1),
            "avg_wall_ms": round(self.avg_wall_ms, 1),
            "failures": self.failures,
        }


@dataclass
class SuiteReport:

    suite: str
    agent: str
    tasks: list[TaskSummary]
    repeat: int = 1

    @property
    def pass_at_k(self) -> float:
        if not self.tasks:
            return 0.0
        return sum(1 for t in self.tasks if t.ever_passed) / len(self.tasks)

    @property
    def avg_at_k(self) -> float:
        if not self.tasks:
            return 0.0
        return sum(t.pass_rate for t in self.tasks) / len(self.tasks)

    def by_category(self) -> dict[str, dict[str, float]]:
        buckets: dict[str, list[TaskSummary]] = defaultdict(list)
        for task in self.tasks:
            buckets[task.category].append(task)
        out: dict[str, dict[str, float]] = {}
        for category, items in sorted(buckets.items()):
            out[category] = {
                "tasks": float(len(items)),
                "pass_at_k": round(
                    sum(1 for t in items if t.ever_passed) / len(items), 4
                ),
                "avg_at_k": round(sum(t.pass_rate for t in items) / len(items), 4),
                "avg_steps": round(sum(t.avg_steps for t in items) / len(items), 2),
            }
        return out

    def to_dict(self) -> dict[str, object]:
        return {
            "suite": self.suite,
            "agent": self.agent,
            "repeat": self.repeat,
            "pass@k": round(self.pass_at_k, 4),
            "avg@k": round(self.avg_at_k, 4),
            "by_category": self.by_category(),
            "tasks": [t.to_dict() for t in self.tasks],
        }


def summarize(task_id: str, category: str, results: list[TaskResult]) -> TaskSummary:
    count = len(results)
    failures: list[str] = []
    for r in results:
        for check in r.evaluation.failures:
            failures.append(f"attempt{r.attempt}: {check.kind} — {_redact(check.detail)}")
        if r.error:
            failures.append(f"attempt{r.attempt}: error — {_redact(r.error)}")

    def _avg(selector) -> float:
        if not count:
            return 0.0
        return sum(selector(r) for r in results) / count

    return TaskSummary(
        task_id=task_id,
        category=category,
        attempts=count,
        passes=sum(1 for r in results if r.passed),
        avg_steps=_avg(lambda r: r.observation.steps),
        avg_tool_calls=_avg(lambda r: len(r.observation.tool_calls)),
        avg_tokens=_avg(lambda r: r.observation.tokens),
        avg_wall_ms=_avg(lambda r: r.observation.wall_ms),
        failures=failures,
    )


def build_report(
    *, suite: str, agent: str, results: list[TaskResult], repeat: int = 1
) -> SuiteReport:
    grouped: dict[str, list[TaskResult]] = defaultdict(list)
    categories: dict[str, str] = {}
    for result in results:
        grouped[result.task_id].append(result)
        categories[result.task_id] = result.category

    tasks = [
        summarize(task_id, categories[task_id], items)
        for task_id, items in grouped.items()
    ]
    tasks.sort(key=lambda t: t.task_id)
    return SuiteReport(suite=suite, agent=agent, tasks=tasks, repeat=repeat)


def compare(reports: dict[str, SuiteReport]) -> dict[str, object]:
    table: dict[str, object] = {}
    for agent, report in reports.items():
        table[agent] = {
            "pass@k": round(report.pass_at_k, 4),
            "avg@k": round(report.avg_at_k, 4),
            "by_category": report.by_category(),
        }

    categories: set[str] = set()
    for report in reports.values():
        categories |= set(report.by_category())
    diffs: dict[str, dict[str, float]] = {}
    for category in sorted(categories):
        row: dict[str, float] = {}
        for agent, report in reports.items():
            row[agent] = report.by_category().get(category, {}).get("pass_at_k", 0.0)
        if len(row) >= 2:
            row["_spread"] = round(max(row.values()) - min(row.values()), 4)
        diffs[category] = row
    table["by_category_diff"] = diffs
    return table
