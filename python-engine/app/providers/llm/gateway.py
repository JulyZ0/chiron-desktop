from __future__ import annotations

import logging
from collections.abc import AsyncIterator
from typing import Any

from app.gateway.provider import ChatMessage
from app.gateway.router import GatewayRouter

logger = logging.getLogger(__name__)


class GatewayLLMProvider:

    def __init__(
        self,
        gateway: GatewayRouter,
        default_model: str = "",
    ):
        self._gateway = gateway
        self._default_model = default_model

    @property
    def name(self) -> str:
        return "gateway"

    async def chat(
        self,
        messages: list[dict[str, Any]],
        model: str | None = None,
        tools: list[dict[str, Any]] | None = None,
        max_tokens: int | None = None,
        temperature: float | None = None,
        stream: bool = True,
    ) -> AsyncIterator[dict[str, Any]]:
        chat_messages = [
            ChatMessage(
                role=m.get("role", "user"),
                content=m.get("content", ""),
                tool_call_id=m.get("tool_call_id", ""),
            )
            for m in messages
        ]

        use_model = model or self._default_model

        if stream:
            async for chunk in self._gateway.chat_stream(
                messages=chat_messages,
                model=use_model,
                tools=tools,
                max_tokens=max_tokens if max_tokens is not None else 0,
                temperature=temperature or 0.7,
            ):
                yield {
                    "content": chunk.content,
                    "tool_calls": (
                        [
                            {
                                "id": tc.id,
                                "name": tc.name,
                                "arguments": tc.arguments,
                            }
                            for tc in chunk.tool_calls
                        ]
                        if chunk.tool_calls
                        else []
                    ),
                    "finish_reason": chunk.finish_reason,
                    "usage": {
                        "prompt_tokens": chunk.input_tokens,
                        "completion_tokens": chunk.output_tokens,
                    },
                }
        else:
            content = ""
            tool_calls = []
            usage = {}
            finish_reason = ""

            async for chunk in self._gateway.chat_stream(
                messages=chat_messages,
                model=use_model,
                tools=tools,
                max_tokens=max_tokens if max_tokens is not None else 0,
                temperature=temperature or 0.7,
            ):
                content += chunk.content
                if chunk.tool_calls:
                    tool_calls.extend(
                        [
                            {
                                "id": tc.id,
                                "name": tc.name,
                                "arguments": tc.arguments,
                            }
                            for tc in chunk.tool_calls
                        ]
                    )
                if chunk.finish_reason:
                    finish_reason = chunk.finish_reason
                if chunk.input_tokens or chunk.output_tokens:
                    usage = {
                        "prompt_tokens": chunk.input_tokens,
                        "completion_tokens": chunk.output_tokens,
                    }

            yield {
                "content": content,
                "tool_calls": tool_calls,
                "usage": usage,
                "finish_reason": finish_reason,
            }

    async def embed(
        self,
        text: str,
        model: str | None = None,
    ) -> list[float]:
        if "openai" in self._gateway._providers:
            resp = await self._gateway._providers["openai"].embed(
                text, model or self._default_model
            )
            return resp.embedding
        return []

    async def close(self) -> None:
        pass
