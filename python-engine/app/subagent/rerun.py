from __future__ import annotations

import logging
from typing import Any

from app.subagent.access import RUN_ACCESS_CLAUSE


logger = logging.getLogger(__name__)

RERUNNABLE = ("completed", "failed", "cancelled", "lost", "partial")

RERUN_RUN_SQL = f"""
SELECT id, task, profile_name, read_only, status, depth
  FROM subagent_runs
 WHERE id = $1{RUN_ACCESS_CLAUSE}
"""


class RerunRefusedError(Exception):

    def __init__(self, status: int, error: str, code: str = "") -> None:
        super().__init__(error)
        self.status = int(status)
        self.error = str(error)
        self.code = str(code or "")


def _session_id() -> str:
    from app.tools.context import get_session_id

    return get_session_id()


def _tenant_id() -> int:
    from app.tools.context import get_tenant_id_int

    return get_tenant_id_int()


def _user_id() -> str:
    from app.tools.context import get_user_id

    return get_user_id()


def _pool() -> Any:
    try:
        from app.db import get_pool

        return get_pool()
    except Exception as exc:  # noqa: BLE001
        logger.warning("subagent rerun: db unavailable (%s)", str(exc)[:160])
        return None


async def load_rerun_target(
    *, run_id: str, pool: Any = None
) -> dict[str, Any]:
    rid = (run_id or "").strip()
    if not rid:
        raise RerunRefusedError(400, "run_id is required", "invalid")
    session_id = _session_id()
    if not session_id:
        raise RerunRefusedError(
            409,
            "no active session context: a rerun must be dispatched into a session",
            "no_session",
        )
    tenant_id = _tenant_id()
    user_id = _user_id()
    pool = pool if pool is not None else _pool()
    if pool is None:
        raise RerunRefusedError(503, "database unavailable", "store_unavailable")

    try:
        row = await pool.fetchrow(RERUN_RUN_SQL, rid, tenant_id, user_id, session_id)
    except Exception as exc:  # noqa: BLE001 - 表缺失 / 老库缺列
        logger.warning("rerun 查询失败（run=%s）: %s", rid, str(exc)[:200])
        raise RerunRefusedError(
            503, "subagent run store unavailable (check migrations)", "store_unavailable"
        ) from exc
    if not row:
        raise RerunRefusedError(404, f"subagent run not found: {rid}", "not_found")

    status = str(row["status"] or "")
    if status not in RERUNNABLE:
        raise RerunRefusedError(
            409,
            f"run {rid} is {status or 'unknown'}; only finished runs can be rerun "
            f"({', '.join(RERUNNABLE)}) — a running one already has an owner",
            "run_not_terminal",
        )
    return dict(row)


async def rerun_run(*, run_id: str, task_override: str = "") -> dict[str, Any]:
    row = await load_rerun_target(run_id=run_id)

    rid = str(row.get("id") or "").strip()
    task = (task_override or "").strip() or str(row.get("task") or "").strip()
    if not task:
        raise RerunRefusedError(
            409,
            f"run {rid} has no stored task to rerun; resend the task from the composer",
            "task_missing",
        )

    from app.tools.context import get_all, restore_context, set_tool_context
    from app.tools.subagent import MAX_DEPTH
    from app.tools.subagent import subagent as delegate

    original_depth = max(0, int(row.get("depth") or 1))
    depth = min(original_depth, max(0, MAX_DEPTH - 1))

    snapshot = get_all()
    try:
        set_tool_context(subagent_depth=depth)
        result = await delegate(
            task=task,
            profile=str(row.get("profile_name") or ""),
            run_in_background=True,
            allow_write=not bool(row.get("read_only")),
            rerun_of=rid,
            parent_run_id=rid,
        )
    except RerunRefusedError:
        raise
    except Exception as exc:  # noqa: BLE001 - 派发失败要如实返回
        logger.warning("subagent rerun 派发失败（run=%s）: %s", rid, str(exc)[:200])
        raise RerunRefusedError(503, f"rerun failed: {str(exc)[:160]}", "dispatch_failed") from exc
    finally:
        restore_context(snapshot)

    if not isinstance(result, dict):
        raise RerunRefusedError(503, "unexpected dispatch result", "dispatch_failed")
    if result.get("error"):
        raise RerunRefusedError(503, str(result["error"]), "dispatch_refused")

    new_run_id = str(result.get("run_id") or "").strip()
    if not new_run_id:
        raise RerunRefusedError(503, "dispatch returned no run_id", "dispatch_failed")

    logger.info("subagent rerun launched: from=%s to=%s", rid, new_run_id)
    payload = {
        "status": "async_launched",
        "run_id": new_run_id,
        "result_ref": new_run_id,
        "rerun_of": rid,
        "parent_run_id": rid,
        "depth": depth + 1,
    }
    if result.get("profile"):
        payload["profile"] = result["profile"]
    return payload
