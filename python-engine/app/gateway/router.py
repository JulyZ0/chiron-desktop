from __future__ import annotations

import asyncio
import hashlib
import json
import logging
import random
import sys
import time
from collections.abc import AsyncIterator, Awaitable, Callable, Mapping
from typing import Any
from urllib.parse import urlsplit, urlunsplit

import aiohttp

from app.gateway import budget_reserve
from app.gateway.budget import TokenBudget
from app.gateway.cache import SemanticCache
from app.gateway.circuit_breaker import CircuitBreaker
from app.gateway.errors import (
    is_deterministic_client_error,
    is_model_unavailable,
)
from app.gateway.key_ring import note_last_error
from app.gateway.model_compat import (
    DIRECT_PROVIDER_BY_FAMILY,
    model_family,
    plan_allowlist,
    provider_supports_model,
)
from app.gateway.provider import ChatMessage, ChatResponse, EmbeddingResponse, LLMProvider
from app.observability.genai import (
    end_model_span,
    record_model_error,
    record_model_usage,
    start_model_span,
)

logger = logging.getLogger(__name__)

_PREFLIGHT_TOKENS = 4096


def normalize_messages(messages: list[Any]) -> list[ChatMessage]:
    normalized: list[ChatMessage] = []
    for m in messages:
        if isinstance(m, ChatMessage):
            normalized.append(m)
        elif isinstance(m, dict):
            normalized.append(
                ChatMessage(
                    role=str(m.get("role", "user")),
                    content=m.get("content") or "",
                    tool_call_id=str(m.get("tool_call_id", "") or ""),
                    cache_breakpoint=bool(m.get("cache_breakpoint")),
                )
            )
        else:
            raise TypeError(f"unsupported message type: {type(m).__name__}")
    return normalized


class GatewayRouter:

    DEFAULT_COST: dict[str, float] = {
        "anthropic": 3.0,
        "openai": 5.0,
        "deepseek": 0.2,
    }
    DEFAULT_QUALITY: dict[str, float] = {
        "anthropic": 0.95,
        "openai": 0.90,
        "deepseek": 0.80,
    }

    PROBE_MODELS: dict[str, str] = {
        "openai": "gpt-3.5-turbo",
        "anthropic": "claude-3-haiku-20240307",
        "deepseek": "deepseek-chat",
        "google": "gemini-2.0-flash",
        "xai": "grok-beta",
        "groq": "llama-3.1-8b-instant",
        "mistral": "mistral-small-latest",
        "moonshot": "moonshot-v1-8k",
        "zhipu": "glm-4-flash",
        "dashscope": "qwen-turbo",
        "minimax": "abab6.5s-chat",
        "baichuan": "Baichuan4",
        "hunyuan": "hunyuan-lite",
        "stepfun": "step-1-8k",
        "openrouter": "openai/gpt-4o-mini",
        "siliconflow": "Qwen/Qwen2.5-7B-Instruct",
        "ollama": "llama3.2",
    }

    def __init__(
        self,
        providers: dict[str, LLMProvider],
        cache: SemanticCache | None = None,
        budget: TokenBudget | None = None,
        rate_limiter: Any | None = None,
        user_rate_limiter: Any | None = None,
        token_quota: Any | None = None,
        weights: dict[str, float] | None = None,
        gateway_url: str = "",
        internal_token: str = "",
        provider_catalog: list[dict[str, Any]] | None = None,
        provider_refresh: Callable[[], Awaitable[int]] | None = None,
    ):
        self._providers = providers
        self._catalog: dict[str, dict[str, Any]] = {
            str(item.get("id")): item
            for item in (provider_catalog or [])
            if isinstance(item, dict) and item.get("id")
        }
        self._breakers = {
            name: CircuitBreaker(provider=name, kind="chat") for name in providers
        }
        self._embed_breakers = {
            name: CircuitBreaker(provider=name, kind="embed") for name in providers
        }
        self._latencies: dict[str, float] = {
            name: 500.0 for name in providers
        }
        self._cache = cache
        self._budget = budget
        self._rate_limiter = rate_limiter
        self._user_rate_limiter = user_rate_limiter
        self._token_quota = token_quota
        self._weights = weights or {"cost": 0.3, "latency": 0.3, "quality": 0.4}
        self._tenant_routes: dict[int, list[dict[str, Any]]] = {}
        self._gateway_url = gateway_url
        self._internal_token = internal_token
        self._provider_refresh = provider_refresh
        self._refresh_lock = asyncio.Lock()
        self._refresh_min_interval = 2.0
        self._last_refresh_mono = 0.0


    def register_provider(
        self, name: str, provider: LLMProvider, preset: dict[str, Any] | None = None
    ) -> None:
        self._providers[name] = provider
        if name not in self._breakers:
            self._breakers[name] = CircuitBreaker(provider=name, kind="chat")
        if name not in self._embed_breakers:
            self._embed_breakers[name] = CircuitBreaker(provider=name, kind="embed")
        self._latencies.setdefault(name, 500.0)
        if preset is not None:
            self._catalog.setdefault(name, preset)

    async def refresh_providers(self, *, force: bool = False, reason: str = "") -> int:
        if self._provider_refresh is None:
            return 0
        async with self._refresh_lock:
            now = time.monotonic()
            if not force and now - self._last_refresh_mono < self._refresh_min_interval:
                return 0
            self._last_refresh_mono = now
            try:
                added = await self._provider_refresh()
            except Exception as exc:  # noqa: BLE001 - 补注册失败不该把这一轮请求变成异常
                logger.warning("provider refresh failed (%s): %s", reason or "lazy", exc)
                return 0
            if added:
                logger.info(
                    "LLM providers registered at runtime: +%d (total=%d, reason=%s)",
                    added,
                    len(self._providers),
                    reason or "lazy",
                )
            return added

    @staticmethod
    def _runtime_user_id() -> str:
        try:
            from app.tools.context import get_user_id

            return get_user_id()
        except Exception:  # noqa: BLE001
            return ""

    @staticmethod
    def _runtime_cache_identity(
        tenant_id: int, private: bool | None
    ) -> tuple[int, str, bool]:
        try:
            from app.tools.context import (
                get_tenant_id_int,
                get_tool_context,
                to_tenant_int,
            )

            cache_tenant = to_tenant_int(tenant_id) or get_tenant_id_int()
            raw_user = get_tool_context("user_id", "")
            user_id = (
                str(raw_user).strip()
                if raw_user is not None and not isinstance(raw_user, bool)
                else ""
            )
            visibility = get_tool_context("session_visibility")
            if visibility is None:
                visibility = get_tool_context("cache_scope")
            if isinstance(visibility, Mapping):
                visibility = visibility.get("visibility", "")
            normalized = str(visibility or "").strip().lower()
        except Exception:  # noqa: BLE001
            return 0, "", True

        if normalized:
            cache_private = normalized not in {"public", "shared", "tenant"}
            if private is True:
                cache_private = True
        else:
            cache_private = private is not False
        return cache_tenant, user_id, cache_private

    @staticmethod
    def _cache_runtime_policy() -> dict[str, Any]:
        try:
            from app.tools.context import get_all

            context = get_all()
        except Exception:  # noqa: BLE001
            return {}
        policy: dict[str, Any] = {}
        for key in (
            "project",
            "project_locator",
            "plugin_names",
            "activated_tools",
            "tools_mode",
            "approval_mode",
            "cache_policy",
            "unattended",
            "takeover",
            "subagent_depth",
        ):
            if key not in context:
                continue
            value = context[key]
            if isinstance(value, (set, frozenset)):
                value = sorted(str(item) for item in value)
            elif isinstance(value, tuple):
                value = list(value)
            policy[key] = value
        return policy

    @classmethod
    def _cache_policy_digest(
        cls,
        messages: list[ChatMessage],
        model: str,
        provider: LLMProvider,
        max_tokens: int,
        temperature: float,
        tools: list[dict[str, Any]] | None,
        response_format: dict[str, Any] | None,
        caller_policy_digest: str,
    ) -> str:
        payload = {
            "schema": 1,
            "messages": [message.to_dict() for message in messages],
            "model": model,
            "provider": provider.name,
            "max_tokens": max_tokens,
            "temperature": temperature,
            "tools": tools,
            "response_format": response_format,
            "runtime_policy": cls._cache_runtime_policy(),
            "caller_policy_digest": (
                caller_policy_digest.strip()
                if isinstance(caller_policy_digest, str)
                else ""
            ),
        }
        try:
            raw = json.dumps(
                payload,
                sort_keys=True,
                ensure_ascii=False,
                separators=(",", ":"),
                allow_nan=False,
            ).encode("utf-8")
        except (TypeError, ValueError, OverflowError) as exc:
            logger.debug("Cache policy digest computation failed: %s", exc)
            return ""
        return hashlib.sha256(raw).hexdigest()

    def _model_lineage(self, provider: LLMProvider, model: str) -> dict[str, Any]:
        preset = self._catalog.get(provider.name) or {}
        base_kwargs = getattr(provider, "_base_kwargs", {})
        endpoint = ""
        if isinstance(base_kwargs, Mapping):
            endpoint = str(base_kwargs.get("base_url") or "")
        if not endpoint:
            endpoint = str(getattr(provider, "_base", "") or "")
        if not endpoint:
            try:
                from app.providers.catalog import provider_base_url

                endpoint = provider_base_url(
                    {**preset, "id": str(preset.get("id") or provider.name)}
                )
            except Exception:  # noqa: BLE001
                endpoint = str(preset.get("base_url") or "")
        if endpoint:
            try:
                parts = urlsplit(endpoint)
                endpoint = urlunsplit(
                    (parts.scheme, parts.netloc.rsplit("@", 1)[-1], parts.path, "", "")
                )
            except ValueError:
                endpoint = ""

        implementation = f"{type(provider).__module__}.{type(provider).__qualname__}"
        lowered = implementation.lower()
        if "responses" in lowered:
            protocol = "responses"
        elif "anthropic" in lowered:
            protocol = "anthropic"
        else:
            try:
                from app.providers.catalog import provider_kind

                protocol = provider_kind(preset)
            except Exception:  # noqa: BLE001
                protocol = str(preset.get("kind") or "openai")
        revision = (
            preset.get("revision")
            or preset.get("model_revision")
            or preset.get("version")
            or ""
        )
        return {
            "provider": provider.name,
            "model": model,
            "protocol": protocol,
            "endpoint": endpoint,
            "catalog_revision": revision,
            "implementation": implementation,
        }

    def _cache_domain_kwargs(
        self,
        *,
        user_id: str,
        private: bool,
        messages: list[ChatMessage],
        model: str,
        provider: LLMProvider,
        max_tokens: int,
        temperature: float,
        tools: list[dict[str, Any]] | None,
        extra_kwargs: dict[str, Any],
        caller_policy_digest: str,
    ) -> dict[str, Any]:
        effective_response_format = extra_kwargs.get("response_format")
        digest = self._cache_policy_digest(
            messages,
            model,
            provider,
            max_tokens,
            temperature,
            tools,
            effective_response_format,
            caller_policy_digest,
        )
        if not digest:
            return {}
        return {
            "user_id": user_id,
            "private": private,
            "policy_digest": digest,
            "model_lineage": self._model_lineage(provider, model),
        }

    async def _model_rate_reason(self, tenant_id: int) -> str:
        limiter = self._rate_limiter
        if limiter is not None and tenant_id:
            try:
                if not await limiter.allow(tenant_id):
                    return "tenant"
            except Exception as exc:  # noqa: BLE001
                logger.warning("model rate limiter failed; allowing call: %s", exc)

        user_id = self._runtime_user_id()
        user_limiter = self._user_rate_limiter
        if user_limiter is not None and user_id:
            try:
                if not await user_limiter.allow(user_id):
                    return "user"
            except Exception as exc:  # noqa: BLE001
                logger.warning("user model rate limiter failed; allowing call: %s", exc)

        quota = self._token_quota
        if quota is not None:
            try:
                scope = await quota.exceeded(tenant_id, user_id)
                if scope:
                    return str(scope)
            except Exception as exc:  # noqa: BLE001
                logger.warning("token quota check failed; allowing call: %s", exc)
        return ""

    async def _record_model_tokens(self, tenant_id: int, tokens: int) -> None:
        quota = self._token_quota
        if quota is None or tokens <= 0:
            return
        try:
            await quota.add(tenant_id, self._runtime_user_id(), tokens)
        except Exception as exc:  # noqa: BLE001 - 记账失败不影响已完成的调用
            logger.warning("token quota add failed: %s", exc)

    @staticmethod
    def _bypass_purpose() -> str:
        try:
            from app.providers.session_context import get_llm_session_id

            sid = str(get_llm_session_id() or "").strip()
        except Exception:  # noqa: BLE001
            return "bypass"
        if not sid:
            return "bypass"
        if sid.startswith("chiron-bypass-"):
            label = sid[len("chiron-bypass-") :]
        else:
            label = sid.split(":", 1)[0]
        label = label.strip()
        return label or "bypass"

    async def _observe_bypass_usage(
        self, tenant_id: int, model: str, input_tokens: int, output_tokens: int
    ) -> int:
        if tenant_id:
            return 0
        from app.gateway.auxiliary_usage import observe_auxiliary_usage

        if not self._runtime_tenant_id() and not self._runtime_user_id():
            return 0
        return await observe_auxiliary_usage(
            self,
            purpose=self._bypass_purpose(),
            model=model,
            input_tokens=input_tokens,
            output_tokens=output_tokens,
        )

    @staticmethod
    def _runtime_tenant_id() -> int:
        try:
            from app.tools.context import get_tenant_id_int

            return int(get_tenant_id_int() or 0)
        except Exception:  # noqa: BLE001
            return 0

    async def chat_stream(
        self,
        messages: list[Any],
        model: str,
        *,
        tenant_id: int = 0,
        provider_hint: str = "",
        max_tokens: int = 0,
        temperature: float = 0.7,
        tools: list[dict[str, Any]] | None = None,
        response_format: dict[str, Any] | None = None,
        private: bool | None = None,
        policy_digest: str = "",
    ) -> AsyncIterator[ChatResponse]:
        messages = normalize_messages(messages)
        provider: LLMProvider | None = None
        extra_kwargs: dict[str, Any] | None = None
        effective_response_format: dict[str, Any] | None = None
        cache_tenant = 0
        cache_kwargs: dict[str, Any] = {}

        if self._cache and not tools:
            cache_tenant, cache_user, cache_private = self._runtime_cache_identity(
                tenant_id, private
            )
            if not cache_private and cache_tenant and cache_user and model:
                provider = await self._select(
                    model, provider_hint, tenant_id=tenant_id or cache_tenant
                )
                if not provider:
                    yield ChatResponse(
                        content="",
                        finish_reason="error",
                        provider="none",
                        model=model,
                        message=self._no_provider_message(model),
                    )
                    return
                extra_kwargs = self._provider_extra_kwargs(provider, response_format)
                effective_response_format = extra_kwargs.get("response_format")
                cache_kwargs = self._cache_domain_kwargs(
                    user_id=cache_user,
                    private=cache_private,
                    messages=messages,
                    model=model,
                    provider=provider,
                    max_tokens=max_tokens,
                    temperature=temperature,
                    tools=tools,
                    extra_kwargs=extra_kwargs,
                    caller_policy_digest=policy_digest,
                )
                if cache_kwargs:
                    cached = await self._cache.lookup(
                        cache_tenant,
                        model,
                        messages,
                        tools,
                        temperature,
                        effective_response_format,
                        **cache_kwargs,
                    )
                    if cached:
                        logger.info(
                            "Stream cache HIT for model=%s provider=%s",
                            model,
                            provider.name,
                        )
                        yield cached
                        return

        rate_scope = await self._model_rate_reason(tenant_id)
        if rate_scope:
            yield ChatResponse(
                content="",
                finish_reason="error",
                provider="none",
                model=model,
                error_code="rate_limited",
                message=f"model calls rate limited for this {rate_scope}",
            )
            return

        if provider is None:
            provider = await self._select(model, provider_hint, tenant_id=tenant_id)
        if not provider:
            yield ChatResponse(
                content="",
                finish_reason="error",
                provider="none",
                model=model,
                message=self._no_provider_message(model),
            )
            return

        estimated = max_tokens if max_tokens and max_tokens > 0 else _PREFLIGHT_TOKENS
        reservation = None
        if self._budget and tenant_id:
            reservation = await budget_reserve.reserve(self._budget, tenant_id, estimated)
            if reservation is None:
                yield ChatResponse(
                    content="",
                    finish_reason="error",
                    provider=provider.name,
                    model=model,
                    message=f"token budget exceeded for tenant {tenant_id}",
                )
                return

        start = time.monotonic()
        span = start_model_span(
            model=model, provider=provider.name, tenant_id=tenant_id, stream=True
        )
        full_content = ""
        full_tool_calls = []
        finish_reason = ""
        total_input = 0
        total_output = 0
        if extra_kwargs is None:
            extra_kwargs = self._provider_extra_kwargs(provider, response_format)
        try:
            async for chunk in provider.chat_stream(
                messages,
                model,
                max_tokens=max_tokens,
                temperature=temperature,
                tools=tools,
                **extra_kwargs,
            ):
                chunk.provider = provider.name
                chunk.model = model
                if chunk.content:
                    full_content += chunk.content
                if chunk.tool_calls:
                    full_tool_calls.extend(chunk.tool_calls)
                if chunk.finish_reason:
                    finish_reason = chunk.finish_reason
                if chunk.input_tokens:
                    total_input += chunk.input_tokens
                if chunk.output_tokens:
                    total_output += chunk.output_tokens
                yield chunk

            self._breakers[provider.name].record_success()

            if (
                self._cache
                and cache_kwargs
                and not tools
                and finish_reason != "error"
                and full_content
            ):
                resp = ChatResponse(
                    content=full_content,
                    finish_reason=finish_reason,
                    provider=provider.name,
                    model=model,
                    input_tokens=total_input,
                    output_tokens=total_output,
                )
                await self._cache.store(
                    cache_tenant,
                    model,
                    messages,
                    tools,
                    temperature,
                    resp,
                    effective_response_format,
                    **cache_kwargs,
                )


        except Exception as e:
            if is_deterministic_client_error(e):
                logger.error(
                    "Provider %s rejected model=%s deterministically (not counted as failure): %s",
                    provider.name,
                    model,
                    str(e)[:300],
                )
            else:
                self._breakers[provider.name].record_failure()
                logger.error("Provider %s chat_stream failed: %s", provider.name, e)
            note_last_error(provider.name, e)
            record_model_error(span, e)
            yield ChatResponse(
                content="",
                finish_reason="error",
                provider=provider.name,
                model=model,
                message=self._stream_error_message(model, provider.name, e),
            )
        finally:
            _exc = sys.exc_info()[1]
            if self._budget and tenant_id and reservation is not None:
                try:
                    if isinstance(_exc, GeneratorExit):
                        await budget_reserve.release(self._budget, reservation)
                    elif finish_reason == "error" or _exc is not None:
                        await budget_reserve.release(self._budget, reservation)
                    else:
                        await budget_reserve.commit(
                            self._budget, reservation, total_input + total_output
                        )
                except Exception:
                    logger.warning("budget settle failed (non-blocking)")
            elapsed = (time.monotonic() - start) * 1000
            self._latencies[provider.name] = (
                self._latencies[provider.name] * 0.8 + elapsed * 0.2
            )
            record_model_usage(
                span,
                input_tokens=total_input,
                output_tokens=total_output,
                finish_reason=finish_reason,
                response_model=model,
            )
            end_model_span(span)
            if not isinstance(_exc, GeneratorExit):
                await self._record_model_tokens(tenant_id, total_input + total_output)

    async def chat(
        self,
        messages: list[Any],
        model: str,
        *,
        tenant_id: int = 0,
        provider_hint: str = "",
        max_tokens: int = 0,
        temperature: float = 0.7,
        tools: list[dict[str, Any]] | None = None,
        response_format: dict[str, Any] | None = None,
        private: bool | None = None,
        policy_digest: str = "",
    ) -> ChatResponse:
        messages = normalize_messages(messages)
        provider: LLMProvider | None = None
        extra_kwargs: dict[str, Any] | None = None
        effective_response_format: dict[str, Any] | None = None
        cache_tenant = 0
        cache_kwargs: dict[str, Any] = {}

        if self._cache and not tools:
            cache_tenant, cache_user, cache_private = self._runtime_cache_identity(
                tenant_id, private
            )
            if not cache_private and cache_tenant and cache_user and model:
                provider = await self._select(
                    model, provider_hint, tenant_id=tenant_id or cache_tenant
                )
                if not provider:
                    return ChatResponse(
                        content="",
                        finish_reason="error",
                        message=self._no_provider_message(model),
                        provider="none",
                        model=model,
                    )
                extra_kwargs = self._provider_extra_kwargs(provider, response_format)
                effective_response_format = extra_kwargs.get("response_format")
                cache_kwargs = self._cache_domain_kwargs(
                    user_id=cache_user,
                    private=cache_private,
                    messages=messages,
                    model=model,
                    provider=provider,
                    max_tokens=max_tokens,
                    temperature=temperature,
                    tools=tools,
                    extra_kwargs=extra_kwargs,
                    caller_policy_digest=policy_digest,
                )
                if cache_kwargs:
                    cached = await self._cache.lookup(
                        cache_tenant,
                        model,
                        messages,
                        tools,
                        temperature,
                        effective_response_format,
                        **cache_kwargs,
                    )
                    if cached:
                        logger.info(
                            "Cache hit for model=%s provider=%s", model, provider.name
                        )
                        return cached

        rate_scope = await self._model_rate_reason(tenant_id)
        if rate_scope:
            return ChatResponse(
                content="",
                finish_reason="error",
                provider="none",
                model=model,
                error_code="rate_limited",
                message=f"model calls rate limited for this {rate_scope}",
            )

        if provider is None:
            provider = await self._select(model, provider_hint, tenant_id=tenant_id)
        if not provider:
            return ChatResponse(
                content="",
                finish_reason="error",
                message=self._no_provider_message(model),
                provider="none",
                model=model,
            )

        reservation = None
        if self._budget and tenant_id:
            reservation = await budget_reserve.reserve(
                self._budget,
                tenant_id,
                max_tokens if max_tokens and max_tokens > 0 else _PREFLIGHT_TOKENS,
            )
            if reservation is None:
                return ChatResponse(
                    content="",
                    finish_reason="error",
                    message="tenant budget exhausted",
                    provider=provider.name,
                    model=model,
                )

        start = time.monotonic()
        span = start_model_span(
            model=model, provider=provider.name, tenant_id=tenant_id, stream=False
        )
        if extra_kwargs is None:
            extra_kwargs = self._provider_extra_kwargs(provider, response_format)
        try:
            resp = await provider.chat(
                messages,
                model,
                max_tokens=max_tokens,
                temperature=temperature,
                tools=tools,
                **extra_kwargs,
            )
            resp.provider = provider.name
            resp.model = model
            record_model_usage(
                span,
                input_tokens=resp.input_tokens,
                output_tokens=resp.output_tokens,
                cached_tokens=resp.cached_tokens,
                finish_reason=resp.finish_reason,
                response_model=model,
            )
            await self._record_model_tokens(
                tenant_id, resp.input_tokens + resp.output_tokens
            )

            self._breakers[provider.name].record_success()

            if self._cache and cache_kwargs and not tools and resp.finish_reason != "error":
                await self._cache.store(
                    cache_tenant,
                    model,
                    messages,
                    tools,
                    temperature,
                    resp,
                    effective_response_format,
                    **cache_kwargs,
                )

            if self._budget and reservation is not None:
                await budget_reserve.commit(
                    self._budget, reservation, resp.input_tokens + resp.output_tokens
                )

            return resp
        except Exception as e:
            if is_deterministic_client_error(e):
                logger.error(
                    "Provider %s rejected model=%s deterministically (not counted as failure): %s",
                    provider.name,
                    model,
                    str(e)[:300],
                )
            else:
                self._breakers[provider.name].record_failure()
                logger.error("Provider %s chat failed: %s", provider.name, e)
            note_last_error(provider.name, e)
            record_model_error(span, e)
            return ChatResponse(
                content="",
                finish_reason="error",
                message=self._stream_error_message(model, provider.name, e),
                provider=provider.name,
                model=model,
            )
        finally:
            elapsed = (time.monotonic() - start) * 1000
            self._latencies[provider.name] = (
                self._latencies[provider.name] * 0.8 + elapsed * 0.2
            )
            end_model_span(span)

    async def delete_cache(
        self,
        messages: list[Any],
        model: str,
        *,
        tenant_id: int = 0,
        provider_hint: str = "",
        max_tokens: int = 0,
        temperature: float = 0.7,
        tools: list[dict[str, Any]] | None = None,
        response_format: dict[str, Any] | None = None,
        private: bool | None = None,
        policy_digest: str = "",
    ) -> int:
        if not self._cache or tools or not model:
            return 0
        messages = normalize_messages(messages)
        cache_tenant, cache_user, cache_private = self._runtime_cache_identity(
            tenant_id, private
        )
        if cache_private or not cache_tenant or not cache_user:
            return 0
        provider = await self._select(
            model, provider_hint, tenant_id=tenant_id or cache_tenant
        )
        if not provider:
            return 0
        extra_kwargs = self._provider_extra_kwargs(provider, response_format)
        cache_kwargs = self._cache_domain_kwargs(
            user_id=cache_user,
            private=cache_private,
            messages=messages,
            model=model,
            provider=provider,
            max_tokens=max_tokens,
            temperature=temperature,
            tools=tools,
            extra_kwargs=extra_kwargs,
            caller_policy_digest=policy_digest,
        )
        if not cache_kwargs:
            return 0
        return await self._cache.delete(
            cache_tenant,
            model,
            messages,
            tools,
            temperature,
            extra_kwargs.get("response_format"),
            **cache_kwargs,
        )

    def _provider_extra_kwargs(
        self, provider: LLMProvider, response_format: dict[str, Any] | None
    ) -> dict[str, Any]:
        if not response_format:
            return {}
        if not getattr(provider, "supports_response_format", False):
            logger.info(
                "Provider %s does not support response_format; dropping it "
                "(the answer will be plain text)",
                provider.name,
            )
            return {}
        return {"response_format": response_format}

    async def embed(
        self, text: str, model: str, provider_hint: str = ""
    ) -> EmbeddingResponse:
        provider = await self._select(model, provider_hint, embed=True)
        if not provider:
            return EmbeddingResponse()

        try:
            resp = await provider.embed(text, model)
            self._embed_breakers[provider.name].record_success()
            return resp
        except Exception as e:
            self._embed_breakers[provider.name].record_failure()
            logger.error("Provider %s embed failed: %s", provider.name, e)
            return EmbeddingResponse()

    def _probe_model(self, name: str) -> str:
        preset = self._catalog.get(name) or {}
        model = str(preset.get("probe_model") or "").strip()
        if model:
            return model
        return self.PROBE_MODELS.get(name, "")

    async def health_check(self) -> dict[str, Any]:
        result = {}
        for name, provider in self._providers.items():
            breaker = self._breakers[name]
            probe_model = self._probe_model(name)
            if not probe_model:
                result[name] = {
                    "status": "ok",
                    "circuit": breaker.state.value,
                    "probe": "skipped",
                }
                continue
            try:
                from app.providers.session_context import llm_session_scope

                with llm_session_scope("provider-probe", key=name):
                    resp = await provider.chat(
                        [ChatMessage(role="user", content="ping")],
                        model=probe_model,
                        max_tokens=1,
                        temperature=0,
                    )
                if resp.finish_reason != "error":
                    breaker.record_success()
                    result[name] = {"status": "ok", "circuit": breaker.state.value}
                else:
                    result[name] = {
                        "status": "error",
                        "circuit": breaker.state.value,
                        "message": "probe failed",
                    }
            except Exception as e:
                breaker.record_failure()
                result[name] = {
                    "status": "error",
                    "circuit": breaker.state.value,
                    "message": str(e),
                }
        return result

    async def reset_breaker(self, provider_name: str) -> bool:
        if provider_name not in self._breakers:
            return False
        self._breakers[provider_name].reset()
        if provider_name in self._embed_breakers:
            self._embed_breakers[provider_name].reset()
        logger.info("Circuit breaker reset for provider=%s", provider_name)
        return True

    async def close(self) -> None:
        for p in self._providers.values():
            await p.close()

    def stats(self) -> dict[str, Any]:
        return {
            "providers": {
                name: {
                    "circuit_state": self._breakers[name].state.value,
                    "embed_circuit_state": (
                        self._embed_breakers[name].state.value
                        if name in self._embed_breakers
                        else ""
                    ),
                    "avg_latency_ms": round(self._latencies[name], 1),
                }
                for name in self._providers
            },
            "cache": self._cache.stats() if self._cache else None,
            "tenant_routes": len(self._tenant_routes),
        }


    async def sync_routes(self) -> int:
        if not self._gateway_url or not self._internal_token:
            logger.info("sync_routes skipped: gateway_url or internal_token not set")
            return 0
        try:
            async with aiohttp.ClientSession() as session:
                async with session.get(
                    f"{self._gateway_url}/v1/internal/model-routes",
                    headers={"X-Internal-Token": self._internal_token},
                    timeout=aiohttp.ClientTimeout(total=10),
                ) as resp:
                    if resp.status != 200:
                        logger.warning("sync_routes HTTP %d from gateway", resp.status)
                        return 0
                    data = await resp.json()
                    routes = data.get("routes", [])
        except Exception as e:
            logger.warning("sync_routes failed: %s", e)
            return 0

        from app.tools.context import to_tenant_int

        tenant_map: dict[int, list[dict[str, Any]]] = {}
        for r in routes:
            tid = to_tenant_int(r.get("tenant_id", ""))
            if not tid:
                continue
            if tid not in tenant_map:
                tenant_map[tid] = []
            tenant_map[tid].append(r)
        self._tenant_routes = tenant_map
        logger.info("sync_routes loaded %d routes for %d tenants", len(routes), len(tenant_map))
        return len(routes)

    def _get_tenant_provider(self, model: str, tenant_id: int) -> str | None:
        if not tenant_id or tenant_id not in self._tenant_routes:
            return None
        for route in self._tenant_routes.get(tenant_id, []):
            if route.get("model_id") == model and route.get("enabled", True):
                primary = route.get("primary_provider")
                return str(primary) if primary else None
        return None


    def _no_provider_message(self, model: str) -> str:
        configured = sorted(self._providers.keys())
        if not configured:
            return (
                f"no LLM provider available for model={model}: 引擎当前没有注册任何提供商。"
                "请在「管理后台 → API 密钥」为某个服务提供商添加密钥并保存（保存后自动生效，"
                "无需重启）；用环境变量部署的则设置对应的 *_API_KEY 后重启服务。"
            )
        compatible = [n for n in configured if self._provider_accepts(n, model)]
        if not compatible:
            family = model_family(model)
            needed = DIRECT_PROVIDER_BY_FAMILY.get(family, "")
            parts = [
                f"no LLM provider available for model={model}: 已注册 provider="
                f"{','.join(configured)}，但**没有一个支持这个模型**"
            ]
            detail = []
            for name in configured:
                allow = plan_allowlist(name, self._catalog.get(name))
                if allow:
                    detail.append(f"{name}（套餐仅含 {', '.join(allow[:6])}…）")
            if detail:
                parts.append("：" + "、".join(detail))
            if needed:
                parts.append(
                    f"。该模型需要 provider={needed}（直连），当前未配置 —— "
                    f"请在「管理后台 → API 密钥」为 {needed} 添加密钥，"
                    "或在设置里改选套餐内的模型"
                )
            else:
                parts.append("。请为该模型配置对应的 provider，或改选已配置 provider 支持的模型")
            return "".join(parts)
        return (
            f"no LLM provider available for model={model}: 已注册 "
            f"provider={','.join(configured)}，但没有一个可用 —— 请检查该 provider 的端点（BASE_URL）"
            "与密钥是否有效，或稍后重试（熔断中）。"
        )

    def _stream_error_message(
        self, model: str, provider: str, exc: BaseException
    ) -> str:
        if is_model_unavailable(exc):
            family = model_family(model)
            needed = DIRECT_PROVIDER_BY_FAMILY.get(family, "")
            allowed = plan_allowlist(provider, self._catalog.get(provider)) or []
            parts = [
                f"provider {provider} 不支持 model={model}（该模型不在其套餐/清单内）"
            ]
            if allowed:
                parts.append(f"套餐内可用模型族：{', '.join(allowed[:8])}")
            if needed:
                parts.append(
                    f"该模型需要 provider={needed}（直连），请配置它的密钥或改选套餐内模型"
                )
            parts.append(f"upstream: {str(exc)[:300]}")
            return "；".join(parts)
        return f"provider {provider} stream failed: {type(exc).__name__}: {str(exc)[:600]}"

    def _provider_accepts(self, name: str, model: str) -> bool:
        return provider_supports_model(name, self._catalog.get(name), model)

    def _compatible_providers(self, model: str) -> list[LLMProvider]:
        return [
            provider
            for name, provider in self._providers.items()
            if self._provider_accepts(name, model)
        ]

    async def _select(
        self, model: str, hint: str = "", tenant_id: int = 0, embed: bool = False
    ) -> LLMProvider | None:
        breakers = self._embed_breakers if embed else self._breakers
        if tenant_id:
            tenant_provider = self._get_tenant_provider(model, tenant_id)
            if tenant_provider and tenant_provider in self._providers:
                if not self._provider_accepts(tenant_provider, model):
                    logger.warning(
                        "Tenant route provider %s does not support model=%s; "
                        "falling back to a compatible provider",
                        tenant_provider,
                        model,
                    )
                elif breakers[tenant_provider].allow():
                    return self._providers[tenant_provider]
                else:
                    logger.warning(
                        "Tenant route provider %s circuit-open for tenant=%s model=%s, falling back",
                        tenant_provider,
                        tenant_id,
                        model,
                    )
        if hint and hint in self._providers:
            if not self._provider_accepts(hint, model):
                logger.warning(
                    "Hinted provider %s does not support model=%s; choosing a "
                    "compatible provider instead",
                    hint,
                    model,
                )
            elif breakers[hint].allow():
                return self._providers[hint]
            else:
                logger.warning("Hinted provider %s is circuit-open, falling back", hint)

        candidates = self._find_candidates(model)
        if not candidates:
            if await self.refresh_providers(reason="route-miss"):
                return await self._select(model, hint, tenant_id=tenant_id, embed=embed)
            candidates = self._compatible_providers(model)
            if not candidates:
                logger.error(
                    "No registered provider accepts model=%s (providers=%s)",
                    model,
                    ",".join(sorted(self._providers.keys())),
                )
                return None

        available = [p for p in candidates if breakers[p.name].allow()]

        if not available:
            if await self.refresh_providers(reason="all-circuit-open"):
                return await self._select(model, hint, tenant_id=tenant_id, embed=embed)
            logger.error(
                "All providers circuit-open for %s model=%s",
                "embed" if embed else "chat",
                model,
            )
            return None

        return self._weighted_select(available)

    def _find_candidates(self, model: str) -> list[LLMProvider]:
        model_lower = model.lower()
        matched: list[LLMProvider] = []
        for name, preset in self._catalog.items():
            if name not in self._providers:
                continue
            prefixes = preset.get("model_prefixes") or []
            if any(
                str(prefix).lower() in model_lower
                for prefix in prefixes
                if str(prefix).strip()
            ) and self._provider_accepts(name, model):
                matched.append(self._providers[name])
        if matched:
            return matched

        def _pick(name: str) -> list[LLMProvider]:
            if name in self._providers and self._provider_accepts(name, model):
                return [self._providers[name]]
            return []

        if "claude" in model_lower:
            picked = _pick("anthropic")
            if picked:
                return picked
        if "deepseek" in model_lower:
            picked = _pick("deepseek")
            if picked:
                return picked
        if (
            "gpt" in model_lower
            or "o1" in model_lower
            or "o3" in model_lower
            or "embedding" in model_lower
        ):
            picked = _pick("openai")
            if picked:
                return picked
        if "openai" in self._providers:
            picked = _pick("openai")
            if picked:
                return picked
        return self._compatible_providers(model)

    def _provider_cost(self, name: str) -> float:
        preset = self._catalog.get(name) or {}
        cost = preset.get("cost")
        if isinstance(cost, (int, float)):
            return float(cost)
        return self.DEFAULT_COST.get(name, 5.0)

    def _provider_quality(self, name: str) -> float:
        preset = self._catalog.get(name) or {}
        quality = preset.get("quality")
        if isinstance(quality, (int, float)):
            return float(quality)
        return self.DEFAULT_QUALITY.get(name, 0.5)

    def _weighted_select(self, providers: list[LLMProvider]) -> LLMProvider:
        if len(providers) == 1:
            return providers[0]

        scores = []
        for p in providers:
            cost = max(self._provider_cost(p.name), 0.01)
            latency = max(self._latencies.get(p.name, 500.0), 1.0)
            quality = self._provider_quality(p.name)

            score = (
                self._weights["cost"] * (1.0 / cost)
                + self._weights["latency"] * (1000.0 / latency)
                + self._weights["quality"] * quality
            )
            scores.append(score)

        total = sum(scores)
        if total <= 0:
            return random.choice(providers)

        r = random.uniform(0, total)
        cumulative = 0.0
        for p, s in zip(providers, scores, strict=False):
            cumulative += s
            if r <= cumulative:
                return p

        return providers[-1]
