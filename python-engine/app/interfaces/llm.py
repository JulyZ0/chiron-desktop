from __future__ import annotations

from collections.abc import AsyncIterator
from typing import Any, Protocol


class LLMResponse:

    def __init__(
        self,
        content: str = "",
        tool_calls: list[dict[str, Any]] | None = None,
        usage: dict[str, Any] | None = None,
        finish_reason: str | None = None,
    ):
        self.content = content
        self.tool_calls = tool_calls or []
        self.usage = usage or {}
        self.finish_reason = finish_reason


class LLMProvider(Protocol):

    @property
    def name(self) -> str:
        ...

    def chat(
        self,
        messages: list[dict[str, Any]],
        model: str | None = None,
        tools: list[dict[str, Any]] | None = None,
        max_tokens: int | None = None,
        temperature: float | None = None,
        stream: bool = True,
    ) -> AsyncIterator[dict[str, Any]]:
        ...

    async def embed(
        self,
        text: str,
        model: str | None = None,
    ) -> list[float]:
        ...

    async def close(self) -> None:
        ...
