from __future__ import annotations

from typing import Any

from app.tools.registry import registry


async def list_dir(path: str = ".") -> dict[str, Any]:
    from app.backends.context import get_backend

    backend = get_backend()
    try:
        result = await backend.ls(path or ".")
    except ValueError:
        return {"error": "path escapes sandbox", "count": 0, "entries": []}
    if result.error:
        return {"error": result.error, "count": 0, "entries": []}
    return {"path": path or ".", "count": len(result.entries), "entries": result.entries}


registry.register(
    name="ls",
    description=(
        "List entries in a workspace directory (non-recursive). "
        "Use glob_files to match patterns recursively."
    ),
    parameters={
        "type": "object",
        "properties": {
            "path": {
                "type": "string",
                "description": "Directory path relative to the workspace root",
                "default": ".",
            }
        },
        "required": [],
    },
    handler=list_dir,
    concurrency_safe=True,
)


async def delete_file(path: str) -> dict[str, Any]:
    from app.agent import undo_stack
    from app.backends.context import get_backend
    from app.tools.context import get_session_id
    from app.tools.fs_guard import check_before_write
    from app.tools.sandbox import safe_join

    try:
        target = safe_join(path)
    except ValueError:
        return {"error": "path escapes sandbox", "deleted": False}

    from app.isolation_policy import credential_write_denial

    secret_denial = credential_write_denial(path)
    if secret_denial:
        return {"error": secret_denial, "deleted": False, "error_code": "isolation_credential_denied"}

    conflict = check_before_write(target)
    if conflict:
        return {"error": conflict}

    note = await undo_stack.snapshot_before_write(get_session_id(), target, "delete_file")

    result = await get_backend().delete(path)
    if result.error:
        return {"error": result.error, "deleted": False}
    return {
        "path": result.path,
        "deleted": result.deleted,
        "message": "deleted" if result.deleted else "file did not exist",
        "undo": note,
    }


registry.register(
    name="delete_file",
    description=(
        "Delete a file in the workspace. Only removes files (not directories); "
        "requires human approval. Prefer this over shell `rm` so the action is audited."
    ),
    parameters={
        "type": "object",
        "properties": {
            "path": {"type": "string", "description": "File path relative to the workspace root"}
        },
        "required": ["path"],
    },
    handler=delete_file,
)
