from __future__ import annotations

import logging
from collections.abc import Callable, Coroutine
from typing import Any

logger = logging.getLogger(__name__)


class PromptCompressor:

    def __init__(
        self,
        max_context_tokens: int = 4096,
        max_rounds: int = 20,
        max_message_length: int = 2000,
        summarize_threshold: int = 1500,
    ):
        self._max_context_tokens = max_context_tokens
        self._max_rounds = max_rounds
        self._max_message_length = max_message_length
        self._summarize_threshold = summarize_threshold


    @staticmethod
    def _estimate_tokens(text: str) -> int:
        if not text:
            return 0
        ascii_chars = sum(1 for c in text if ord(c) < 128)
        non_ascii_chars = len(text) - ascii_chars
        return int(ascii_chars / 4 + non_ascii_chars / 1.5 + 1)

    def _estimate_messages_tokens(
        self, messages: list[dict[str, Any]]
    ) -> int:
        total = 0
        for msg in messages:
            content = msg.get("content", "")
            if isinstance(content, list):
                for part in content:
                    if isinstance(part, dict):
                        total += self._estimate_tokens(
                            part.get("text", "") or part.get("image_url", {}).get("url", "") or ""
                        )
            else:
                total += self._estimate_tokens(str(content))
            total += 10
        return total


    async def compress(
        self,
        messages: list[dict[str, Any]],
        summarize_fn: Callable[[str], Coroutine[Any, Any, str]] | None = None,
    ) -> list[dict[str, Any]]:
        if not messages:
            return messages

        result = list(messages)

        result = self._truncate_history(result)

        if summarize_fn:
            result = await self._summarize_long_messages(result, summarize_fn)

        result = self._trim_context(result)

        return result

    def _truncate_history(
        self, messages: list[dict[str, Any]]
    ) -> list[dict[str, Any]]:
        if len(messages) <= self._max_rounds + 1:
            return messages

        system_msgs = [m for m in messages if m.get("role") == "system"]
        other_msgs = [m for m in messages if m.get("role") != "system"]

        kept = other_msgs[-self._max_rounds:]
        truncated = len(other_msgs) - len(kept)
        if truncated > 0:
            logger.info(
                "Truncated %d messages (kept last %d)",
                truncated,
                len(kept),
            )

        return system_msgs + kept

    async def _summarize_long_messages(
        self,
        messages: list[dict[str, Any]],
        summarize_fn: Callable[[str], Coroutine[Any, Any, str]],
    ) -> list[dict[str, Any]]:
        result = []
        for msg in messages:
            content = msg.get("content", "")
            if isinstance(content, str) and len(content) > self._summarize_threshold:
                try:
                    summary = await summarize_fn(content)
                    compressed = dict(msg)
                    compressed["content"] = (
                        f"[压缩摘要] {summary}\n\n"
                        f"(原始长度 {len(content)} 字符，压缩为 {len(summary)} 字符)"
                    )
                    compressed["_compressed"] = True
                    result.append(compressed)
                    logger.info(
                        "Summarized message: %d -> %d chars",
                        len(content),
                        len(summary),
                    )
                except Exception as e:
                    logger.warning("Summarize failed, keeping original: %s", e)
                    result.append(msg)
            else:
                result.append(msg)
        return result

    def _trim_context(
        self, messages: list[dict[str, Any]]
    ) -> list[dict[str, Any]]:
        total = self._estimate_messages_tokens(messages)
        if total <= self._max_context_tokens:
            return messages

        system_msgs = [m for m in messages if m.get("role") == "system"]
        other_msgs = [m for m in messages if m.get("role") != "system"]

        while other_msgs and self._estimate_messages_tokens(
            system_msgs + other_msgs
        ) > self._max_context_tokens:
            dropped = other_msgs.pop(0)
            logger.info(
                "Dropped message (oversized): role=%s, content_len=%d",
                dropped.get("role"),
                len(str(dropped.get("content", ""))),
            )

        if not other_msgs:
            logger.warning("All non-system messages dropped due to context limit")
            return system_msgs

        return system_msgs + other_msgs

    def stats(self) -> dict[str, Any]:
        return {
            "max_context_tokens": self._max_context_tokens,
            "max_rounds": self._max_rounds,
            "max_message_length": self._max_message_length,
            "summarize_threshold": self._summarize_threshold,
        }
