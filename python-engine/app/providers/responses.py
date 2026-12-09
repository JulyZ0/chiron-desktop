from __future__ import annotations

import json
import logging
from collections.abc import AsyncIterator
from typing import Any

import httpx

from app.gateway.key_retry import KEY_SCOPED_STATUS
from app.gateway.key_ring import NoUsableKeyError
from app.gateway.provider import ChatMessage, ChatResponse, LLMProvider, ToolCall

logger = logging.getLogger(__name__)

_EV_TEXT = "response.output_text.delta"
_EV_REASONING = "response.reasoning_summary_text.delta"
_EV_ITEM_DONE = "response.output_item.done"
_EV_COMPLETED = "response.completed"
_EV_FAILED = "response.failed"


class ResponsesProvider(LLMProvider):

    name = "openai-responses"

    def __init__(
        self,
        api_key: str,
        base_url: str = "",
        *,
        timeout: float = 120.0,
        key_ring: Any = None,
    ) -> None:
        self._api_key = api_key
        self._key_ring = key_ring
        base = (base_url or "https://api.openai.com/v1").rstrip("/")
        if base.endswith("/responses"):
            base = base[: -len("/responses")]
        self._base = base
        self._timeout = timeout
        self._client: httpx.AsyncClient | None = None

    async def _resolve_key(self) -> tuple[str, Any]:
        if self._key_ring is None:
            return self._api_key, None
        item = await self._key_ring.get_key(self.name)
        if item is None:
            raise NoUsableKeyError(self.name, await self._key_ring.diagnose(self.name))
        return str(item["key"]), item

    async def _report_key_scoped(self, item: Any, status: int) -> None:
        if self._key_ring is None or item is None or status not in KEY_SCOPED_STATUS:
            return
        try:
            await self._key_ring.report_failure(self.name, str(item["key"]))
        except Exception:  # noqa: BLE001 - 记账失败不打断调用方
            logger.exception("key ring report_failure failed")

    async def _get_client(self) -> httpx.AsyncClient:
        if self._client is None:
            self._client = httpx.AsyncClient(timeout=self._timeout)
        return self._client

    async def close(self) -> None:
        if self._client is not None:
            await self._client.aclose()
            self._client = None


    def build_payload(
        self,
        messages: list[ChatMessage],
        model: str,
        *,
        max_tokens: int = 0,
        temperature: float = 0.7,
        tools: list[dict[str, Any]] | None = None,
        effort: str = "",
        stream: bool = True,
    ) -> dict[str, Any]:
        instructions: list[str] = []
        items: list[dict[str, Any]] = []
        for m in messages:
            role = getattr(m, "role", "user")
            content = getattr(m, "content", "") or ""
            tool_calls = getattr(m, "tool_calls", None)
            tool_call_id = getattr(m, "tool_call_id", "") or ""

            if role == "system":
                if content.strip():
                    instructions.append(content)
                continue
            if role == "tool":
                items.append({
                    "type": "function_call_output",
                    "call_id": tool_call_id,
                    "output": content,
                })
                continue
            if role == "assistant" and tool_calls:
                items.append({
                    "type": "message",
                    "role": "assistant",
                    "content": [{"type": "output_text", "text": content}] if content else [],
                })
                for tc in tool_calls:
                    items.append({
                        "type": "function_call",
                        "call_id": tc.id,
                        "name": tc.name,
                        "arguments": tc.arguments,
                    })
                continue
            text_type = "output_text" if role == "assistant" else "input_text"
            items.append({
                "type": "message",
                "role": role,
                "content": [{"type": text_type, "text": content}],
            })

        payload: dict[str, Any] = {
            "model": model,
            "input": items,
            "stream": stream,
        }
        if max_tokens and max_tokens > 0:
            payload["max_output_tokens"] = max_tokens
        if instructions:
            payload["instructions"] = "\n\n".join(instructions)
        if tools:
            payload["tools"] = [
                {
                    "type": "function",
                    "name": (t.get("function") or {}).get("name", ""),
                    "description": (t.get("function") or {}).get("description", ""),
                    "parameters": (t.get("function") or {}).get("parameters", {}),
                }
                for t in tools
            ]
        from app.providers.reasoning_contract import resolve as resolve_reasoning

        payload.update(resolve_reasoning(effort, provider=self.name, model=model))
        return payload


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
        from app.providers.session_context import get_llm_effort

        payload = self.build_payload(
            messages, model, max_tokens=max_tokens, temperature=temperature,
            tools=tools, effort=get_llm_effort(), stream=True,
        )
        url = f"{self._base}/responses"
        try:
            api_key, item = await self._resolve_key()
        except NoUsableKeyError as exc:
            yield ChatResponse(finish_reason="error", message=str(exc))
            return
        headers = {
            "Authorization": f"Bearer {api_key}",
            "Content-Type": "application/json",
            "Accept": "text/event-stream",
        }
        client = await self._get_client()
        try:
            async with client.stream("POST", url, json=payload, headers=headers) as resp:
                if resp.status_code >= 300:
                    body = (await resp.aread()).decode("utf-8", "replace")[:400]
                    logger.warning("responses: HTTP %d: %s", resp.status_code, body)
                    await self._report_key_scoped(item, resp.status_code)
                    yield ChatResponse(
                        finish_reason="error",
                        message=f"responses API error {resp.status_code}: {body}",
                    )
                    return
                async for chunk in self._parse_stream(resp):
                    yield chunk
        except httpx.HTTPError as exc:
            logger.warning("responses: transport error: %s", exc)
            yield ChatResponse(finish_reason="error", message=f"responses transport error: {exc}")

    async def _parse_stream(self, resp: httpx.Response) -> AsyncIterator[ChatResponse]:
        tool_calls: list[ToolCall] = []
        input_tokens = 0
        output_tokens = 0
        cached_tokens = 0
        done = False
        malformed = 0

        async for line in resp.aiter_lines():
            if not line or not line.startswith("data:"):
                continue
            raw = line[len("data:"):].strip()
            if not raw or raw == "[DONE]":
                continue
            try:
                evt = json.loads(raw)
            except json.JSONDecodeError:
                malformed += 1
                continue
            etype = str(evt.get("type", ""))

            if etype == _EV_TEXT:
                delta = str(evt.get("delta", ""))
                if delta:
                    yield ChatResponse(content=delta)
            elif etype == _EV_REASONING:
                delta = str(evt.get("delta", ""))
                if delta:
                    yield ChatResponse(reasoning_content=delta)
            elif etype == _EV_ITEM_DONE:
                item = evt.get("item") or {}
                if item.get("type") == "function_call":
                    tool_calls.append(ToolCall(
                        id=str(item.get("call_id") or item.get("id") or ""),
                        name=str(item.get("name") or ""),
                        arguments=str(item.get("arguments") or "{}"),
                    ))
            elif etype == _EV_COMPLETED:
                usage = (evt.get("response") or {}).get("usage") or {}
                input_tokens = int(usage.get("input_tokens") or 0)
                output_tokens = int(usage.get("output_tokens") or 0)
                details = usage.get("input_tokens_details") or {}
                cached_tokens = int(details.get("cached_tokens") or 0)
                done = True
            elif etype == _EV_FAILED:
                err = (evt.get("response") or {}).get("error") or {}
                yield ChatResponse(
                    finish_reason="error",
                    message=f"responses failed: {err.get('message') or err}",
                )
                return

        if done:
            if tool_calls:
                yield ChatResponse(
                    tool_calls=tool_calls,
                    finish_reason="tool_calls",
                    input_tokens=input_tokens,
                    output_tokens=output_tokens,
                    cached_tokens=cached_tokens,
                )
            else:
                yield ChatResponse(
                    finish_reason="stop",
                    input_tokens=input_tokens,
                    output_tokens=output_tokens,
                    cached_tokens=cached_tokens,
                )
            return

        detail = "stream ended without a terminal event"
        if tool_calls:
            detail += f"; dropped {len(tool_calls)} tool call(s) from an incomplete attempt"
        if malformed:
            detail += f"; {malformed} malformed SSE frame(s)"
        logger.warning("responses: incomplete attempt: %s", detail)
        yield ChatResponse(finish_reason="error", message=f"responses stream incomplete: {detail}")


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
        from app.providers.session_context import get_llm_effort

        payload = self.build_payload(
            messages, model, max_tokens=max_tokens, temperature=temperature,
            tools=tools, effort=get_llm_effort(), stream=False,
        )
        try:
            api_key, item = await self._resolve_key()
        except NoUsableKeyError as exc:
            return ChatResponse(finish_reason="error", message=str(exc))
        headers = {"Authorization": f"Bearer {api_key}", "Content-Type": "application/json"}
        client = await self._get_client()
        try:
            resp = await client.post(f"{self._base}/responses", json=payload, headers=headers)
        except httpx.HTTPError as exc:
            return ChatResponse(finish_reason="error", message=f"responses transport error: {exc}")
        if resp.status_code >= 300:
            await self._report_key_scoped(item, resp.status_code)
            return ChatResponse(
                finish_reason="error",
                message=f"responses API error {resp.status_code}: {resp.text[:400]}",
            )
        return self.parse_response(resp.json())

    def parse_response(self, body: dict[str, Any]) -> ChatResponse:
        text_parts: list[str] = []
        tool_calls: list[ToolCall] = []
        for item in body.get("output") or []:
            itype = item.get("type")
            if itype == "message":
                for part in item.get("content") or []:
                    if part.get("type") in ("output_text", "text"):
                        text_parts.append(str(part.get("text") or ""))
            elif itype == "function_call":
                tool_calls.append(ToolCall(
                    id=str(item.get("call_id") or item.get("id") or ""),
                    name=str(item.get("name") or ""),
                    arguments=str(item.get("arguments") or "{}"),
                ))
        usage = body.get("usage") or {}
        details = usage.get("input_tokens_details") or {}
        finish = "tool_calls" if tool_calls else "stop"
        if body.get("status") == "incomplete":
            finish = "length"
        return ChatResponse(
            content="".join(text_parts),
            tool_calls=tool_calls,
            finish_reason=finish,
            input_tokens=int(usage.get("input_tokens") or 0),
            output_tokens=int(usage.get("output_tokens") or 0),
            cached_tokens=int(details.get("cached_tokens") or 0),
            model=str(body.get("model") or ""),
        )

    async def embed(self, text: str, model: str | None = None) -> Any:
        raise NotImplementedError(
            "Responses API has no embeddings endpoint; configure a chat-completions "
            "provider (or a dedicated embeddings provider) for embed()."
        )
