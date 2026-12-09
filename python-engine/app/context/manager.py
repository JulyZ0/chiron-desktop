from __future__ import annotations

import asyncio
import logging
import math
from typing import Any

logger = logging.getLogger(__name__)

_SYSTEM_OVERHEAD_TOKENS = 4

_bg_tasks: set[asyncio.Task[None]] = set()


def _track_bg_task(task: asyncio.Task[None]) -> None:
    _bg_tasks.add(task)
    task.add_done_callback(_bg_tasks.discard)


async def wait_background_tasks(timeout: float = 10.0) -> None:
    if not _bg_tasks:
        return
    logger.info(
        "Waiting for %d background tasks to complete (timeout=%.1fs)",
        len(_bg_tasks),
        timeout,
    )
    done, pending = await asyncio.wait(
        list(_bg_tasks),
        timeout=timeout,
        return_when=asyncio.ALL_COMPLETED,
    )
    if pending:
        logger.warning(
            "%d background tasks did not complete within %.1fs", len(pending), timeout
        )
        for task in pending:
            task.cancel()
    if done:
        logger.info("%d background tasks completed", len(done))


class ContextManager:

    def __init__(self, max_tokens: int = 200_000, compression_threshold: float = 0.8):
        self.max_tokens = max_tokens
        self.compression_threshold = compression_threshold


    @staticmethod
    def count_tokens(text: str) -> int:
        if not text:
            return 0

        ascii_chars = 0
        non_ascii_chars = 0

        for ch in text:
            if ord(ch) < 128:
                ascii_chars += 1
            else:
                non_ascii_chars += 1

        tokens = math.ceil(ascii_chars / 4) + math.ceil(non_ascii_chars / 2)
        return max(tokens, 1) if text.strip() else 0

    def count_message_tokens(self, messages: list[dict[str, Any]]) -> int:
        total = 0
        for msg in messages:
            total += _SYSTEM_OVERHEAD_TOKENS

            content = msg.get("content", "")
            if isinstance(content, str):
                total += self.count_tokens(content)
            elif isinstance(content, list):
                for part in content:
                    if isinstance(part, dict) and part.get("type") == "text":
                        total += self.count_tokens(part.get("text", ""))
                    elif isinstance(part, str):
                        total += self.count_tokens(part)

            tool_calls = msg.get("tool_calls")
            if tool_calls:
                for tc in tool_calls:
                    if isinstance(tc, dict):
                        args = tc.get("arguments", "")
                        if isinstance(args, str):
                            total += self.count_tokens(args)

        return total


    async def compress(
        self,
        messages: list[dict[str, Any]],
        gateway: Any = None,
        memory_service: Any = None,
    ) -> list[dict[str, Any]]:
        total_tokens = self.count_message_tokens(messages)
        threshold_tokens = int(self.max_tokens * self.compression_threshold)

        if total_tokens <= threshold_tokens:
            return messages

        logger.info(
            "Context compression triggered: %d tokens > threshold %d",
            total_tokens,
            threshold_tokens,
        )

        system_msgs: list[dict[str, Any]] = []
        other_msgs: list[dict[str, Any]] = []

        for msg in messages:
            if msg.get("role") == "system" and not system_msgs:
                system_msgs.append(msg)
            else:
                other_msgs.append(msg)

        keep_tail = max(4, len(other_msgs) // 3)

        if len(other_msgs) <= keep_tail:
            return messages

        middle = other_msgs[:-keep_tail]
        tail = other_msgs[-keep_tail:]

        degraded = False
        llm_failed = False
        summary_text = ""

        if gateway is not None:
            for attempt in range(2):
                try:
                    summary_text = await self._llm_summarise(middle, gateway)
                    break
                except Exception as exc:
                    logger.warning(
                        "LLM summarisation attempt %d failed: %s", attempt + 1, exc
                    )
                    llm_failed = True
                    if attempt == 0:
                        logger.info("Retrying LLM summarisation...")
                    else:
                        logger.error(
                            "LLM summarisation failed after retry, using fallback"
                        )

        if not summary_text:
            summary_text = self._extractive_summary(middle)
            degraded = True
            logger.warning("Using extractive summary (degraded mode)")

        summary_msg_content = (
            "[Context Summary]\n"
            "The following is a compressed summary of earlier conversation messages "
            "that were removed to stay within the context window.\n\n"
        )
        if degraded:
            summary_msg_content += "[DEGRADED MODE - extractive summary]\n\n"
        summary_msg_content += summary_text

        summary_msg = {
            "role": "system",
            "content": summary_msg_content,
        }

        compressed = system_msgs + [summary_msg] + tail

        new_tokens = self.count_message_tokens(compressed)
        if new_tokens > self.max_tokens:
            logger.warning(
                "Compression still over budget (%d > %d), using trim_to_fit",
                new_tokens,
                self.max_tokens,
            )
            compressed = self.trim_to_fit(compressed)
            degraded = True

        if degraded and memory_service is not None:
            try:
                task = asyncio.create_task(
                    self._submit_degraded_content(middle, memory_service)
                )
                _track_bg_task(task)
            except Exception as exc:
                logger.warning("Failed to submit degraded content: %s", exc)

        logger.info(
            "Compression result: %d → %d tokens (%.1f%% reduction, degraded=%s, llm_failed=%s)",
            total_tokens,
            self.count_message_tokens(compressed),
            (
                (1 - self.count_message_tokens(compressed) / total_tokens) * 100
                if total_tokens
                else 0
            ),
            degraded,
            llm_failed,
        )

        return compressed

    async def _summarise(
        self, messages: list[dict[str, Any]], gateway: Any = None
    ) -> str:
        if gateway is not None:
            try:
                return await self._llm_summarise(messages, gateway)
            except Exception as exc:
                logger.warning("LLM summarisation failed, falling back: %s", exc)

        parts: list[str] = []
        for msg in messages:
            role = msg.get("role", "user")
            content = msg.get("content", "")
            if isinstance(content, str) and content.strip():
                snippet = content[:200].replace("\n", " ")
                parts.append(f"[{role}]: {snippet}")
        return "\n".join(parts) if parts else "(no content)"

    @staticmethod
    async def _llm_summarise(
        messages: list[dict[str, Any]], gateway: Any
    ) -> str:
        summary_prompt = [
            {
                "role": "system",
                "content": (
                    "You are a context compressor. Summarise the following conversation "
                    "messages concisely, preserving all key facts, decisions, and context "
                    "needed to continue the conversation. Reply with the summary only."
                ),
            },
            {
                "role": "user",
                "content": "\n".join(
                    f"[{m.get('role', 'user')}]: {m.get('content', '')}"
                    for m in messages
                    if isinstance(m.get("content"), str)
                ),
            },
        ]
        from app.config import settings
        from app.providers.session_context import llm_session_scope, stable_key

        _seed = "\n".join(
            str(m.get("content") or "") for m in messages if isinstance(m.get("content"), str)
        )
        with llm_session_scope("context-summarise", key=stable_key(_seed)):
            resp = await gateway.chat(
                messages=summary_prompt, model=settings.default_model, max_tokens=1024
            )
        return (
            getattr(resp, "content", "") or "(summary generation produced no content)"
        )


    def trim_to_fit(
        self, messages: list[dict[str, Any]], max_tokens: int | None = None
    ) -> list[dict[str, Any]]:
        budget = max_tokens if max_tokens is not None else self.max_tokens

        if self.count_message_tokens(messages) <= budget:
            return messages

        system_msgs: list[dict[str, Any]] = []
        other_msgs: list[dict[str, Any]] = []

        for msg in messages:
            if msg.get("role") == "system" and not system_msgs:
                system_msgs.append(msg)
            else:
                other_msgs.append(msg)

        system_tokens = self.count_message_tokens(system_msgs)
        remaining_budget = budget - system_tokens

        kept: list[dict[str, Any]] = []
        used = 0

        for msg in reversed(other_msgs):
            msg_tokens = self.count_message_tokens([msg])
            if used + msg_tokens > remaining_budget and kept:
                break
            kept.append(msg)
            used += msg_tokens

        kept.reverse()

        result = system_msgs + kept
        logger.info(
            "Trimmed messages: %d → %d (%d tokens)",
            len(messages),
            len(result),
            self.count_message_tokens(result),
        )
        return result


    @staticmethod
    def _extractive_summary(messages: list[dict[str, Any]]) -> str:
        parts: list[str] = []
        for msg in messages:
            role = msg.get("role", "user")
            content = msg.get("content", "")
            if isinstance(content, str) and content.strip():
                snippet = content[:150].replace("\n", " ")
                if len(content) > 150:
                    snippet += "..."
                parts.append(f"[{role}]: {snippet}")
        return "\n".join(parts) if parts else "(no content to summarise)"

    @staticmethod
    async def _submit_degraded_content(
        messages: list[dict[str, Any]],
        memory_service: Any,
    ) -> None:
        try:
            convo_msgs = [
                m
                for m in messages
                if m.get("role") in ("user", "assistant") and m.get("content")
            ]
            if convo_msgs:
                scope = None
                for msg in convo_msgs:
                    if hasattr(msg, "get"):
                        tenant_id = msg.get("tenant_id", "default")
                        user_id = msg.get("user_id", "unknown")
                        if tenant_id and user_id:
                            from app.memory.layers import Scope

                            scope = Scope(
                                tenant_id=tenant_id,
                                user_id=user_id,
                                session_id=str(msg.get("session_id", "") or ""),
                            )
                            break

                if scope is None:
                    from app.memory.layers import Scope

                    scope = Scope(
                        tenant_id=0,
                        user_id="unknown",
                        session_id="",
                    )

                outcome = await memory_service.save_summary(
                    scope.tenant_id,
                    scope.user_id,
                    scope.session_id,
                    convo_msgs,
                    0,
                    len(convo_msgs),
                )
                logger.info(
                    "Degraded content submitted to L3: messages=%d summary_id=%s dedup=%s%s",
                    len(convo_msgs),
                    (outcome.get("summary") or {}).get("id"),
                    outcome.get("deduplicated"),
                    f" error={outcome.get('error')}" if outcome.get("error") else "",
                )
        except Exception as exc:
            logger.warning("Failed to submit degraded content to L3: %s", exc)
