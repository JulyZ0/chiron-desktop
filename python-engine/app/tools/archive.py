from __future__ import annotations

import logging
from typing import Any

from app.tools.context import get_session_id, get_tenant_id_int
from app.tools.registry import registry

logger = logging.getLogger(__name__)

DEFAULT_LIMIT = 8000
MAX_LIMIT = 64 * 1024


async def read_archive(
    ref: str, offset: int = 0, limit: int = DEFAULT_LIMIT
) -> dict[str, Any]:
    message_id = (ref or "").strip()
    if not message_id:
        return {"error": "ref is required (a message id)"}
    try:
        start = max(0, int(offset or 0))
        span = int(limit or DEFAULT_LIMIT)
    except (TypeError, ValueError):
        return {"error": "offset/limit must be integers"}
    span = max(1, min(span, MAX_LIMIT))

    from app.agent import history_writer

    found = await history_writer.load_message_content(
        get_session_id(), get_tenant_id_int(), message_id, offset=start, limit=span
    )
    if found is None:
        return {"error": f"archive not found or not accessible: {message_id}"}

    chunk, total = found
    return {
        "ref": message_id,
        "offset": start,
        "limit": span,
        "returned_chars": len(chunk),
        "total_chars": total,
        "has_more": start + len(chunk) < total,
        "content": chunk,
        "note": "这是原文片段；若还要后面的内容，把 offset 设为 "
        f"{start + len(chunk)} 继续取。",
    }


registry.register(
    name="read_archive",
    description=(
        "Read back the original text of one message by its id, after it was pruned or "
        "summarised out of your context. Use this instead of assuming the content never "
        "existed. Unlike read_tool_result (which expires after a couple of hours), this "
        "reads the durable message store, so it works for older turns too. "
        "Supports offset/limit paging."
    ),
    parameters={
        "type": "object",
        "properties": {
            "ref": {
                "type": "string",
                "description": (
                    "The message id referenced in a pruning notice "
                    "(often 'message' or 'archive ref' followed by a uuid)"
                ),
            },
            "offset": {
                "type": "integer",
                "default": 0,
                "description": "Character offset to start from",
            },
            "limit": {
                "type": "integer",
                "default": DEFAULT_LIMIT,
                "description": f"Max characters to return (capped at {MAX_LIMIT})",
            },
        },
        "required": ["ref"],
    },
    handler=read_archive,
    concurrency_safe=True,
)
