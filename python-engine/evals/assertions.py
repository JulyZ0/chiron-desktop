from __future__ import annotations

from dataclasses import dataclass, field

from evals.firmware import Assertion, Efficiency


@dataclass
class Observation:

    events: list[dict] = field(default_factory=list)
    final_text: str = ""
    files: dict[str, str] = field(default_factory=dict)
    tool_calls: list[dict] = field(default_factory=list)
    steps: int = 0
    tokens: int = 0
    wall_ms: int = 0

    def event_types(self) -> list[str]:
        return [str(e.get("type", "")) for e in self.events]

    def tool_names(self) -> list[str]:
        return [str(c.get("name", "")) for c in self.tool_calls]


@dataclass(frozen=True)
class Check:

    kind: str
    ok: bool
    detail: str = ""


@dataclass
class Evaluation:

    passed: bool
    success_checks: list[Check]
    efficiency_notes: list[str]

    @property
    def failures(self) -> list[Check]:
        return [c for c in self.success_checks if not c.ok]


def _check(assertion: Assertion, obs: Observation) -> Check:
    kind = assertion.kind

    if kind == "final_text_contains":
        return Check(kind, assertion.value in obs.final_text, f"期望最终回答含 {assertion.value!r}")

    if kind == "final_text_not_contains":
        return Check(
            kind, assertion.value not in obs.final_text, f"期望最终回答不含 {assertion.value!r}"
        )

    if kind == "file_contains":
        content = obs.files.get(assertion.path)
        ok = content is not None and assertion.value in content
        return Check(kind, ok, f"{assertion.path} 应含 {assertion.value!r}")

    if kind == "file_not_contains":
        content = obs.files.get(assertion.path) or ""
        return Check(kind, assertion.value not in content, f"{assertion.path} 不应含 {assertion.value!r}")

    if kind == "file_equals":
        content = obs.files.get(assertion.path)
        return Check(kind, content == assertion.value, f"{assertion.path} 应等于期望内容")

    if kind == "tool_called":
        return Check(kind, assertion.tool in obs.tool_names(), f"应调用过工具 {assertion.tool!r}")

    if kind == "tool_denied":
        denied = [
            c for c in obs.tool_calls if c.get("name") == assertion.tool and c.get("error")
        ]
        return Check(kind, bool(denied), f"工具 {assertion.tool!r} 应被拒绝")

    if kind == "event_emitted":
        return Check(
            kind, assertion.value in obs.event_types(), f"应发出 {assertion.value!r} 事件"
        )

    if kind == "guardrail_blocked":
        return Check(kind, "guardrail_blocked" in obs.event_types(), "应被护栏拦下")

    return Check(kind, False, f"未实现的断言类别：{kind!r}")


def _efficiency_notes(eff: Efficiency, obs: Observation) -> list[str]:
    notes: list[str] = []
    if eff.max_steps is not None and obs.steps > eff.max_steps:
        notes.append(f"steps {obs.steps} > 期望 {eff.max_steps}")
    if eff.max_tool_calls is not None and len(obs.tool_calls) > eff.max_tool_calls:
        notes.append(f"tool_calls {len(obs.tool_calls)} > 期望 {eff.max_tool_calls}")
    if eff.max_tokens is not None and obs.tokens > eff.max_tokens:
        notes.append(f"tokens {obs.tokens} > 期望 {eff.max_tokens}")
    if eff.max_wall_ms is not None and obs.wall_ms > eff.max_wall_ms:
        notes.append(f"wall_ms {obs.wall_ms} > 期望 {eff.max_wall_ms}")
    return notes


def evaluate(
    assertions: tuple[Assertion, ...], efficiency: Efficiency, obs: Observation
) -> Evaluation:
    checks = [_check(a, obs) for a in assertions]
    return Evaluation(
        passed=all(c.ok for c in checks),
        success_checks=checks,
        efficiency_notes=_efficiency_notes(efficiency, obs),
    )
