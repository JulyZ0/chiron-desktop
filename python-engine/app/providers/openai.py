from __future__ import annotations

import logging
from collections.abc import AsyncIterator
from typing import Any

from openai import AsyncOpenAI

from app.gateway.key_retry import call_with_key_retry
from app.gateway.key_ring import NoUsableKeyError
from app.gateway.provider import (
    ChatMessage,
    ChatResponse,
    EmbeddingResponse,
    LLMProvider,
    ToolCall,
    cached_tokens_from_usage,
)
from app.providers.sdk_compat import drop_unsupported_params

logger = logging.getLogger(__name__)

_WITHOUT_STREAM_USAGE: set[tuple[str, str]] = set()


def _status_of(exc: BaseException) -> int | None:
    for attr in ("status_code", "http_status", "status"):
        value = getattr(exc, attr, None)
        if isinstance(value, int):
            return value
    response = getattr(exc, "response", None)
    code = getattr(response, "status_code", None)
    return code if isinstance(code, int) else None


def _blames_stream_options(exc: BaseException) -> bool:
    text = str(exc).lower()
    return "stream_options" in text or "include_usage" in text


class OpenAIProvider(LLMProvider):
    name = "openai"
    supports_response_format = True

    def __init__(
        self, api_key: str, base_url: str = "", *, key_ring: Any = None
    ) -> None:
        from app.config import settings as _settings

        kwargs: dict[str, Any] = {"api_key": api_key}
        if base_url:
            kwargs["base_url"] = base_url
        kwargs["default_headers"] = {"User-Agent": _settings.llm_http_user_agent}
        kwargs["timeout"] = float(_settings.llm_http_timeout)
        self._base_kwargs = dict(kwargs)
        self._client = AsyncOpenAI(**kwargs)
        self._key_ring = key_ring
        self._clients: dict[str, AsyncOpenAI] = {}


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
        kwargs = self._build_kwargs(
            messages, model, max_tokens, temperature, tools, response_format
        )
        kwargs["stream"] = True
        _stream_usage_wanted = (self.name, model) not in _WITHOUT_STREAM_USAGE
        if _stream_usage_wanted:
            kwargs["stream_options"] = {"include_usage": True}

        async def _create(client: Any) -> Any:
            drop_unsupported_params(client.chat.completions.create, kwargs)
            return await client.chat.completions.create(**kwargs)

        try:
            response = await call_with_key_retry(
                provider=self.name,
                resolve=self._resolve_client,
                call=_create,
                report_failure=self._report_failure,
            )
        except Exception as exc:
            if not (
                _stream_usage_wanted
                and _status_of(exc) in (400, 422)
                and _blames_stream_options(exc)
            ):
                raise
            _WITHOUT_STREAM_USAGE.add((self.name, model))
            kwargs.pop("stream_options", None)
            logger.warning(
                "provider %s / model %s 不接受 stream_options.include_usage（400），"
                "已降级为不带用量统计的流式请求；本回合的 token 统计将缺失。",
                self.name, model,
            )
            response = await call_with_key_retry(
                provider=self.name,
                resolve=self._resolve_client,
                call=_create,
                report_failure=self._report_failure,
            )

        tool_calls: list[dict[str, Any]] = []
        input_tokens = 0
        output_tokens = 0
        cached_tokens = 0
        reasoning_content = ""
        usage_reported = False

        async for chunk in response:
            if not chunk.choices:
                if chunk.usage:
                    input_tokens = chunk.usage.prompt_tokens
                    output_tokens = chunk.usage.completion_tokens
                    cached_tokens = cached_tokens_from_usage(chunk.usage)
                continue

            delta = chunk.choices[0].delta

            if hasattr(delta, "reasoning_content") and delta.reasoning_content:
                reasoning_content += delta.reasoning_content
                yield ChatResponse(
                    reasoning_content=delta.reasoning_content
                )

            if delta.content:
                yield ChatResponse(content=delta.content)

            if delta.tool_calls:
                for tc in delta.tool_calls:
                    while len(tool_calls) <= tc.index:
                        tool_calls.append({"id": "", "name": "", "arguments": ""})
                    if tc.id:
                        tool_calls[tc.index]["id"] = tc.id
                    if tc.function:
                        if tc.function.name:
                            tool_calls[tc.index]["name"] = tc.function.name
                        if tc.function.arguments:
                            tool_calls[tc.index]["arguments"] += tc.function.arguments

            finish = chunk.choices[0].finish_reason
            if finish:
                if chunk.usage:
                    input_tokens = chunk.usage.prompt_tokens
                    output_tokens = chunk.usage.completion_tokens
                    cached_tokens = cached_tokens_from_usage(chunk.usage)
                parsed = [
                    ToolCall(id=tc["id"], name=tc["name"], arguments=tc["arguments"])
                    for tc in tool_calls
                    if tc["id"]
                ]
                yield ChatResponse(
                    tool_calls=parsed,
                    finish_reason="tool_calls" if parsed else (finish or "stop"),
                    input_tokens=input_tokens,
                    output_tokens=output_tokens,
                    cached_tokens=cached_tokens,
                )
                usage_reported = input_tokens > 0 or output_tokens > 0

        if not usage_reported and (input_tokens > 0 or output_tokens > 0):
            yield ChatResponse(
                input_tokens=input_tokens,
                output_tokens=output_tokens,
                cached_tokens=cached_tokens,
                finish_reason="stop",
            )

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
        kwargs = self._build_kwargs(
            messages, model, max_tokens, temperature, tools, response_format
        )
        async def _create(client: Any) -> Any:
            drop_unsupported_params(client.chat.completions.create, kwargs)
            return await client.chat.completions.create(**kwargs)

        resp = await call_with_key_retry(
            provider=self.name,
            resolve=self._resolve_client,
            call=_create,
            report_failure=self._report_failure,
        )

        choice = resp.choices[0]
        content = choice.message.content or ""
        tool_calls = []
        if choice.message.tool_calls:
            for tc in choice.message.tool_calls:
                tool_calls.append(
                    ToolCall(
                        id=tc.id, name=tc.function.name, arguments=tc.function.arguments
                    )
                )

        usage = resp.usage
        return ChatResponse(
            content=content,
            tool_calls=tool_calls,
            finish_reason=(
                "tool_calls" if tool_calls else (choice.finish_reason or "stop")
            ),
            input_tokens=usage.prompt_tokens if usage else 0,
            output_tokens=usage.completion_tokens if usage else 0,
            cached_tokens=cached_tokens_from_usage(usage),
        )

    async def embed(self, text: str, model: str) -> EmbeddingResponse:
        async def _embed(client: Any) -> Any:
            return await client.embeddings.create(model=model, input=text)

        resp = await call_with_key_retry(
            provider=self.name,
            resolve=self._resolve_client,
            call=_embed,
            report_failure=self._report_failure,
        )
        usage = resp.usage
        return EmbeddingResponse(
            embedding=resp.data[0].embedding,
            tokens=usage.total_tokens if usage else 0,
        )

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
            client = AsyncOpenAI(**kwargs)
            self._clients[key] = client
        return client, item

    async def _report_failure(self, item: Any) -> None:
        if self._key_ring is not None and item is not None:
            try:
                await self._key_ring.report_failure(self.name, item["key"])
            except Exception:
                logger.exception("key ring report_failure failed")

    def _build_kwargs(
        self,
        messages: list[ChatMessage],
        model: str,
        max_tokens: int,
        temperature: float,
        tools: list[dict[str, Any]] | None,
        response_format: dict[str, Any] | None = None,
    ) -> dict[str, Any]:
        kwargs: dict[str, Any] = {
            "model": model,
            "messages": [m.to_dict() if hasattr(m, "to_dict") else m for m in messages],
            "temperature": temperature,
        }
        if max_tokens and max_tokens > 0:
            kwargs["max_tokens"] = max_tokens
        if response_format:
            kwargs["response_format"] = response_format
        if self.name.startswith("opencode"):
            from app.providers.session_context import opencode_session_id

            kwargs["extra_headers"] = {"x-opencode-session": opencode_session_id()}

        from app.providers import reasoning_contract as _rc
        from app.providers.session_context import get_llm_effort

        _effort = get_llm_effort()
        reasoning_params = _rc.resolve(_effort, provider=self.name, model=model)
        if not reasoning_params and _rc.resolve_contract(self.name, model) is None:
            from app.providers.effort import normalize_reasoning_effort

            level = normalize_reasoning_effort(_effort)
            if level:
                reasoning_params = {"reasoning_effort": level}
        kwargs.update(reasoning_params)
        msgs = kwargs["messages"]
        for i, m in enumerate(msgs):
            if m.get("role") == "tool":
                prev = msgs[i - 1] if i > 0 else None
                if prev:
                    has_tc = bool(prev.get("tool_calls"))
                    logger.info(
                        "Tool msg #%d: prev role=%s has_tool_calls=%s tool_call_id=%s",
                        i,
                        prev.get("role"),
                        has_tc,
                        m.get("tool_call_id", ""),
                    )
        logger.info(
            "LLM call: model=%s msgs=%d roles=%s",
            model,
            len(msgs),
            [m.get("role") for m in msgs],
        )
        if tools:
            converted = []
            for t in tools:
                if "type" in t and t["type"] == "function":
                    converted.append(t)
                else:
                    converted.append({"type": "function", "function": t})
            kwargs["tools"] = converted
            kwargs["tool_choice"] = "auto"
        return kwargs
