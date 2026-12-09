from __future__ import annotations

from abc import ABC, abstractmethod
from collections.abc import AsyncIterator
from dataclasses import dataclass, field
from typing import Any


@dataclass
class ChatMessage:
    role: str
    content: str | list[dict[str, Any]] = ""
    tool_call_id: str = ""
    tool_calls: list[ToolCall] | None = None
    cache_breakpoint: bool = False

    def to_dict(self) -> dict[str, Any]:
        d: dict[str, Any] = {"role": self.role}
        if self.tool_calls:
            d["content"] = self.content or None
        else:
            d["content"] = self.content
        if self.tool_call_id:
            d["tool_call_id"] = self.tool_call_id
        if self.tool_calls:
            d["tool_calls"] = [tc.to_dict() for tc in self.tool_calls]
        return d


@dataclass
class ToolCall:
    id: str
    name: str
    arguments: str

    def to_dict(self) -> dict[str, Any]:
        return {
            "id": self.id,
            "type": "function",
            "function": {"name": self.name, "arguments": self.arguments},
        }


@dataclass
class ChatResponse:
    content: str = ""
    reasoning_content: str = ""
    tool_calls: list[ToolCall] = field(default_factory=list)
    finish_reason: str = ""
    message: str = ""
    error_code: str = ""
    input_tokens: int = 0
    output_tokens: int = 0
    cached_tokens: int = 0
    cache_write_tokens: int = 0
    provider: str = ""
    model: str = ""
    latency_ms: float = 0.0


def cached_tokens_from_usage(usage: object) -> int:
    if usage is None:
        return 0
    details = getattr(usage, "prompt_tokens_details", None)
    if details is not None:
        value = getattr(details, "cached_tokens", None)
        if isinstance(value, int) and value > 0:
            return value
    value = getattr(usage, "prompt_cache_hit_tokens", None)
    if isinstance(value, int) and value > 0:
        return value
    value = getattr(usage, "cache_read_input_tokens", None)
    if isinstance(value, int) and value > 0:
        return value
    return 0


@dataclass
class EmbeddingResponse:
    embedding: list[float] = field(default_factory=list)
    tokens: int = 0


class LLMProvider(ABC):

    name: str = ""

    supports_response_format: bool = False

    @abstractmethod
    def chat_stream(
        self,
        messages: list[ChatMessage],
        model: str,
        *,
        max_tokens: int = 0,
        temperature: float = 0.7,
        tools: list[dict[str, Any]] | None = None,
        response_format: dict[str, Any] | None = None,
    ) -> AsyncIterator[ChatResponse]:
        ...

    @abstractmethod
    async def chat(
        self,
        messages: list[ChatMessage],
        model: str,
        *,
        max_tokens: int = 0,
        temperature: float = 0.7,
        tools: list[dict[str, Any]] | None = None,
        response_format: dict[str, Any] | None = None,
    ) -> ChatResponse:
        ...

    @abstractmethod
    async def embed(self, text: str, model: str) -> EmbeddingResponse:
        ...

    @abstractmethod
    async def close(self) -> None:
        ...
