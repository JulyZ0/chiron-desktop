from __future__ import annotations

import difflib
from typing import Any

from app.tools.registry import registry


async def edit_file(
    path: str,
    old_string: str | None = None,
    new_string: str | None = None,
    start_line: int | None = None,
    end_line: int | None = None,
    new_content: str | None = None,
) -> dict[str, Any]:
    from app.backends.context import get_backend
    from app.tools.sandbox import safe_join

    backend = get_backend()
    target = safe_join(path)
    from app.isolation_policy import credential_write_denial

    secret_denial = credential_write_denial(path)
    if secret_denial:
        return {"error": secret_denial, "error_code": "isolation_credential_denied"}

    read = await backend.read(path, limit=0)
    if read.error:
        return {"error": read.error}

    original = read.content
    original_lines = original.splitlines(keepends=True)
    new_lines: list[str] | None = None

    if old_string is not None:
        if new_string is None:
            return {"error": "new_string is required when old_string is provided"}
        count = original.count(old_string)
        if count == 0:
            return {"error": "old_string not found in file"}
        if count > 1:
            return {"error": f"old_string occurs {count} times; it must be unique"}
        modified = original.replace(old_string, new_string, 1)

    elif start_line is not None and end_line is not None:
        if new_content is None:
            return {"error": "new_content is required for line-range editing"}
        total = len(original_lines)
        if start_line < 1 or end_line < start_line or start_line > total:
            return {
                "error": f"invalid range ({start_line}, {end_line}) for file with {total} lines"
            }
        end_line = min(end_line, total)
        before = original_lines[: start_line - 1]
        after = original_lines[end_line:]
        if new_content and not new_content.endswith("\n"):
            new_content += "\n"
        new_lines = before + [new_content] + after
        modified = "".join(new_lines)

    else:
        return {
            "error": "provide (old_string, new_string) or (start_line, end_line, new_content)"
        }

    from app.tools.fs_guard import check_before_write

    conflict = check_before_write(target)
    if conflict:
        return {"error": conflict}

    from app.agent import undo_stack
    from app.tools.context import get_session_id

    undo_note = await undo_stack.snapshot_before_write(get_session_id(), target, "edit_file")
    written = await backend.write(path, modified)
    if written.error:
        return {"error": written.error}

    diff_lines = difflib.unified_diff(
        original.splitlines(keepends=True),
        modified.splitlines(keepends=True),
        fromfile=f"a/{path}",
        tofile=f"b/{path}",
    )
    diff_text = "".join(diff_lines)

    payload: dict[str, Any] = {
        "path": str(target),
        "success": True,
        "diff": diff_text,
    }
    if undo_note:
        payload["undo_warning"] = undo_note
    return payload


registry.register(
    name="edit_file",
    description="Edit a file with exact string replacement or line-range replacement; returns a unified diff",
    parameters={
        "type": "object",
        "properties": {
            "path": {"type": "string", "description": "File path to edit"},
            "old_string": {
                "type": "string",
                "description": "Exact string to find (must occur once)",
            },
            "new_string": {"type": "string", "description": "Replacement string"},
            "start_line": {
                "type": "integer",
                "description": "1-based start line for range edit",
            },
            "end_line": {
                "type": "integer",
                "description": "1-based inclusive end line for range edit",
            },
            "new_content": {
                "type": "string",
                "description": "Replacement content for line-range edit",
            },
        },
        "required": ["path"],
    },
    handler=edit_file,
)
