from __future__ import annotations

from typing import Any

from app.tools.registry import registry

COMPACT_TOOL = "compact_conversation"


async def compact_conversation(reason: str = "") -> dict[str, Any]:
    return {
        "error": (
            "compact_conversation is handled by the agent runtime, not called directly"
        )
    }


registry.register(
    name=COMPACT_TOOL,
    description=(
        "把较早的对话历史整理成摘要，腾出上下文空间。"
        "适合在一个阶段刚结束、准备进入下一阶段时主动调用"
        "（例如「读代码/排查」已得出结论、即将开始「改代码」）。"
        "已裁掉的原文仍可按引用召回，所以不必担心彻底丢失；"
        "不要在任务中途的普通步骤里频繁调用。"
    ),
    parameters={
        "type": "object",
        "properties": {
            "reason": {
                "type": "string",
                "description": "为什么现在压缩（一句话，会记进摘要供后续参考）",
            },
        },
        "required": [],
    },
    handler=compact_conversation,
)
