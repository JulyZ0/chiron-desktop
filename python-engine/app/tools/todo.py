from __future__ import annotations

from typing import Any

from app.tools.registry import registry

MAX_TODOS = 50

STATUS_ALIASES: dict[str, str] = {
    "pending": "pending",
    "todo": "pending",
    "待处理": "pending",
    "待办": "pending",
    "未开始": "pending",
    "in_progress": "in_progress",
    "in-progress": "in_progress",
    "doing": "in_progress",
    "开始": "in_progress",
    "进行中": "in_progress",
    "completed": "completed",
    "done": "completed",
    "完成": "completed",
    "已完成": "completed",
}

VALID_STATUSES: frozenset[str] = frozenset({"pending", "in_progress", "completed"})

WRITE_TODOS_TOOL = "todo_write"


def normalize_status(value: Any) -> str:
    text = str(value or "").strip().lower()
    if not text:
        return ""
    return STATUS_ALIASES.get(text, "")


def _render(todos: list[dict[str, Any]]) -> str:
    marks = {"pending": "[ ]", "in_progress": "[~]", "completed": "[x]"}
    return "\n".join(f"{marks.get(t['status'], '[ ]')} {t['content']}" for t in todos)


async def todo_write(todos: list[dict[str, Any]]) -> dict[str, Any]:
    if not isinstance(todos, list) or not todos:
        return {"error": "todos must be a non-empty list"}

    from app.agent import taskboard

    normalized_input: list[dict[str, Any]] = []
    missing: list[str] = []
    for index, item in enumerate(todos):
        if not isinstance(item, dict):
            missing.append(f"todos[{index}] must be an object")
            continue
        content = str(item.get("content", "")).strip()
        if not content:
            missing.append(f"todos[{index}] is missing required field 'content'")
        if "status" not in item or not str(item.get("status", "")).strip():
            missing.append(f"todos[{index}] is missing required field 'status'")
            continue
        status = normalize_status(item.get("status"))
        if not status:
            missing.append(
                f"todos[{index}] has invalid status {item.get('status')!r} "
                f"(allowed: {sorted(VALID_STATUSES)})"
            )
            continue
        normalized_input.append({**item, "content": content, "status": status})
    if missing:
        return {"error": "invalid todos: " + "; ".join(missing)}

    from app.agent.plan import normalize, render, to_todos

    plan, errors = normalize(normalized_input)
    if errors:
        return {"error": "invalid todos: " + "; ".join(errors)}

    from app.tools.context import get_tool_context

    depth_raw = get_tool_context("subagent_depth", 0)
    try:
        depth = int(depth_raw or 0)
    except (TypeError, ValueError):
        depth = 0
    host_owner = str(get_tool_context("subagent_run_id", "") or "")
    if not host_owner:
        host_owner = "main" if depth == 0 else "subagent"
    for step in plan.steps:
        step_owner = host_owner if depth > 0 else (step.owner or host_owner)
        if depth > 0 and step.owner != step_owner:
            object.__setattr__(step, "owner", step_owner)

    projection = to_todos(plan)
    payload = await taskboard.write(projection)
    payload_todos = payload.get("todos")
    stored: list[dict[str, Any]] = payload_todos if isinstance(payload_todos, list) else projection

    return {
        "output": render(plan),
        "todos": stored,
        "count": len(stored),
        "summary": taskboard.summarize(stored),
        "revision": int(payload.get("revision") or 0),
    }


def current_todos() -> list[dict[str, Any]]:
    from app.agent import taskboard
    from app.tools.context import get_session_id, get_tenant_id, get_tool_context

    key = taskboard.board_key(get_tenant_id(), get_session_id())
    board = taskboard.local_board(key)
    if board is not None:
        todos = board.get("todos")
        return list(todos) if isinstance(todos, list) else []

    stored = get_tool_context("todos", {})
    if isinstance(stored, dict):
        todos = stored.get("todos")
        return list(todos) if isinstance(todos, list) else []
    return list(stored) if isinstance(stored, list) else []


registry.register(
    name=WRITE_TODOS_TOOL,
    description=(
        "Create or update your task list. Pass the FULL list every time — it replaces the "
        "previous one. Every item MUST have both `content` and `status`. "
        "Call this FIRST, before any other tool, whenever the work needs more than about three "
        "steps or touches more than one file: write the whole plan, then start executing. "
        "Skipping it is the single most common cause of losing the goal halfway through a long "
        "task — the list is what you re-read each turn to know what is still owed. "
        "Use it for multi-step work: mark an item `in_progress` when you START it and switch "
        "it to `completed` IMMEDIATELY when you finish it — do not batch several completions "
        "into one late update. When delegated to a subagent, you may send only your own items "
        "with their `id`s; they are merged into the shared board instead of replacing it. "
        "Optional: `owner` (assigned by the host), `depends_on` (ids of steps that must finish "
        "first), `files`/`verified` (candidate and actually-verified files). "
        "Do not call it more than once per message — parallel writes would just overwrite each other."
    ),
    parameters={
        "type": "object",
        "properties": {
            "todos": {
                "type": "array",
                "description": "Full task list (replaces the previous one for the main agent)",
                "items": {
                    "type": "object",
                    "properties": {
                        "content": {"type": "string", "description": "What to do"},
                        "status": {
                            "type": "string",
                            "enum": sorted(VALID_STATUSES),
                            "description": "pending / in_progress / completed",
                        },
                        "id": {
                            "type": "string",
                            "description": (
                                "Host-assigned stable id (t1, t2…). Pass it back to update an "
                                "existing item; omit for a new one."
                            ),
                        },
                        "owner": {
                            "type": "string",
                            "description": "Claimant (assigned by the host; do not set it yourself)",
                        },
                        "depends_on": {
                            "type": "array",
                            "items": {"type": "string"},
                            "description": "Ids of steps that must be completed first",
                        },
                        "files": {
                            "type": "array",
                            "items": {"type": "string"},
                            "description": "Files this step is expected to touch",
                        },
                        "verified": {
                            "type": "array",
                            "items": {"type": "string"},
                            "description": "Files actually read/edited (must be a subset of files)",
                        },
                    },
                    "required": ["content", "status"],
                },
            }
        },
        "required": ["todos"],
    },
    handler=todo_write,
)
