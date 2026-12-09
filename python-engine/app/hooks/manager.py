from __future__ import annotations

import json
import logging
import re
import time
from dataclasses import dataclass, field
from typing import Any

from app.config import settings
from app.hooks import audit, events, inject
from app.hooks.runner import (
    COMMAND_BLOCKED_PREFIX,
    HookOutcome,
    command_policy_error,
    run_command_hook,
    run_hook,
    run_webhook_hook,
    webhook_target_error,
)
from app.tools.context import to_tenant_int

logger = logging.getLogger(__name__)

OWNER_DEPLOYMENT = "deployment"
OWNER_USER = "user"

HANDLER_PYTHON = "python"
HANDLER_COMMAND = "command"
HANDLER_WEBHOOK = "webhook"

HANDLERS: frozenset[str] = frozenset({HANDLER_PYTHON, HANDLER_COMMAND, HANDLER_WEBHOOK})

DECISION_DENY = "deny"
DECISION_ASK = "ask"

GUARD_DECISIONS: frozenset[str] = frozenset({DECISION_DENY, DECISION_ASK})


class HookDecision(str):

    __slots__ = ("kind",)

    kind: str

    def __new__(cls, reason: str, kind: str = DECISION_DENY) -> HookDecision:
        if kind not in GUARD_DECISIONS:
            raise ValueError(
                f"守卫决定只有 {sorted(GUARD_DECISIONS)}；收到 {kind!r} —— "
                "允许'放行'会让后注册的 hook 覆盖前面的拒绝"
            )
        obj = str.__new__(cls, reason)
        obj.kind = kind
        return obj


@dataclass(frozen=True)
class Hook:

    event: str
    name: str
    code: str = ""
    owner: str = OWNER_DEPLOYMENT
    matcher: str = ""
    matcher_re: re.Pattern[str] | None = field(default=None, repr=False, compare=False)
    handler: str = HANDLER_PYTHON
    command: str = ""
    url: str = ""

    @property
    def target(self) -> str:
        return self.command or self.url


class HookRegistry:

    def __init__(self) -> None:
        self._by_event: dict[str, list[Hook]] = {}

    def add(self, hook: Hook) -> None:
        self._by_event.setdefault(hook.event, []).append(hook)

    def for_event(self, event: str) -> list[Hook]:
        return list(self._by_event.get(event, ()))

    def all(self) -> list[Hook]:
        return [item for hooks_of_event in self._by_event.values() for item in hooks_of_event]

    def clear(self) -> None:
        self._by_event.clear()


def _attr(obj: Any, name: str) -> str:
    return str(getattr(obj, name, "") or "")


def _parse_arguments(tool_call: dict[Any, Any]) -> Any:
    raw = tool_call.get("arguments")
    if isinstance(raw, str):
        try:
            return json.loads(raw)
        except (json.JSONDecodeError, ValueError):
            return raw
    return raw


def _outcome_label(outcome: HookOutcome) -> str:
    if outcome.timed_out:
        return "timeout"
    if not outcome.success:
        return "error"
    return "ok"


def _decision_of(outcome: HookOutcome) -> HookDecision | None:
    if not outcome.success:
        return None
    output = outcome.output
    if not isinstance(output, dict):
        return None
    decision = output.get("decision")
    if decision in ("deny", "block") or output.get("block") is True:
        return HookDecision(
            str(output.get("reason") or output.get("message") or "denied by hook"),
            DECISION_DENY,
        )
    if decision == DECISION_ASK:
        return HookDecision(
            str(output.get("reason") or output.get("message") or "hook requests confirmation"),
            DECISION_ASK,
        )
    return None


def _record_command_exec_audit(context: dict[str, Any], hook: Hook, outcome: HookOutcome) -> None:
    from app.tools.exec_audit import (
        OUTCOME_BLOCKED,
        OUTCOME_ERROR,
        OUTCOME_OK,
        OUTCOME_TIMEOUT,
        record_execution,
    )

    if outcome.timed_out:
        outcome_label = OUTCOME_TIMEOUT
    elif str(outcome.error or "").startswith(COMMAND_BLOCKED_PREFIX):
        outcome_label = OUTCOME_BLOCKED
    elif not outcome.success:
        outcome_label = OUTCOME_ERROR
    else:
        outcome_label = OUTCOME_OK
    record_execution(
        tool="hook_command",
        command=hook.command,
        outcome=outcome_label,
        exit_code=outcome.exit_code,
        reason=outcome.error,
        duration_ms=outcome.duration_ms,
        tenant=str(context.get("tenant_id", "")),
        user=str(context.get("user_id", "")),
        session=str(context.get("session_id", "")),
    )


class HookManager:

    def __init__(self) -> None:
        self.registry = HookRegistry()


    def register(
        self,
        event: str,
        name: str,
        code: str = "",
        *,
        owner: str = OWNER_DEPLOYMENT,
        matcher: str = "",
        handler: str = HANDLER_PYTHON,
        command: str = "",
        url: str = "",
    ) -> bool:
        if event not in events.ALL_EVENTS:
            logger.warning("reject hook %r: unknown event %r", name, event)
            return False
        if handler not in HANDLERS:
            audit.record_hook(
                event=event,
                hook=name,
                owner=owner,
                outcome="register_denied",
                reason=f"unknown handler type {handler!r}",
            )
            logger.warning("reject hook %r on %s: unknown handler type %r", name, event, handler)
            return False
        policy = None
        if handler == HANDLER_COMMAND:
            policy = command_policy_error(command)
        elif handler == HANDLER_WEBHOOK:
            policy = webhook_target_error(url)
        if policy:
            audit.record_hook(
                event=event,
                hook=name,
                owner=owner,
                outcome="register_denied",
                reason=policy,
            )
            logger.warning("reject %s hook %r on %s: %s", handler, name, event, policy)
            return False
        compiled: re.Pattern[str] | None = None
        if matcher:
            if not events.matcher_applies(event):
                audit.record_hook(
                    event=event,
                    hook=name,
                    owner=owner,
                    outcome="register_denied",
                    reason="matcher is only valid on tool events "
                    f"({', '.join(sorted(events.MATCHER_EVENTS))})",
                )
                logger.warning(
                    "reject hook %r on %s: matcher is only valid on tool events", name, event
                )
                return False
            try:
                compiled = re.compile(matcher)
            except re.error as exc:
                audit.record_hook(
                    event=event,
                    hook=name,
                    owner=owner,
                    outcome="register_denied",
                    reason=f"invalid matcher regex: {exc}",
                )
                logger.warning("reject hook %r on %s: invalid matcher regex: %s", name, event, exc)
                return False
        if owner == OWNER_USER and not settings.hooks_allow_user_defined:
            audit.record_hook(
                event=event,
                hook=name,
                owner=OWNER_USER,
                outcome="register_denied",
                reason="user-defined hooks are disabled (hooks_allow_user_defined=false)",
            )
            logger.warning(
                "rejected user-defined hook %r on %s: hooks_allow_user_defined=false",
                name,
                event,
            )
            return False
        self.registry.add(
            Hook(
                event=event,
                name=name,
                code=code,
                owner=owner,
                matcher=matcher,
                matcher_re=compiled,
                handler=handler,
                command=command,
                url=url,
            )
        )
        return True

    def clear(self) -> None:
        self.registry.clear()


    async def _trigger(
        self, event: str, context: dict[str, Any], *, task: Any = None
    ) -> list[tuple[Hook, HookOutcome]]:
        if not settings.hooks_enabled:
            return []
        results: list[tuple[Hook, HookOutcome]] = []
        timeout = float(settings.hooks_timeout_seconds or 5)
        budget = float(settings.hooks_event_budget_seconds or 10)
        deadline = time.monotonic() + budget
        subject = str(context.get(events.MATCHER_SUBJECT_FIELD, ""))
        for hook in self.registry.for_event(event):
            if hook.matcher_re is not None and hook.matcher_re.fullmatch(subject) is None:
                continue
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                audit.record_hook(
                    event=event,
                    hook=hook.name,
                    owner=hook.owner,
                    tenant=str(context.get("tenant_id", "")),
                    user=str(context.get("user_id", "")),
                    session=str(context.get("session_id", "")),
                    outcome="budget_exhausted",
                    reason=f"event budget {budget:g}s exhausted; hook not run",
                )
                logger.warning(
                    "hook %r on %s not run: event budget (%.1fs) exhausted",
                    hook.name,
                    event,
                    budget,
                )
                break
            try:
                if hook.handler == HANDLER_COMMAND:
                    outcome = await run_command_hook(
                        name=hook.name,
                        command=hook.command,
                        context=context,
                        timeout=min(timeout, remaining),
                    )
                elif hook.handler == HANDLER_WEBHOOK:
                    outcome = await run_webhook_hook(
                        name=hook.name,
                        url=hook.url,
                        context=context,
                        timeout=min(timeout, remaining),
                    )
                else:
                    outcome = await run_hook(
                        name=hook.name,
                        code=hook.code,
                        context=context,
                        timeout=min(timeout, remaining),
                    )
            except Exception as exc:  # noqa: BLE001 — hook 失败不影响主流程
                logger.warning("hook %r raised host-side error: %s", hook.name, exc)
                outcome = HookOutcome(
                    success=False,
                    output=None,
                    error=str(exc),
                    exit_code=None,
                    duration_ms=0,
                    timed_out=False,
                )
            audit.record_hook(
                event=event,
                hook=hook.name,
                owner=hook.owner,
                tenant=str(context.get("tenant_id", "")),
                user=str(context.get("user_id", "")),
                session=str(context.get("session_id", "")),
                duration_ms=outcome.duration_ms,
                exit_code=outcome.exit_code,
                outcome=_outcome_label(outcome),
                reason=outcome.error if not outcome.success else None,
                handler=hook.handler,
                command=hook.target or None,
                truncated=outcome.truncated,
            )
            if hook.handler == HANDLER_COMMAND:
                _record_command_exec_audit(context, hook, outcome)
            results.append((hook, outcome))
        if task is not None:
            inject.collect(task, results)
        return results

    def _tool_context(
        self, event: str, task: Any, tool_call: dict[Any, Any], result: Any = None
    ) -> dict[str, Any]:
        return events.build_context(
            event,
            session_id=_attr(task, "session_id"),
            tenant_id=to_tenant_int(_attr(task, "tenant_id")),
            user_id=_attr(task, "user_id"),
            tool_name=str(tool_call.get("name", "")),
            tool_arguments=_parse_arguments(tool_call),
            tool_result=result,
        )

    async def session_start(self, *, task: Any) -> None:
        if not settings.hooks_enabled:
            return
        await self._trigger(
            events.SESSION_START,
            events.build_context(
                events.SESSION_START,
                session_id=_attr(task, "session_id"),
                tenant_id=to_tenant_int(_attr(task, "tenant_id")),
                user_id=_attr(task, "user_id"),
            ),
            task=task,
        )

    async def user_prompt_submit(self, *, task: Any) -> HookDecision | None:
        if not settings.hooks_enabled:
            return None
        context = events.build_context(
            events.USER_PROMPT_SUBMIT,
            session_id=_attr(task, "session_id"),
            tenant_id=to_tenant_int(_attr(task, "tenant_id")),
            user_id=_attr(task, "user_id"),
        )
        for hook, outcome in await self._trigger(events.USER_PROMPT_SUBMIT, context, task=task):
            decision = _decision_of(outcome)
            if decision is None:
                continue
            if decision.kind == DECISION_ASK:
                decision = HookDecision(
                    f"{decision}（ask 在 UserPromptSubmit 上没有可确认的对象，按拒绝处理）",
                    DECISION_DENY,
                )
            audit.record_hook(
                event=events.USER_PROMPT_SUBMIT,
                hook=hook.name,
                owner=hook.owner,
                tenant=str(context.get("tenant_id", "")),
                user=str(context.get("user_id", "")),
                session=str(context.get("session_id", "")),
                duration_ms=outcome.duration_ms,
                exit_code=outcome.exit_code,
                blocked=True,
                outcome=DECISION_DENY,
                reason=str(decision),
                handler=hook.handler,
                command=hook.target or None,
                truncated=outcome.truncated,
            )
            return HookDecision(
                f"blocked by UserPromptSubmit hook '{hook.name}': {decision}", DECISION_DENY
            )
        return None

    async def stop(self, *, task: Any) -> None:
        if not settings.hooks_enabled:
            return
        await self._trigger(
            events.STOP,
            events.build_context(
                events.STOP,
                session_id=_attr(task, "session_id"),
                tenant_id=to_tenant_int(_attr(task, "tenant_id")),
                user_id=_attr(task, "user_id"),
            ),
            task=task,
        )

    async def before_tool_use(
        self, *, task: Any, tool_call: dict[Any, Any]
    ) -> HookDecision | None:
        if not settings.hooks_enabled:
            return None
        context = self._tool_context(events.PRE_TOOL_USE, task, tool_call)
        for hook, outcome in await self._trigger(events.PRE_TOOL_USE, context, task=task):
            decision = _decision_of(outcome)
            if decision is None:
                continue
            audit.record_hook(
                event=events.PRE_TOOL_USE,
                hook=hook.name,
                owner=hook.owner,
                tenant=str(context.get("tenant_id", "")),
                user=str(context.get("user_id", "")),
                session=str(context.get("session_id", "")),
                duration_ms=outcome.duration_ms,
                exit_code=outcome.exit_code,
                blocked=decision.kind == DECISION_DENY,
                outcome=decision.kind,
                reason=str(decision),
                handler=hook.handler,
                command=hook.target or None,
                truncated=outcome.truncated,
            )
            if decision.kind == DECISION_ASK:
                return HookDecision(
                    f"PreToolUse hook '{hook.name}' requests confirmation: {decision}",
                    DECISION_ASK,
                )
            return HookDecision(
                f"blocked by PreToolUse hook '{hook.name}': {decision}", DECISION_DENY
            )
        return None

    async def after_tool_use(self, *, task: Any, tool_call: dict[Any, Any], result: Any) -> None:
        if not settings.hooks_enabled:
            return
        failed = isinstance(result, dict) and bool(result.get("error"))
        event = events.POST_TOOL_USE_FAILURE if failed else events.POST_TOOL_USE
        await self._trigger(event, self._tool_context(event, task, tool_call, result), task=task)

    async def subagent_start(self, *, task: Any, tool_call: dict[Any, Any]) -> None:
        if not settings.hooks_enabled:
            return
        await self._trigger(
            events.SUBAGENT_START,
            self._tool_context(events.SUBAGENT_START, task, tool_call),
            task=task,
        )

    async def subagent_stop(
        self, *, task: Any, tool_call: dict[Any, Any], result: Any = None
    ) -> None:
        if not settings.hooks_enabled:
            return
        await self._trigger(
            events.SUBAGENT_STOP,
            self._tool_context(events.SUBAGENT_STOP, task, tool_call, result),
            task=task,
        )


hooks = HookManager()


def warn_if_user_defined_enabled() -> None:
    if settings.hooks_enabled and settings.hooks_allow_user_defined:
        logger.warning(
            "SECURITY: user-defined lifecycle hooks are ENABLED "
            "(hooks_enabled=true & hooks_allow_user_defined=true) — tenant-provided code "
            "will run in a sandboxed subprocess beside the engine; keep this OFF on SaaS"
        )
        audit.record_hook(
            event="*",
            hook="<startup>",
            owner=OWNER_USER,
            outcome="user_hooks_enabled",
        )
