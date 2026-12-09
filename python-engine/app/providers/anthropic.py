from __future__ import annotations

import json
import logging
from collections.abc import AsyncIterator
from typing import Any

import anthropic

from app.gateway.key_retry import call_with_key_retry
from app.gateway.key_ring import NoUsableKeyError
from app.gateway.provider import ChatMessage, ChatResponse, EmbeddingResponse, LLMProvider, ToolCall
from app.providers.sdk_compat import drop_unsupported_params

logger = logging.getLogger(__name__)

ANTHROPIC_MAX_OUTPUT_TOKENS = 64000


def _anthropic_usage(usage: object) -> tuple[int, int]:
    if usage is None:
        return 0, 0

    def _int(name: str) -> int:
        value = getattr(usage, name, 0)
        return int(value) if isinstance(value, int) and value > 0 else 0

    plain = _int("input_tokens")
    created = _int("cache_creation_input_tokens")
    read = _int("cache_read_input_tokens")
    if read == 0:
        details = getattr(usage, "prompt_tokens_details", None)
        if details is not None:
            nested = getattr(details, "cached_tokens", None)
            if isinstance(nested, int) and nested > 0:
                read = nested
    return plain + created + read, read


def _anthropic_cache_write(usage: object) -> int:
    if usage is None:
        return 0
    created = getattr(usage, "cache_creation_input_tokens", 0)
    return int(created) if isinstance(created, int) and created > 0 else 0


_TRUNCATED_INPUT_PREVIEW = 2000

_WARNED_TRUNCATED_LIMIT = 256
_warned_truncated_ids: set[str] = set()


def _warn_once_for(call_id: str) -> bool:
    if not call_id:
        return False
    if call_id in _warned_truncated_ids:
        return False
    if len(_warned_truncated_ids) >= _WARNED_TRUNCATED_LIMIT:
        _warned_truncated_ids.clear()
    _warned_truncated_ids.add(call_id)
    return True


def _truncated_tool_input(raw: str, call_id: str) -> dict[str, Any]:
    if _warn_once_for(call_id):
        logger.warning(
            "Anthropic history has non-JSON tool arguments (call=%s, %d chars); "
            "replaying as placeholder instead of failing the request",
            call_id,
            len(raw),
        )
    return {
        "_raw": raw[:_TRUNCATED_INPUT_PREVIEW],
        "_note": (
            "arguments were not valid JSON (truncated by max_tokens or repaired); "
            "this call was not executed"
        ),
    }


def _tool_arguments_to_input(raw: Any, *, call_id: str = "") -> dict[str, Any]:
    if isinstance(raw, dict):
        return raw
    if raw is None:
        return {}
    text = raw if isinstance(raw, str) else str(raw)
    if not text.strip():
        return {}
    try:
        parsed = json.loads(text)
    except (json.JSONDecodeError, ValueError):
        return _truncated_tool_input(text, call_id)
    if isinstance(parsed, dict):
        return parsed
    return {"_raw": text[:_TRUNCATED_INPUT_PREVIEW]}


def _schema_to_input_schema(raw: Any, *, tool_name: str = "") -> dict[str, Any]:
    if isinstance(raw, dict):
        return raw
    if isinstance(raw, str) and raw.strip():
        try:
            parsed = json.loads(raw)
        except (json.JSONDecodeError, ValueError):
            logger.warning(
                "tool %s has non-JSON parameter schema; falling back to permissive schema",
                tool_name or "<unnamed>",
            )
            return {"type": "object", "properties": {}}
        if isinstance(parsed, dict):
            return parsed
    return {"type": "object", "properties": {}}


class AnthropicProvider(LLMProvider):
    name = "anthropic"

    def __init__(
        self, api_key: str, base_url: str = "", *, key_ring: Any = None
    ) -> None:
        from app.config import settings as _settings

        kwargs: dict[str, Any] = {"api_key": api_key}
        if base_url:
            kwargs["base_url"] = base_url
        kwargs["default_headers"] = {"User-Agent": _settings.llm_http_user_agent}
        self._base_kwargs = dict(kwargs)
        self._client = anthropic.AsyncAnthropic(**kwargs)
        self._key_ring = key_ring
        self._clients: dict[str, anthropic.AsyncAnthropic] = {}

    async def chat_stream(
        self,
        messages: list[ChatMessage],
        model: str,
        *,
        max_tokens: int = 0,
        temperature: float = 0.7,
        tools: list[dict[str, Any]] | None = None,
        response_format: dict[str, Any] | None = None,
    ) -> AsyncIterator[ChatResponse]:
        system_prompt, msgs = self._convert_messages(messages)
        kwargs: dict[str, Any] = {
            "model": model,
            "messages": msgs,
            "temperature": temperature,
        }
        self._apply_max_tokens(kwargs, max_tokens)
        if self.name.startswith("opencode"):
            from app.providers.session_context import opencode_session_id

            kwargs["extra_headers"] = {"x-opencode-session": opencode_session_id()}
        if system_prompt:
            kwargs["system"] = system_prompt
        if tools:
            kwargs["tools"] = self._convert_tools(tools)

        input_tokens = 0
        output_tokens = 0
        client, key_item = await self._resolve_client()
        drop_unsupported_params(client.messages.stream, kwargs)
        try:
            async with client.messages.stream(**kwargs) as stream:
                async for event in stream:
                    if event.type == "content_block_delta":
                        delta = event.delta
                        if hasattr(delta, "text"):
                            yield ChatResponse(content=delta.text)
                        elif hasattr(delta, "partial_json"):
                            pass
                    elif event.type == "message_start":
                        usage = getattr(event.message, "usage", None)
                        if usage:
                            input_tokens = getattr(usage, "input_tokens", 0)
                    elif event.type == "message_delta":
                        usage = getattr(event, "usage", None)
                        if usage:
                            output_tokens = getattr(usage, "output_tokens", 0)

                final = await stream.get_final_message()
                tool_calls = []
                if final.content:
                    for block in final.content:
                        if block.type == "tool_use":
                            tool_calls.append(
                                ToolCall(
                                    id=block.id,
                                    name=block.name,
                                    arguments=(
                                        block.input
                                        if isinstance(block.input, str)
                                        else __import__("json").dumps(block.input)
                                    ),
                                )
                            )
                finish = "tool_calls" if tool_calls else "stop"
                if final.stop_reason == "max_tokens":
                    finish = "length"

                final_input, final_cached = _anthropic_usage(getattr(final, "usage", None))
                yield ChatResponse(
                    tool_calls=tool_calls,
                    finish_reason=finish,
                    input_tokens=final_input or input_tokens,
                    output_tokens=output_tokens or getattr(final.usage, "output_tokens", 0),
                    cached_tokens=final_cached,
                    cache_write_tokens=_anthropic_cache_write(
                        getattr(final, "usage", None)
                    ),
                )
        except Exception as exc:
            from app.gateway.key_retry import is_key_scoped_failure
            from app.gateway.key_ring import note_last_error

            note_last_error(self.name, exc)
            if is_key_scoped_failure(exc):
                await self._report_failure(key_item)
            else:
                logger.warning(
                    "provider %s stream failed with a non-credential error (%s); "
                    "key NOT cooled",
                    self.name,
                    type(exc).__name__,
                )
            raise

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
        import json as _json

        system_prompt, msgs = self._convert_messages(messages)
        kwargs: dict[str, Any] = {
            "model": model,
            "messages": msgs,
            "temperature": temperature,
        }
        self._apply_max_tokens(kwargs, max_tokens)
        if self.name.startswith("opencode"):
            from app.providers.session_context import opencode_session_id

            kwargs["extra_headers"] = {"x-opencode-session": opencode_session_id()}
        if system_prompt:
            kwargs["system"] = system_prompt
        if tools:
            kwargs["tools"] = self._convert_tools(tools)

        async def _create(client: Any) -> Any:
            drop_unsupported_params(client.messages.create, kwargs)
            return await client.messages.create(**kwargs)

        resp = await call_with_key_retry(
            provider=self.name,
            resolve=self._resolve_client,
            call=_create,
            report_failure=self._report_failure,
        )

        content = ""
        tool_calls = []
        for block in resp.content:
            if block.type == "text":
                content += block.text
            elif block.type == "tool_use":
                tool_calls.append(
                    ToolCall(
                        id=block.id,
                        name=block.name,
                        arguments=(
                            block.input
                            if isinstance(block.input, str)
                            else _json.dumps(block.input)
                        ),
                    )
                )

        finish = "tool_calls" if tool_calls else "stop"
        if resp.stop_reason == "max_tokens":
            finish = "length"

        resp_input, resp_cached = _anthropic_usage(resp.usage)
        return ChatResponse(
            content=content,
            tool_calls=tool_calls,
            finish_reason=finish,
            input_tokens=resp_input,
            output_tokens=resp.usage.output_tokens,
            cached_tokens=resp_cached,
            cache_write_tokens=_anthropic_cache_write(resp.usage),
        )

    async def embed(self, text: str, model: str) -> EmbeddingResponse:
        raise NotImplementedError("Anthropic does not provide embedding API")

    async def close(self) -> None:
        clients = set(self._clients.values())
        clients.add(self._client)
        for c in clients:
            try:
                await c.close()
            except Exception:
                pass


    async def _resolve_client(self) -> tuple[Any, Any]:
        if self._key_ring is None:
            return self._client, None
        item = await self._key_ring.get_key(self.name)
        if item is None:
            diag = await self._key_ring.diagnose(self.name)
            logger.warning(
                "KeyRing 无可用 key for %s：%s（不回退到 placeholder，直接失败）",
                self.name,
                diag,
            )
            raise NoUsableKeyError(self.name, diag)
        key = item["key"]
        client = self._clients.get(key)
        if client is None:
            if len(self._clients) >= 8:
                self._clients.pop(next(iter(self._clients)))
            kwargs = dict(self._base_kwargs)
            kwargs["api_key"] = key
            client = anthropic.AsyncAnthropic(**kwargs)
            self._clients[key] = client
        return client, item

    async def _report_failure(self, item: Any) -> None:
        if self._key_ring is not None and item is not None:
            try:
                await self._key_ring.report_failure(self.name, item["key"])
            except Exception:
                logger.exception("key ring report_failure failed")


    @staticmethod
    def _anthropic_content(
        content: str | list[dict[str, Any]],
    ) -> str | list[dict[str, Any]]:
        if isinstance(content, str):
            return content
        blocks: list[dict[str, Any]] = []
        for part in content:
            if not isinstance(part, dict):
                continue
            if part.get("type") == "text":
                blocks.append({"type": "text", "text": str(part.get("text", ""))})
                continue
            if part.get("type") != "image_url":
                continue
            url = str((part.get("image_url") or {}).get("url") or "")
            header, _, payload = url.partition(",")
            media_type = (
                (header[5:].split(";")[0] or "").strip().lower() if url.startswith("data:") else ""
            )
            if media_type not in ("image/png", "image/jpeg", "image/gif", "image/webp") or not payload:
                continue
            blocks.append(
                {
                    "type": "image",
                    "source": {"type": "base64", "media_type": media_type, "data": payload},
                }
            )
        return blocks or ""

    @staticmethod
    def _system_text(content: str | list[dict[str, Any]]) -> str:
        if isinstance(content, str):
            return content
        return "\n".join(
            str(part.get("text", ""))
            for part in content
            if isinstance(part, dict) and part.get("type") == "text"
        )

    @staticmethod
    def _apply_max_tokens(kwargs: dict[str, Any], max_tokens: int) -> None:
        kwargs["max_tokens"] = (
            max_tokens if max_tokens and max_tokens > 0 else ANTHROPIC_MAX_OUTPUT_TOKENS
        )

    @staticmethod
    def _convert_messages(
        messages: list[ChatMessage],
    ) -> tuple[str | list[dict[str, Any]], list[dict[str, Any]]]:
        system_parts: list[ChatMessage] = []
        result = []
        for msg in messages:
            if msg.role == "system":
                if msg.content:
                    system_parts.append(msg)
            elif msg.role == "tool":
                result.append(
                    {
                        "role": "user",
                        "content": [
                            {
                                "type": "tool_result",
                                "tool_use_id": msg.tool_call_id,
                                "content": msg.content,
                            }
                        ],
                    }
                )
            elif msg.role == "assistant" and msg.tool_calls:
                content: list[dict[str, Any]] = []
                if isinstance(msg.content, str) and msg.content:
                    content.append({"type": "text", "text": msg.content})
                for tc in msg.tool_calls:
                    content.append(
                        {
                            "type": "tool_use",
                            "id": tc.id,
                            "name": tc.name,
                            "input": _tool_arguments_to_input(
                                tc.arguments, call_id=tc.id
                            ),
                        }
                    )
                result.append({"role": "assistant", "content": content})
            else:
                result.append(
                    {
                        "role": msg.role,
                        "content": AnthropicProvider._anthropic_content(msg.content),
                    }
                )
        if any(m.cache_breakpoint for m in system_parts):
            system: str | list[dict[str, Any]] = [
                (
                    {
                        "type": "text",
                        "text": AnthropicProvider._system_text(m.content),
                        "cache_control": {"type": "ephemeral"},
                    }
                    if m.cache_breakpoint
                    else {"type": "text", "text": AnthropicProvider._system_text(m.content)}
                )
                for m in system_parts
            ]
        else:
            system = "\n\n".join(AnthropicProvider._system_text(m.content) for m in system_parts)
        return system, result

    @staticmethod
    def _convert_tools(tools: list[dict[str, Any]]) -> list[dict[str, Any]]:
        converted = []
        for t in tools:
            func = t.get("function", t)
            raw_schema = func.get("parameters")
            if raw_schema is None:
                raw_schema = func.get("parameters_json")
            converted.append(
                {
                    "name": func.get("name", ""),
                    "description": func.get("description", ""),
                    "input_schema": _schema_to_input_schema(
                        raw_schema, tool_name=str(func.get("name", ""))
                    ),
                }
            )
        return converted
