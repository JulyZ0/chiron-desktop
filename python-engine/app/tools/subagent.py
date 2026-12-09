from __future__ import annotations

import asyncio
import logging
import os
from typing import Any

from app.subagent import registry as subagent_registry
from app.subagent.budget import from_env as budget_from_env
from app.tools.context import (
    get_all,
    get_gateway,
    get_session_id,
    get_tenant_id,
    get_tenant_id_int,
    get_tool_context,
    get_user_id,
    restore_context,
)
from app.tools.registry import registry

logger = logging.getLogger(__name__)

MAX_TURNS_CAP = 10
MAX_DEPTH = 3

DEFAULT_SYNC_MAX_SECONDS = 300

_store = None



def _expert_system_prompt(expert: str) -> str:
    name = (expert or "").strip()
    if not name:
        return ""

    for item in get_tool_context("experts", []) or []:
        if isinstance(item, dict) and str(item.get("name", "")).strip() == name:
            return str(item.get("system_prompt", "") or "")
    return ""


def _get_store() -> Any:
    global _store
    if _store is not None:
        return _store
    try:
        from app.db import get_pool
        from app.subagent.store import SubagentRunStore

        pool = get_pool()
        if pool is None:
            return None
        _store = SubagentRunStore(pool)
    except Exception as exc:  # noqa: BLE001 - 落库不可用不应阻断委派
        logger.warning("subagent 落库器初始化失败（本次不落库）: %s", str(exc)[:200])
        return None
    return _store


def _sync_wall_seconds(run_in_background: bool, max_seconds: int) -> int:
    if run_in_background or max_seconds:
        return max_seconds
    raw = (os.getenv("SUBAGENT_SYNC_MAX_SECONDS") or "").strip()
    try:
        return max(0, int(raw)) if raw else DEFAULT_SYNC_MAX_SECONDS
    except ValueError:
        return DEFAULT_SYNC_MAX_SECONDS


async def subagent(
    task: str,
    mode: str = "normal",
    max_turns: int = 5,
    expert: str = "",
    profile: str = "",
    run_in_background: bool = True,
    allow_write: bool = False,
    call_tools: list[str] | None = None,
    max_tokens: int = 0,
    max_seconds: int = 0,
    rerun_of: str = "",
    response_schema: dict[str, Any] | None = None,
    inherit_context: bool | int = False,
    resume_context: str = "",
    resumed_from: str = "",
    resume_at_step: int | None = None,
    parent_run_id: str = "",
    description: str = "",
    *,
    target: str = "",
) -> dict[str, Any]:
    if not task.strip():
        return {"error": "task is required"}
    gw = get_gateway()
    if gw is None:
        return {"error": "subagent requires an active agent runtime"}

    depth = int(get_tool_context("subagent_depth", 0) or 0)
    if depth >= MAX_DEPTH:
        return {
            "error": f"delegation depth exceeded (max {MAX_DEPTH})",
            "delegated": False,
            "guidance": (
                f"已到委派深度上限（max {MAX_DEPTH}）：不要调用 subagent，"
                "直接自己完成任务；确实需要拆分时，先把可独立执行的部分做完再汇总。"
            ),
        }

    target_spec = (target or "").strip()
    if target_spec:
        if run_in_background:
            return {
                "error": (
                    "target=... supports synchronous delegation only; "
                    "for a background run use profile=<ref> (or omit both)"
                )
            }
        from app.subagent.registry_targets import target_registry

        resolved = target_registry.resolve(target_spec)
        if isinstance(resolved, str):
            return {"error": resolved}

        from app.agent.event_sink import get_event_sink
        from app.agent.subagent_runner import SubAgentRunner

        async def _run_child(child_task: str, *, profile_ref: str = "") -> Any:
            child = SubAgentRunner(
                gw,
                store=_get_store(),
                pool=_get_pool(),
                depth=depth,
                parent_session_id=get_session_id(),
                turn_id=str(get_tool_context("turn_id", "") or ""),
                tenant_id=get_tenant_id_int(),
                user_id=get_user_id(),
                unattended=bool(get_tool_context("unattended", False)),
                sink=get_event_sink(),
                background=False,
                allow_write=bool(allow_write),
                call_tools=call_tools,
                budget=budget_from_env(
                    max_tokens=max_tokens,
                    max_seconds=_sync_wall_seconds(False, max_seconds),
                ),
                response_schema=response_schema,
                inherit_context=inherit_context,
                parent_messages=(
                    get_tool_context("parent_messages", None) if inherit_context else None
                ),
                resume_context=resume_context,
                resumed_from=resumed_from,
                resume_at_step=resume_at_step,
                parent_run_id=parent_run_id,
                display_name=description,
            )
            return await child.run(
                child_task,
                profile_ref=profile_ref,
                mode=mode or "normal",
                max_turns=max(1, min(int(max_turns or 40), MAX_TURNS_CAP)),
                expert_prompt=_expert_system_prompt(expert),
            )

        from app.subagent.target import SubagentContext

        target_result = await resolved.run(
            task,
            SubagentContext(
                task=task,
                tenant_id=get_tenant_id_int(),
                user_id=get_user_id(),
                session_id=get_session_id(),
                depth=depth,
                mode=mode or "normal",
                run_child=_run_child,
            ),
        )
        to_payload = getattr(target_result, "to_tool_payload", None)
        if callable(to_payload):
            payload = to_payload()
            return payload if isinstance(payload, dict) else {"error": "target payload invalid"}
        if isinstance(target_result, dict):
            return target_result
        return {"error": "target returned an unexpected payload"}

    from app.agent.subagent_runner import SubAgentRunner

    parent_ctx = get_all()
    from app.agent.event_sink import get_event_sink

    runner = SubAgentRunner(
        gw,
        store=_get_store(),
        pool=_get_pool(),
        depth=depth,
        parent_session_id=get_session_id(),
        turn_id=str(get_tool_context("turn_id", "") or ""),
        tenant_id=get_tenant_id_int(),
        user_id=get_user_id(),
        unattended=bool(get_tool_context("unattended", False)),
        sink=get_event_sink(),
        background=bool(run_in_background),
        allow_write=bool(allow_write),
        call_tools=call_tools,
        budget=budget_from_env(
            max_tokens=max_tokens,
            max_seconds=_sync_wall_seconds(run_in_background, max_seconds),
        ),
        response_schema=response_schema,
        inherit_context=inherit_context,
        parent_messages=(
            get_tool_context("parent_messages", None) if inherit_context else None
        ),
        resume_context=resume_context,
        resumed_from=resumed_from,
        resume_at_step=resume_at_step,
        parent_run_id=parent_run_id,
        display_name=description,
    )
    from app.subagent import quota

    quota_owner = quota.new_owner_id()
    quota_tenant = get_tenant_id_int()
    quota_session = get_session_id()
    quota_hit = await quota.acquire(
        owner=quota_owner, tenant_id=quota_tenant, session_id=quota_session
    )
    if quota_hit:
        return quota.rejection_payload(
            quota_hit, tenant_id=quota_tenant, session_id=quota_session
        )

    if run_in_background:
        from app.agent.subagent_runner import new_run_id

        bg_run_id = new_run_id()
        bg_task = asyncio.create_task(
            _drive_background(
                runner,
                bg_run_id,
                task,
                followup_ctx={
                    "session_id": get_session_id(),
                    "tenant_id": get_tenant_id(),
                    "user_id": get_user_id(),
                    "depth": depth,
                },
                profile_ref=profile,
                mode=mode or "normal",
                max_turns=max(1, min(int(max_turns or 40), MAX_TURNS_CAP)),
                expert_prompt=_expert_system_prompt(expert),
                rerun_of=rerun_of,
                quota_owner=quota_owner,
                quota_tenant=quota_tenant,
                quota_session=quota_session,
            ),
            name=f"subagent-bg-{bg_run_id}",
        )
        subagent_registry.register(
            bg_run_id, bg_task,
            session_id=get_session_id(),
            tenant_id=get_tenant_id_int(),
            profile=profile or "",
        )
        logger.info(
            "subagent 后台委派已启动 run_id=%s profile=%s depth=%s",
            bg_run_id,
            profile or "-",
            depth,
        )
        return {
            "status": "async_launched",
            "isAsync": True,
            "run_id": bg_run_id,
            "result_ref": bg_run_id,
            "note": (
                "子 Agent 已在后台独立运行，**本轮父任务不必等它** —— 可以继续做别的事。"
                "用 read_subagent_result(run_id) 取它的产物与进度；它的过程也会以 "
                "subagent.* 事件汇入前端观测面板。注意：后台运行同样消耗 token。"
            ),
        }

    from app.agent.subagent_runner import new_run_id

    sync_run_id = new_run_id()
    work = asyncio.create_task(
        runner.run(
            task,
            run_id=sync_run_id,
            profile_ref=profile,
            mode=mode or "normal",
            max_turns=max(1, min(int(max_turns or 40), MAX_TURNS_CAP)),
            expert_prompt=_expert_system_prompt(expert),
        ),
        name=f"subagent-sync-{sync_run_id}",
    )
    subagent_registry.register(
        sync_run_id, work,
        session_id=get_session_id(),
        tenant_id=get_tenant_id_int(),
        profile=profile or "",
    )
    try:
        result = await work
    except asyncio.CancelledError:
        current = asyncio.current_task()
        if current is not None and current.cancelling():
            if not work.done():
                work.cancel()
                from app.agent.cancellation import terminate_grace_seconds

                try:
                    await asyncio.wait({work}, timeout=terminate_grace_seconds())
                except asyncio.CancelledError:
                    raise
            raise
        return {
            "status": "cancelled",
            "output": "",
            "result_ref": sync_run_id,
            "error": "subagent cancelled (idle timeout / max runtime / stopped by user)",
            "note": (
                "子 Agent 已被中止，本轮没有拿到它的结论。需要的话请重新委派；"
                f"已完成的部分可用 read_subagent_result(run_id='{sync_run_id}') 取。"
            ),
        }
    finally:
        subagent_registry.unregister(sync_run_id)
        restore_context(parent_ctx)
        await quota.release(
            owner=quota_owner, tenant_id=quota_tenant, session_id=quota_session
        )

    payload = result.to_tool_payload()
    if result.status == "failed" and not result.output:
        payload["error"] = result.error or "subagent failed"
    return payload


async def _drive_background(runner: Any, run_id: str, task: str,
                            followup_ctx: dict[str, Any] | None = None,
                            quota_owner: str = "",
                            quota_tenant: int = 0,
                            quota_session: str = "",
                            **kwargs: Any) -> None:
    try:
        result = await runner.run(task, run_id=run_id, **kwargs)
        logger.info(
            "subagent 后台运行结束 run_id=%s status=%s",
            run_id,
            getattr(result, "status", "?"),
        )
        if followup_ctx and followup_ctx.get("session_id"):
            from app.subagent.followup import fire_followup

            fire_followup(
                run_id=run_id,
                session_id=followup_ctx.get("session_id", ""),
                tenant_id=followup_ctx.get("tenant_id", ""),
                user_id=followup_ctx.get("user_id", ""),
                status=getattr(result, "status", "") or "",
                summary=getattr(result, "summary", "") or "",
                profile=getattr(result, "profile", "") or "",
                depth=int(followup_ctx.get("depth", 0) or 0),
            )
    except asyncio.CancelledError:
        logger.info("subagent 后台运行被取消 run_id=%s", run_id)
        raise
    except Exception as exc:  # noqa: BLE001 — 后台任务不能把异常漏给事件循环
        logger.error("subagent 后台运行失败 run_id=%s: %s", run_id, exc, exc_info=True)
    finally:
        subagent_registry.unregister(run_id)
        if quota_owner:
            from app.subagent import quota

            await quota.release(
                owner=quota_owner,
                tenant_id=quota_tenant,
                session_id=quota_session,
            )


def _get_pool() -> Any:
    try:
        from app.db import get_pool

        return get_pool()
    except Exception as exc:  # noqa: BLE001 - None 的语义就是"不落库"
        logger.warning("subagent 连接池不可用（本次子 Agent 不落库）: %s", str(exc)[:200])
        return None


registry.register(
    name="subagent",
    description=(
        "Delegate a task to a child agent that runs in its own session with "
        "its own message history, tool set and budget. Use it to parallelize "
        "independent work (read & summarize several files, draft a report, "
        "research a topic) or to run a specialized Profile (e.g. a read-only "
        "reviewer). Returns a structured payload whose 'output' is a length-capped, "
        "marked-as-untrusted summary; the full transcript stays out of this "
        "conversation and is reachable via 'result_ref'. "
        "Cost note: every subagent run consumes its own tokens (often several times "
        "the parent turn), so delegate deliberately.\n"
        "**Fresh vs fork**: a fresh child (default) starts with an empty history and sees "
        "only the task message plus its runtime environment; a fork child "
        "(inherit_context=true) starts from your most recent messages (filtered and marked "
        "as untrusted data). Pick fresh unless the task genuinely needs your history — "
        "forking widens what the child can see."
    ),
    parameters={
        "type": "object",
        "properties": {
            "task": {"type": "string", "description": "The task for the child agent"},
            "description": {
                "type": "string",
                "default": "",
                "description": (
                    "A 3–5 word display name for this delegation (e.g. 'review auth module'). "
                    "It labels the child run in its first-message context and logs; it does not "
                    "change the tool set, budget or permissions."
                ),
            },
            "profile": {
                "type": "string",
                "default": "",
                "description": (
                    "Optional: id or name of a subagent Profile (agents.kind='subagent'). "
                    "Profiles fix the system prompt, tool whitelist/blacklist, read-only "
                    "flag, model/effort and depth limit. Omit to use a general child agent."
                ),
            },
            "target": {
                "type": "string",
                "default": "",
                "description": (
                    "Optional compiled target: 'profile:<id>' | 'skill:<name>' | "
                    "'workflow:<id>'. Only built-in targets exist (no user-supplied "
                    "callables). Delegation via `target` is **synchronous**; for a "
                    "background run use `profile` instead. 'profile:<id>' is equivalent "
                    "to `profile=<id>`."
                ),
            },
            "response_schema": {
                "type": "object",
                "description": (
                    "Optional JSON Schema. When provided, the child's output is additionally "
                    "extracted into a JSON object conforming to it and returned as `structured` "
                    "(`structured_error` is set instead when extraction fails). The plain-text "
                    "`output` is always returned too — extraction never replaces it."
                ),
            },
            "inherit_context": {
                "type": "boolean",
                "default": False,
                "description": (
                    "Fork the parent's conversation context into the child (default false). "
                    "When true the child sees the most recent parent messages, passed through "
                    "mandatory filters (secret redaction, private result references kept "
                    "unexpanded, workbench-injected system segments dropped) and capped by both "
                    "message count and character budget; it is wrapped as untrusted data. This "
                    "**widens what the child can see** — turn it on deliberately, only when the "
                    "task genuinely needs the parent's history."
                ),
            },
            "mode": {
                "type": "string",
                "enum": ["normal", "code"],
                "default": "normal",
            },
            "max_turns": {
                "type": "integer",
                "default": 5,
                "maximum": MAX_TURNS_CAP,
                "description": f"Child loop turns cap (max {MAX_TURNS_CAP})",
            },
            "run_in_background": {
                "type": "boolean",
                "default": True,
                "description": (
                    "Default **true**: the child is launched in the background and this call "
                    "returns immediately (status='async_launched' plus a run_id) so the turn keeps "
                    "working; collect the result later with read_subagent_result(run_id). "
                    "Set false only when you need the child's output **within this turn** to "
                    "continue — a synchronous child blocks this turn for as long as it runs "
                    "(it is cancellable and wall-clock capped, but the turn still waits). "
                    "Background runs still consume their own tokens."
                ),
            },
            "expert": {
                "type": "string",
                "default": "",
                "description": (
                    "Optional: name of an expert to delegate to, taken from the "
                    "'可委派的专家' list in your system prompt. Names outside that "
                    "list are ignored and the child falls back to a generalist."
                ),
            },
            "allow_write": {
                "type": "boolean",
                "default": False,
                "description": (
                    "Default **false**: the child gets a **read-only** tool set (no write_file / "
                    "edit_file / shell_exec / execute_python …), because it shares your workspace — "
                    "and every write/exec call would additionally require a separate user approval "
                    "(tools_mode=auto), which stalls the run on each step. "
                    "Set true only when the children must actually modify files or run commands; "
                    "prefer a Profile that declares read_only=false for that."
                ),
            },
            "call_tools": {
                "type": "array",
                "items": {"type": "string"},
                "description": (
                    "Optional: **narrow** the child's tool set to the intersection of its own "
                    "set and these names. It can only make the child's surface smaller — names "
                    "outside that set are ignored, so this is never a way to grant more. Useful "
                    "for small read-only chores: e.g. [\"read_file\", \"search_file\"] keeps a "
                    "child from wandering. Omit to leave the child's set unchanged."
                ),
            },
            "max_tokens": {
                "type": "integer",
                "default": 0,
                "description": (
                    "Optional per-run token ceiling (input+output). 0 = use the deployment "
                    "default (SUBAGENT_RUN_MAX_TOKENS). Exceeding it ends the run with "
                    "status=failed and error='budget_exceeded:tokens' instead of burning "
                    "unbounded tokens — use it for exploratory fan-out."
                ),
            },
            "max_seconds": {
                "type": "integer",
                "default": 0,
                "description": (
                    "Optional per-run wall-clock ceiling in seconds. 0 = use the default: "
                    "synchronous runs get SUBAGENT_SYNC_MAX_SECONDS (300s) so a stuck upstream "
                    "cannot hold this turn forever; background runs stay unlimited and are "
                    "reaped by the engine watchdog (SUBAGENT_MAX_RUNTIME)."
                ),
            },
        },
        "required": ["task"],
    },
    handler=subagent,
)
