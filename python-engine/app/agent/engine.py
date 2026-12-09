from __future__ import annotations

from app.agent.prompt_engine import PromptEngine
from app.agent.runtime import (
    AgentEvent,
    AgentTask,
    CompactionConfig,
    _estimate_tokens,
    _snip_tool_results,
    _truncate_text,
    _truncate_tool_result,
)
from app.agent.runtime import AgentRuntime as AgentEngine
from app.agent.runtime import (
    _compact_messages as compress_messages,
)

ContextManager = CompactionConfig

__all__ = [
    "AgentEngine",
    "AgentEvent",
    "AgentTask",
    "CompactionConfig",
    "ContextManager",
    "PromptEngine",
    "compress_messages",
    "_estimate_tokens",
    "_snip_tool_results",
    "_truncate_text",
    "_truncate_tool_result",
]
