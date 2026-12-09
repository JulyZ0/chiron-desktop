from __future__ import annotations

import logging
from collections.abc import Callable
from typing import Any

from app.subagent.target import SubagentContext, SubagentTarget, parse_target_spec

logger = logging.getLogger(__name__)

BUILTIN_TARGET_PREFIXES: frozenset[str] = frozenset({"profile", "skill", "remote"})

TargetFactory = Callable[[str], SubagentTarget]


def _result(
    *, status: str, output: str = "", error: str = "", profile: str = ""
) -> Any:
    from app.agent.subagent_runner import SubagentRunResult, _wrap_result, new_run_id

    run_id = new_run_id()
    wrapped = _wrap_result(run_id, profile, status, output, False) if output else ""
    return SubagentRunResult(
        run_id=run_id, status=status, output=wrapped, error=error, profile=profile
    )


def _failed(reason: str) -> Any:
    return _result(status="failed", error=reason)


class ProfileTarget:

    prefix = "profile"

    def __init__(self, ref: str) -> None:
        self.ref = ref.strip()

    @property
    def name(self) -> str:
        return f"{self.prefix}:{self.ref}"

    @property
    def description(self) -> str:
        return "Delegate to a Profile-defined sub-agent (same path as profile=<ref>)"

    async def run(self, task: str, ctx: SubagentContext) -> Any:
        if ctx.run_child is None:
            return _failed("profile target requires a child runner")
        return await ctx.run_child(task, profile_ref=self.ref)


class SkillTarget:

    prefix = "skill"

    def __init__(self, name: str) -> None:
        self.skill_name = name.strip()

    @property
    def name(self) -> str:
        return f"{self.prefix}:{self.skill_name}"

    @property
    def description(self) -> str:
        return "Run an installed skill as a sub-agent (prompt/python/shell/http)"

    async def run(self, task: str, ctx: SubagentContext) -> Any:
        from app.tools.skill import skill_run

        params = dict(ctx.args or {})
        params.setdefault("input", task)
        try:
            result = await skill_run(self.skill_name, params)
        except Exception as e:  # noqa: BLE001 — 目标失败要以**结构化结果**回给父模型
            return _failed(f"skill {self.skill_name!r} raised: {e}")
        if not isinstance(result, dict):
            return _failed(f"skill {self.skill_name!r} returned an unexpected payload")
        if result.get("error"):
            return _failed(f"skill {self.skill_name!r}: {result['error']}")
        return _result(
            status="completed", output=str(result.get("output", "")), profile=self.name
        )


class TargetRegistry:

    def __init__(self) -> None:
        self._factories: dict[str, TargetFactory] = {}

    def register(
        self, prefix: str, factory: TargetFactory, *, builtin: bool = False
    ) -> bool:
        key = (prefix or "").strip().lower()
        if key not in BUILTIN_TARGET_PREFIXES:
            logger.warning("target registry rejected unknown prefix %r", prefix)
            return False
        if not builtin:
            logger.warning("target registry rejected non-builtin registration %r", key)
            return False
        self._factories[key] = factory
        return True

    @property
    def prefixes(self) -> tuple[str, ...]:
        return tuple(sorted(self._factories))

    def allowed_specs(self) -> str:
        return " | ".join(f"{p}:<ref>" for p in self.prefixes) or "(none)"

    def resolve(self, spec: str) -> SubagentTarget | str:
        prefix, ref = parse_target_spec(spec)
        if not prefix:
            return (
                f"invalid target {spec!r}: expected '<prefix>:<ref>' "
                f"(allowed: {self.allowed_specs()})"
            )
        factory = self._factories.get(prefix)
        if factory is None:
            return (
                f"unknown target prefix {prefix!r} (allowed: {self.allowed_specs()})"
            )
        if not ref:
            return f"target {spec!r} is missing its reference (expected '{prefix}:<ref>')"
        return factory(ref)


target_registry = TargetRegistry()
target_registry.register("profile", ProfileTarget, builtin=True)
target_registry.register("skill", SkillTarget, builtin=True)

from app.subagent.remote import RemoteSubagentTarget  # noqa: E402 — 置尾以避免 import 环

target_registry.register("remote", RemoteSubagentTarget, builtin=True)




def failed_result(reason: str) -> Any:
    return _failed(reason)


def result_from_payload(payload: dict[str, Any]) -> Any:
    from app.agent.subagent_runner import SubagentRunResult, new_run_id

    raw_usage = payload.get("usage")
    usage: dict[str, Any] = raw_usage if isinstance(raw_usage, dict) else {}
    run_id = str(payload.get("result_ref") or payload.get("run_id") or "") or new_run_id()
    return SubagentRunResult(
        run_id=run_id,
        status=str(payload.get("status") or "completed"),
        output=str(payload.get("output") or ""),
        summary=str(payload.get("summary") or ""),
        input_tokens=int(usage.get("input_tokens") or 0),
        output_tokens=int(usage.get("output_tokens") or 0),
        steps=int(usage.get("steps") or 0),
        truncated=bool(payload.get("truncated")),
        error=str(payload.get("error") or ""),
        profile=str(payload.get("profile") or ""),
    )
