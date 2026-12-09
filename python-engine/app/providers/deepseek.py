from __future__ import annotations

from typing import Any

from app.providers.openai import OpenAIProvider


class DeepSeekProvider(OpenAIProvider):

    name = "deepseek"

    def __init__(
        self,
        api_key: str,
        base_url: str = "https://api.deepseek.com",
        *,
        key_ring: Any = None,
    ) -> None:
        super().__init__(api_key=api_key, base_url=base_url, key_ring=key_ring)
