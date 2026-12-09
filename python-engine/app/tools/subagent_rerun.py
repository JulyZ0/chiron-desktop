from __future__ import annotations

import logging
from typing import Any

from app.subagent.rerun import (
    RerunRefusedError,
    rerun_run,
)
from app.tools.registry import registry

logger = logging.getLogger(__name__)


async def rerun_subagent(run_id: str, task_override: str = "") -> dict[str, Any]:
    try:
        payload = await rerun_run(run_id=run_id, task_override=task_override)
    except RerunRefusedError as exc:
        return {"error": exc.error, "code": exc.code}
    except Exception as exc:  # noqa: BLE001 - 派发失败要如实返回
        logger.warning("rerun_subagent 失败: %s", str(exc)[:200])
        return {"error": f"rerun failed: {str(exc)[:160]}"}
    payload.pop("note", None)
    return payload


registry.register(
    name="rerun_subagent",
    description=(
        "Re-run a **finished** subagent run by its run_id, reusing the task and profile it was "
        "originally dispatched with (optionally with a new task_override). Use it after a run "
        "ended as failed / cancelled / lost / partial — e.g. the engine instance restarted, the "
        "user stopped it, or the upstream provider errored. Running runs cannot be rerun (they "
        "already have an owner); the new run records rerun_of=<run_id> and parent_run_id=<run_id> "
        "for lineage."
    ),
    parameters={
        "type": "object",
        "properties": {
            "run_id": {
                "type": "string",
                "description": "The finished run to rerun (from subagent or list_subagent_runs)",
            },
            "task_override": {
                "type": "string",
                "default": "",
                "description": "Optional replacement task; empty = reuse the stored task verbatim",
            },
        },
        "required": ["run_id"],
    },
    handler=rerun_subagent,
)
