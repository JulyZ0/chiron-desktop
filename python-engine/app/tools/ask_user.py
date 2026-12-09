from __future__ import annotations

from typing import Any

from app.tools.registry import registry

ASK_USER_TOOL = "ask_user"


async def ask_user(
    question: str, options: list[str] | None = None
) -> dict[str, Any]:
    return {"error": "ask_user is handled by the agent runtime, not called directly"}


registry.register(
    name=ASK_USER_TOOL,
    description=(
        "向用户提出一个问题并等待其明确回答（可选答案见 options）。"
        "仅在确实需要用户决策、且无法从上下文推断时使用；"
        "已能自行判断的事情不要用它打断用户。"
    ),
    parameters={
        "type": "object",
        "properties": {
            "question": {"type": "string", "description": "要问用户的问题，一句话说清"},
            "options": {
                "type": "array",
                "items": {"type": "string"},
                "description": "建议答案列表；省略则用户自由输入",
            },
        },
        "required": ["question"],
    },
    handler=ask_user,
)
