from __future__ import annotations

from typing import Any

from app.providers.anthropic import AnthropicProvider
from app.providers.openai import OpenAIProvider
from app.providers.responses import ResponsesProvider


class NamedOpenAIProvider(OpenAIProvider):

    def __init__(
        self,
        name: str,
        *,
        api_key: str,
        base_url: str = "",
        key_ring: Any = None,
    ) -> None:
        self.name = name
        super().__init__(api_key=api_key, base_url=base_url, key_ring=key_ring)


class NamedResponsesProvider(ResponsesProvider):

    def __init__(
        self,
        name: str,
        *,
        api_key: str,
        base_url: str = "",
        key_ring: Any = None,
    ) -> None:
        self.name = name
        super().__init__(api_key=api_key, base_url=base_url, key_ring=key_ring)


class NamedAnthropicProvider(AnthropicProvider):

    def __init__(
        self,
        name: str,
        *,
        api_key: str,
        base_url: str = "",
        key_ring: Any = None,
    ) -> None:
        self.name = name
        super().__init__(api_key=api_key, base_url=base_url, key_ring=key_ring)
