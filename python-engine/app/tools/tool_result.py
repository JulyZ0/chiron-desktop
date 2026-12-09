from __future__ import annotations

import logging
from typing import Any

from app.tools.context import get_session_id
from app.tools.registry import registry

logger = logging.getLogger(__name__)

DEFAULT_LIMIT = 8000
MAX_LIMIT = 32000


async def read_tool_result(
    result_ref: str, offset: int = 0, limit: int = DEFAULT_LIMIT
) -> dict[str, Any]:
    ref = (result_ref or "").strip()
    if not ref:
        return {"error": "result_ref is required"}
    try:
        start = max(0, int(offset or 0))
        span = int(limit or DEFAULT_LIMIT)
    except (TypeError, ValueError):
        return {"error": "offset/limit must be integers"}
    span = max(1, min(span, MAX_LIMIT))

    from app.agent import result_store

    text = await result_store.load(get_session_id(), ref, offset=start, limit=span)
    if text is None:
        return {
            "error": (
                f"result not found or expired: {ref}"
                "（工具结果只保存 2 小时；过期后需要重新执行原操作）"
            )
        }
    return {
        "result_ref": ref,
        "offset": start,
        "limit": span,
        "returned_chars": len(text),
        "content": text,
        "note": "这是原文片段；若还要后面的内容，增大 offset 继续取。",
    }


registry.register(
    name="read_tool_result",
    description=(
        "Read back text that was removed from your context, addressed by a result_ref: "
        "either the full body of an oversized tool result that was replaced by a structural "
        "summary, or the whole block of earlier turns that were pruned to fit the window. "
        "Use this instead of re-running a tool or assuming pruned history never happened. "
        "Supports offset/limit paging."
    ),
    parameters={
        "type": "object",
        "properties": {
            "result_ref": {
                "type": "string",
                "description": (
                    "result_ref shown in the summary trailer of an oversized result, or in the "
                    "'N earlier message(s) were pruned' notice"
                ),
            },
            "offset": {"type": "integer", "default": 0, "description": "Character offset to start from"},
            "limit": {"type": "integer", "default": DEFAULT_LIMIT, "description": "Max characters to return"},
        },
        "required": ["result_ref"],
    },
    handler=read_tool_result,
    concurrency_safe=True,
)
