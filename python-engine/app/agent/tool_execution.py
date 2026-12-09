from __future__ import annotations

import json
import logging
from typing import Any, cast

from app.agent.runtime_types import AgentEvent, AgentTask
from app.tools.context import to_tenant_int
from app.tools.registry import registry as local_tool_registry

logger = logging.getLogger(__name__)

SUBAGENT_TOOL = "subagent"


def _truncation_recovery_hint(tool_name: str) -> str:
    if tool_name == "write_file":
        return (
            "Do NOT resend the same content — it exceeds the output budget and will be "
            "truncated again. Split the file: send the first chunk with "
            "`write_file(path, content)` and each remaining chunk with "
            "`write_file(path, content, append=true)`."
        )
    if tool_name == "edit_file":
        return (
            "Do NOT resend the same edit — it exceeds the output budget. Split it into "
            "several smaller `edit_file` calls, each replacing a smaller unique snippet, "
            "or write the file in chunks via `write_file(..., append=true)`."
        )
    if tool_name == "todo_write":
        return (
            "Do NOT resend the same list. Keep the checklist short (one line per item) and send fewer items per call."
        )
    return (
        "Do NOT resend the same call — it exceeds the output budget and will be truncated "
        "again. Reduce the payload (smaller chunk, narrower scope), or split the work into "
        "several smaller calls."
    )


def _record_recovery(state: Any, tool_name: Any, verdict: Any, targs: dict[str, Any], result: Any) -> None:
    from app.agent import recovery as _recovery_mod

    if isinstance(result, dict) and result.get("error"):
        state.record_failure(
            _recovery_mod.Failure(
                fingerprint=_recovery_mod.fingerprint(str(tool_name), targs),
                tool_name=str(tool_name),
                level=str(getattr(verdict, "level", "") or ""),
                reason=str(result.get("error"))[:200],
            )
        )
    else:
        state.record_success()


async def guarded_execute_tool(
    runtime: Any, tool_call: dict[Any, Any], task: AgentTask, *, allow_approval: bool = True
) -> tuple[dict[Any, Any] | None, AgentEvent | None]:
    tool_name = tool_call["name"]
    try:
        targs = (
            json.loads(tool_call["arguments"]) if isinstance(tool_call["arguments"], str) else tool_call["arguments"]
        )
    except (json.JSONDecodeError, TypeError):
        logger.warning(
            "Tool %s has invalid JSON arguments (possibly truncated); refusing to execute",
            tool_name,
        )
        return {
            "error": (
                f"Tool '{tool_name}' arguments are not valid JSON (possibly "
                f"truncated by max_tokens); not executed. "
                f"{_truncation_recovery_hint(tool_name)}"
            )
        }, None
    from app.agent.guards import SESSION_MODE_ASK, ToolVerdict

    verdict = runtime._tool_guard.evaluate(
        tool_name,
        targs or {},
        runtime._current_mode,
        getattr(runtime, "_current_plan_phase", ""),
    )

    broker_requires_approval = False
    if verdict.second_check:
        from app.tools import broker

        try:
            decision = await broker.authorize(
                tool_name,
                targs or {},
                tenant_id=to_tenant_int(getattr(task, "tenant_id", 0)),
                user_id=getattr(task, "user_id", ""),
                session_id=getattr(task, "session_id", ""),
                tool_call_id=tool_call.get("id") or tool_name,
                tools_mode=runtime._current_mode,
                plan_phase=getattr(runtime, "_current_plan_phase", ""),
                plan_epoch=getattr(runtime, "_current_plan_epoch", 0),
            )
        except Exception as exc:  # noqa: BLE001 - 拿不到授权就不执行
            logger.error("tool broker unavailable, refusing %s: %s", tool_name, exc)
            return {"error": (f"Tool '{tool_name}' was NOT executed: authorization service unavailable ({exc})")}, None

        if not decision.get("allowed", False):
            reason = decision.get("reason") or "not allowed by server policy"
            logger.warning("tool broker denied %s: %s", tool_name, reason)
            return {"error": f"Tool '{tool_name}' denied by server policy: {reason}"}, None

        if decision.get("requires_user_approval"):
            broker_requires_approval = True
        if decision.get("requires_user_approval") and verdict.action == "allow":
            logger.info(
                "tool broker tightened %s to confirm (mode=%s enforced=%s)",
                tool_name,
                runtime._current_mode,
                decision.get("enforced"),
            )
            verdict = ToolVerdict(
                "confirm",
                reason=f"server requires approval (level={decision.get('level')})",
                risk_level="high",
                level=verdict.level,
                second_check=True,
            )

    if verdict.action == "block":
        logger.warning("Tool guard blocked %s reason=%s", tool_name, verdict.reason)
        return {"error": f"Tool '{tool_name}' blocked by guard: {verdict.reason}"}, None
    if verdict.action == "confirm":
        from app.agent.guardian import may_release as guardian_may_release
        from app.agent.guardian import summarize_reason

        assessment = (
            None
            if runtime._current_mode == SESSION_MODE_ASK
            else await runtime._guardian_review(tool_call, task, verdict, targs)
        )
        from app.agent.tool_policy import COMMAND_TOOLS

        level_is_declared = tool_name not in COMMAND_TOOLS
        if (
            assessment is not None
            and not broker_requires_approval
            and guardian_may_release(
                verdict.level,
                assessment,
                targs,
                level_is_declared=level_is_declared,
            )
        ):
            logger.info(
                "guardian released %s (level=%s declared=%s risk=%s): %s",
                tool_name,
                verdict.level,
                level_is_declared,
                assessment.risk_level,
                summarize_reason(assessment.rationale),
            )
            verdict = ToolVerdict(
                "allow",
                reason=f"released by security review (risk={assessment.risk_level})",
                risk_level=assessment.risk_level,
                level=verdict.level,
                second_check=verdict.second_check,
            )
        elif assessment is not None and assessment.outcome == "deny":
            logger.warning(
                "guardian denied %s (level=%s risk=%s): %s",
                tool_name,
                verdict.level,
                assessment.risk_level,
                summarize_reason(assessment.rationale),
            )
            return {"error": (f"Tool '{tool_name}' denied by security review: {assessment.rationale}")}, None
        else:
            logger.info(
                "security review kept %s for human approval "
                "(level=%s declared=%s broker_requires_approval=%s "
                "assessment=%s failed=%s reason=%s)",
                tool_name,
                verdict.level,
                level_is_declared,
                broker_requires_approval,
                "none" if assessment is None else assessment.outcome,
                bool(assessment is not None and assessment.failed),
                "n/a" if assessment is None else summarize_reason(assessment.rationale, 120),
            )
    if verdict.action == "confirm":
        if not allow_approval:
            return {
                "error": (
                    f"Tool '{tool_name}' requires user confirmation, but it ran inside a "
                    "concurrent batch where approval is impossible — re-issue it as a "
                    "standalone call"
                )
            }, None
        return None, await runtime._begin_approval(tool_call, task, level=str(verdict.level or ""), targs=targs)
    recovery_state = getattr(runtime, "_recovery", None)
    if recovery_state is not None:
        from app.agent import recovery as _recovery_mod

        rdec = _recovery_mod.decide(
            tool_name=str(tool_name),
            level=str(verdict.level or ""),
            args=targs,
            state=recovery_state,
        )
        if rdec.action == _recovery_mod.Action.REVIEW:
            logger.warning("recovery gate (REVIEW): %s", rdec.reason)
            return {"error": f"Recovery required: {rdec.reason}"}, None

    logger.info("Executing tool %s (id=%s)", tool_name, tool_call.get("id"))
    result, ask_reason = await runtime._execute_tool(tool_call, task)
    if recovery_state is not None:
        _record_recovery(recovery_state, tool_name, verdict, targs, result)
    if ask_reason is None:
        return result, None

    logger.info("PreToolUse hook asks for confirmation on %s — routing to approval", tool_name)
    if not allow_approval:
        return {
            "error": (
                f"PreToolUse hook requires confirmation for '{tool_name}' ({ask_reason}), "
                "but it ran inside a concurrent batch where approval is impossible — "
                "re-issue it as a standalone call"
            )
        }, None
    return None, await runtime._begin_approval(
        tool_call, task, level=str(verdict.level or ""), targs=targs, reason=ask_reason
    )


async def execute_tool(
    runtime: Any, tool_call: dict[Any, Any], task: AgentTask, *, approved: bool = False
) -> tuple[dict[Any, Any], str | None]:
    from app.hooks import DECISION_ASK, hooks

    tool_name = str(tool_call["name"])

    decision = await hooks.before_tool_use(task=task, tool_call=tool_call)
    if decision is not None:
        if decision.kind == DECISION_ASK:
            if not approved:
                return {}, str(decision)
            logger.info("PreToolUse hook asked again after approval for %s — proceeding", tool_name)
        else:
            return {"error": decision}, None

    is_subagent = tool_name == SUBAGENT_TOOL
    if is_subagent:
        await hooks.subagent_start(task=task, tool_call=tool_call)

    from app.agent.cancellation import run_tool_with_cancellation

    result, cancelled = await run_tool_with_cancellation(
        runtime,
        tool_call,
        task,
        dispatch=lambda: runtime._dispatch_tool(tool_call, task),
    )
    if cancelled:
        logger.info(
            "tool %s cancelled while running (id=%s outcome=%s)",
            tool_name,
            tool_call.get("id"),
            (result or {}).get("outcome") if isinstance(result, dict) else "?",
        )

    if is_subagent:
        await hooks.subagent_stop(task=task, tool_call=tool_call, result=result)
    await hooks.after_tool_use(task=task, tool_call=tool_call, result=result)
    return result, None


async def dispatch_tool(runtime: Any, tool_call: dict[Any, Any], task: AgentTask) -> dict[Any, Any]:
    from app.tools.context import get_tool_context, tool_call_scope

    call_id = str(tool_call.get("id") or tool_call.get("name") or "")
    turn_span = str(get_tool_context("span_id", "") or "")
    tool_span = f"{turn_span}:tool:{call_id}" if turn_span else ""
    with tool_call_scope(call_id, span_id=tool_span):
        return cast(dict[Any, Any], await runtime._dispatch_tool_inner(tool_call, task))


async def dispatch_tool_inner(runtime: Any, tool_call: dict[Any, Any], task: AgentTask) -> dict[Any, Any]:
    tool_name = tool_call["name"]
    tool_arguments = tool_call["arguments"]

    try:
        params = json.loads(tool_arguments) if isinstance(tool_arguments, str) else tool_arguments
    except json.JSONDecodeError:
        params = {"raw": tool_arguments}

    from app.agent.write_claim import FILE_WRITE_TOOLS, claim, path_of, release
    from app.tools.context import get_session_id

    claimed_path = ""
    claim_owner = ""
    if tool_name in FILE_WRITE_TOOLS:
        claimed_path = path_of(tool_name, params if isinstance(params, dict) else None)
        claim_owner = get_session_id() or ""
        if claimed_path and claim_owner:
            ok, holder = claim(claimed_path, claim_owner)
            if not ok:
                logger.warning("write claim denied: %s is being written by %s", claimed_path, holder)
                return {
                    "error": (
                        f"file '{claimed_path}' is currently being written by another "
                        f"agent ({holder}); wait for it to finish or edit a different file"
                    )
                }

    if local_tool_registry.get(tool_name) is not None:
        try:
            return await local_tool_registry.execute(tool_name, params or {})
        except Exception as e:
            logger.error("Local tool execution failed (%s): %s", tool_name, e)
            return {"error": str(e)}
        finally:
            if claimed_path and claim_owner:
                release(claimed_path, claim_owner)

    if runtime._tool_executor:
        try:
            result: dict[Any, Any] = await runtime._tool_executor.execute(
                tool_name=tool_name,
                params=params,
                tenant_id=task.tenant_id,
                user_id=task.user_id,
            )
            return result
        except Exception as e:
            logger.error("Tool execution failed (%s): %s", tool_name, e)
            return {"error": str(e)}

    return {"error": f"Tool '{tool_name}' not implemented"}
