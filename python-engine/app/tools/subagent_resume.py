from __future__ import annotations

import logging
from typing import Any

from app.config import settings
from app.subagent.access import RUN_ACCESS_CLAUSE
from app.subagent.rerun import RERUNNABLE
from app.subagent.resume import build_resume_context
from app.tools.context import get_session_id, get_tenant_id, get_user_id
from app.tools.registry import registry

logger = logging.getLogger(__name__)

RUN_SQL = f"""
SELECT id, task, profile_name, read_only, status, depth
  FROM subagent_runs
 WHERE id = $1{RUN_ACCESS_CLAUSE}
"""

STEPS_SQL = """
SELECT seq, kind, role, tool_name, content
  FROM subagent_run_steps
 WHERE run_id = $1
   AND ($2::int = 0 OR seq < $2::int)
 ORDER BY seq
"""


async def resume_subagent(run_id: str, instruction: str, at_step: int = 0) -> dict[str, Any]:
    if not settings.subagent_resume_enabled:
        return {
            "error": (
                "resume_subagent is disabled on this deployment "
                "(set SUBAGENT_RESUME_ENABLED=true to enable it)"
            )
        }
    run_id = (run_id or "").strip()
    if not run_id:
        return {"error": "run_id is required"}
    goal = (instruction or "").strip()
    if not goal:
        return {
            "error": (
                "instruction is required — resuming needs a new goal; to re-run the same task "
                "use rerun_subagent(run_id)"
            )
        }
    step = int(at_step or 0)
    if step < 0:
        return {"error": "at_step must be >= 0 (0 = resume all recorded steps)"}

    try:
        from app.db import get_pool

        pool = get_pool()
    except Exception as exc:  # noqa: BLE001
        return {"error": f"database unavailable: {str(exc)[:120]}"}
    if pool is None:
        return {"error": "database unavailable"}

    root_session_id = get_session_id()
    if not root_session_id:
        return {"error": "no active session context"}
    try:
        row = await pool.fetchrow(
            RUN_SQL, run_id, get_tenant_id(), get_user_id(), root_session_id
        )
    except Exception as exc:  # noqa: BLE001 — 表缺失 / 老库没有这两列等
        logger.warning("resume_subagent 查询失败: %s", str(exc)[:200])
        return {"error": "subagent run store unavailable (check migrations)"}
    if not row:
        return {
            "error": (
                f"subagent run not found: {run_id} (or it belongs to another tenant/session)"
            )
        }

    status = str(row["status"] or "")
    if status not in RERUNNABLE:
        return {
            "error": (
                f"run {run_id} is {status or 'unknown'}; only finished runs can be resumed "
                f"({', '.join(RERUNNABLE)}) — a running one already has an owner"
            ),
            "status": status,
        }

    try:
        steps = await pool.fetch(STEPS_SQL, run_id, step)
    except Exception as exc:  # noqa: BLE001 — 步骤表缺失等
        logger.warning("resume_subagent 读取步骤失败: %s", str(exc)[:200])
        return {"error": "subagent step store unavailable (check migrations)"}
    context = build_resume_context(
        [dict(r) for r in (steps or [])], run_id=run_id, at_step=step or None
    )
    if not context:
        logger.info("resume_subagent: run %s has no recorded steps at at_step=%s", run_id, step)

    from app.tools.subagent import subagent as delegate

    try:
        result = await delegate(
            task=goal,
            profile=str(row["profile_name"] or ""),
            run_in_background=True,
            allow_write=not bool(row["read_only"]),
            resume_context=context.text,
            resumed_from=run_id,
            resume_at_step=step or None,
        )
    except Exception as exc:  # noqa: BLE001 - 派发失败要如实返回
        logger.warning("resume_subagent 派发失败: %s", str(exc)[:200])
        return {"error": f"resume failed: {str(exc)[:160]}"}

    if isinstance(result, dict) and result.get("error"):
        return result
    if isinstance(result, dict):
        result["resumed_from"] = run_id
        result["resume_at_step"] = step or None
        result["resumed_steps"] = context.used_steps
        result["resumed_truncated"] = context.truncated
        result.pop("note", None)
    logger.info(
        "subagent resumed: from=%s steps=%d at_step=%s",
        run_id,
        context.used_steps,
        step or "all",
    )
    return result if isinstance(result, dict) else {"error": "unexpected dispatch result"}


registry.register(
    name="resume_subagent",
    description=(
        "**Continue** a finished subagent run along its own recorded steps, optionally forking "
        "from an earlier step — instead of re-running it from scratch. Use it when a run ended "
        "(failed / cancelled / lost) but its recorded work is still useful and you only need to "
        "carry on with a new goal. To simply re-run the SAME task use rerun_subagent instead. "
        "The original run is never modified: resuming creates a NEW run with "
        "resumed_from=<run_id>, and keeps its read-only setting."
    ),
    parameters={
        "type": "object",
        "properties": {
            "run_id": {
                "type": "string",
                "description": "The finished run to continue (from subagent or list_subagent_runs)",
            },
            "instruction": {
                "type": "string",
                "description": (
                    "What to do next — required. Resuming needs a new goal; re-running the same "
                    "task is rerun_subagent's job."
                ),
            },
            "at_step": {
                "type": "integer",
                "default": 0,
                "description": (
                    "Fork point: 0 = carry on from the very end (all recorded steps); N > 0 = keep "
                    "only steps with seq < N and take a different path from there."
                ),
            },
        },
        "required": ["run_id", "instruction"],
    },
    handler=resume_subagent,
)
