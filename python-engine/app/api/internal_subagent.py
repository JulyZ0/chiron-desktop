from __future__ import annotations

import asyncio
import logging
import uuid
from typing import Any

from fastapi import APIRouter, HTTPException
from pydantic import BaseModel

logger = logging.getLogger(__name__)

router = APIRouter(tags=["internal"])

_RERUN_TASKS: set[asyncio.Task[Any]] = set()


class InternalSubagentRequest(BaseModel):

    task: str
    tenant_id: int = 0
    user_id: str = ""
    session_id: str = ""
    mode: str = "normal"
    max_turns: int = 40
    allow_write: bool = False
    call_tools: list[str] | None = None
    write_paths: list[str] | None = None
    depth: int = 0
    unattended: bool = False


@router.post("/v1/internal/subagent/run")
async def internal_subagent_run(body: InternalSubagentRequest) -> dict[str, Any]:
    from app.tools.subagent import MAX_DEPTH, MAX_TURNS_CAP

    if not (body.task or "").strip():
        return {"ok": False, "error": "task is required"}
    if not body.tenant_id or not body.user_id:
        logger.warning("internal subagent rejected: missing tenant/user identity")
        return {"ok": False, "error": "tenant_id and user_id are required"}

    depth = max(0, int(body.depth or 0))
    if depth >= MAX_DEPTH:
        return {"ok": False, "error": f"delegation depth exceeded (max {MAX_DEPTH})"}

    from app.main import get_gateway

    gateway = await get_gateway()
    if gateway is None:
        return {"ok": False, "error": "engine gateway unavailable"}

    from app.agent.subagent_runner import SubAgentRunner
    from app.subagent.store import SubagentRunStore

    pool = None
    store = None
    try:
        from app.db import get_pool

        pool = get_pool()
        if pool is not None:
            store = SubagentRunStore(pool)
    except Exception as exc:  # noqa: BLE001 — 落库能力缺失不该阻断委派（与工具层同语义）
        logger.warning("internal subagent: db unavailable (run will not be persisted): %s", exc)

    runner = SubAgentRunner(
        gateway,
        store=store,
        pool=pool,
        depth=depth,
        parent_session_id=body.session_id,
        tenant_id=body.tenant_id,
        user_id=body.user_id,
        background=False,
        allow_write=bool(body.allow_write),
        call_tools=body.call_tools,
        write_paths=body.write_paths,
        unattended=bool(body.unattended),
    )
    try:
        result = await runner.run(
            body.task,
            mode=body.mode or "normal",
            max_turns=max(1, min(int(body.max_turns or 40), MAX_TURNS_CAP)),
        )
    except Exception as exc:  # noqa: BLE001 — 单次委派失败以结构化错误回给调用方
        logger.warning("internal subagent run failed (session=%s): %s", body.session_id, exc)
        return {"ok": False, "error": f"subagent run failed: {str(exc)[:200]}"}

    payload = result.to_tool_payload()
    return {"ok": True, "data": payload if isinstance(payload, dict) else {}}


class InternalSubagentRerunRequest(BaseModel):

    tenant_id: int = 0
    user_id: str = ""
    session_id: str = ""


async def _deliver_rerun_event(payload: Any, runtime_cache: Any, cache_tenant: str) -> None:
    from app.subagent import registry as subagent_registry

    if not isinstance(payload, dict):
        return
    run_id = str(payload.get("run_id") or "")
    if run_id:
        subagent_registry.touch(run_id)
    if runtime_cache is None:
        return
    if run_id:
        await runtime_cache.push_event(run_id=run_id, tenant=cache_tenant, payload=payload)
    await runtime_cache.publish_live_event(payload={**payload, "event_id": uuid.uuid4().hex})


async def _drain_sink_until_done(sink: Any, run_id: str) -> None:
    from app.subagent import registry as subagent_registry

    try:
        while True:
            sink.drain()
            if not subagent_registry.is_active(run_id):
                await asyncio.sleep(0.3)
                sink.drain()
                return
            await asyncio.sleep(0.25)
    except asyncio.CancelledError:
        raise
    except Exception as exc:  # noqa: BLE001 - 冲刷是旁路，失败不能影响子 Agent
        logger.debug("subagent rerun sink drain stopped: %s", str(exc)[:160])


@router.post("/v1/internal/subagent/runs/{run_id}/rerun")
async def internal_subagent_rerun(
    run_id: str, body: InternalSubagentRerunRequest
) -> dict[str, Any]:
    if not (body.user_id or "").strip() or not body.tenant_id:
        logger.warning("internal subagent rerun rejected: missing tenant/user identity")
        raise HTTPException(
            status_code=400, detail={"code": "identity_required",
                                     "error": "tenant_id and user_id are required"}
        )
    session_id = (body.session_id or "").strip()
    if not session_id:
        raise HTTPException(
            status_code=400,
            detail={"code": "session_required", "error": "session_id is required"},
        )

    try:
        from app.main import get_gateway

        gateway = await get_gateway()
    except Exception as exc:  # noqa: BLE001 - 引擎未完成启动时如实报"不可用"
        logger.warning("internal subagent rerun: gateway unavailable: %s", str(exc)[:160])
        gateway = None
    if gateway is None:
        raise HTTPException(
            status_code=503,
            detail={"code": "engine_unavailable", "error": "engine gateway unavailable"},
        )

    from app.agent.event_sink import EventSink

    sink = EventSink(session_id=session_id)
    runtime_cache = None
    try:
        from app.subagent.runtime_cache import get_runtime_cache

        runtime_cache = await get_runtime_cache()
    except Exception as cache_err:  # noqa: BLE001 - 缓存不可用不影响重跑本身
        logger.debug("subagent rerun: runtime cache unavailable: %s", str(cache_err)[:160])
    sink.attach_persistent(
        lambda payload: _deliver_rerun_event(payload, runtime_cache, str(body.tenant_id))
    )

    from app.subagent.rerun import RerunRefusedError, rerun_run
    from app.tools.context import get_all, restore_context, set_tool_context

    snapshot = get_all()
    try:
        set_tool_context(
            session_id=session_id,
            tenant_id=str(body.tenant_id),
            user_id=str(body.user_id),
            gateway=gateway,
            event_sink=sink,
            unattended=True,
        )
        payload = await rerun_run(run_id=run_id)
    except RerunRefusedError as exc:
        logger.info("internal subagent rerun refused (run=%s, code=%s)", run_id, exc.code)
        raise HTTPException(
            status_code=exc.status,
            detail={"code": exc.code or "refused", "error": exc.error},
        ) from exc
    except Exception as exc:  # noqa: BLE001 - 未预期错误也要如实回答
        logger.warning("internal subagent rerun failed (run=%s): %s", run_id, str(exc)[:200])
        raise HTTPException(
            status_code=503,
            detail={"code": "rerun_failed", "error": f"rerun failed: {str(exc)[:160]}"},
        ) from exc
    finally:
        restore_context(snapshot)

    new_run_id = str(payload.get("run_id") or "")
    if new_run_id:
        task = asyncio.create_task(_drain_sink_until_done(sink, new_run_id))
        _RERUN_TASKS.add(task)
        task.add_done_callback(_RERUN_TASKS.discard)

    logger.info(
        "internal subagent rerun accepted: from=%s to=%s session=%s",
        run_id, new_run_id, session_id,
    )
    return {"ok": True, **payload}


class InternalSubagentSteerRequest(BaseModel):

    text: str
    sender: str = "user"
    user_id: str = ""


@router.post("/v1/internal/subagent/runs/{run_id}/steer")
async def internal_subagent_steer(
    run_id: str, body: InternalSubagentSteerRequest
) -> dict[str, Any]:
    from app.agent import steer as steer_mod

    result = await steer_mod.steer(
        run_id, body.text, sender=(body.sender or "user")
    )
    if result.ok:
        logger.info(
            "subagent steer accepted run=%s child_session=%s sender=%s",
            run_id,
            result.child_session[:12],
            body.sender or "user",
        )
        return {"ok": True, "delivery": result.reason or "shared"}

    status = {
        steer_mod.CODE_RUN_NOT_FOUND: 404,
        steer_mod.CODE_RUN_FINISHED: 409,
        steer_mod.CODE_INVALID_MESSAGE: 400,
        steer_mod.CODE_QUEUE_FULL: 429,
        steer_mod.CODE_DELIVERY_FAILED: 503,
    }.get(result.code, 400)
    raise HTTPException(
        status_code=status,
        detail={"code": result.code, "error": result.reason},
    )


class InternalSubagentDispatchRequest(BaseModel):

    task: str
    session_id: str
    tenant_id: int = 0
    user_id: str = ""
    profile: str = ""
    allow_write: bool = False
    max_turns: int = 10


@router.post("/v1/internal/subagent/dispatch")
async def internal_subagent_dispatch(
    body: InternalSubagentDispatchRequest,
) -> dict[str, Any]:
    if not (body.task or "").strip():
        raise HTTPException(status_code=400, detail={"code": "task_required", "error": "task is required"})
    if not (body.session_id or "").strip() or not body.tenant_id or not (body.user_id or "").strip():
        raise HTTPException(
            status_code=400,
            detail={"code": "identity_required", "error": "session_id, tenant_id and user_id are required"},
        )
    try:
        from app.main import get_gateway

        gateway = await get_gateway()
    except Exception:  # noqa: BLE001
        gateway = None
    if gateway is None:
        raise HTTPException(
            status_code=503,
            detail={"code": "engine_unavailable", "error": "engine gateway unavailable"},
        )

    from app.agent.event_sink import EventSink
    from app.subagent.runtime_cache import get_runtime_cache
    from app.tools.context import get_all, restore_context, set_tool_context
    from app.tools.subagent import MAX_TURNS_CAP, subagent

    session_id = body.session_id.strip()
    sink = EventSink(session_id=session_id)
    runtime_cache = None
    try:
        runtime_cache = await get_runtime_cache()
    except Exception as exc:  # noqa: BLE001 - 缓存不可用不影响委派
        logger.debug("subagent dispatch: runtime cache unavailable: %s", str(exc)[:160])
    sink.attach_persistent(
        lambda payload: _deliver_rerun_event(payload, runtime_cache, str(body.tenant_id))
    )

    snapshot = get_all()
    try:
        set_tool_context(
            session_id=session_id,
            tenant_id=str(body.tenant_id),
            user_id=body.user_id,
            gateway=gateway,
            event_sink=sink,
            subagent_depth=0,
            unattended=False,
        )
        result = await subagent(
            task=body.task,
            profile=body.profile or "",
            run_in_background=True,
            allow_write=bool(body.allow_write),
            max_turns=max(1, min(int(body.max_turns or MAX_TURNS_CAP), MAX_TURNS_CAP)),
        )
    finally:
        restore_context(snapshot)

    run_id = str(result.get("run_id") or "") if isinstance(result, dict) else ""
    if not run_id:
        err = result.get("error") if isinstance(result, dict) else "dispatch failed"
        logger.warning("subagent dispatch refused (session=%s): %s", session_id, str(err)[:200])
        raise HTTPException(
            status_code=409,
            detail={"code": "dispatch_refused", "error": str(err or "dispatch refused")[:300]},
        )

    task = asyncio.create_task(_drain_sink_until_done(sink, run_id))
    _RERUN_TASKS.add(task)
    task.add_done_callback(_RERUN_TASKS.discard)
    logger.info("subagent dispatch accepted: run=%s session=%s", run_id, session_id)
    return {"ok": True, "run_id": run_id, "status": "running"}
