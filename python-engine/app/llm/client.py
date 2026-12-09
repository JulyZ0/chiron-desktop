from __future__ import annotations

import asyncio
import logging
from typing import Any

from app.config import settings

logger = logging.getLogger(__name__)


class LLMClient:

    def __init__(self) -> None:
        self._gateway: Any = None
        self._local_encoder: Any = None
        self._local_encoder_lock = asyncio.Lock()

    def bind_gateway(self, gateway: Any) -> None:
        self._gateway = gateway

    async def embed(self, text: str) -> list[float]:
        embedding = await self._get_local_embedding(text)
        if embedding is None:
            embedding = await self._get_api_embedding(text)
        if not embedding:
            raise RuntimeError(
                "embedding unavailable: no local model configured "
                "(settings.local_embedding_model) and no LLM gateway bound "
                "(bind_gateway) or embed request failed — "
                "refusing to return zero vectors"
            )
        return embedding

    async def _get_local_embedding(self, text: str) -> list[float] | None:
        if not settings.local_embedding_model:
            return None
        try:
            async with self._local_encoder_lock:
                if self._local_encoder is None:
                    from sentence_transformers import SentenceTransformer

                    self._local_encoder = await asyncio.to_thread(
                        SentenceTransformer, settings.local_embedding_model
                    )
            vector = await asyncio.to_thread(self._local_encoder.encode, text)
            return [float(x) for x in vector.tolist()]
        except Exception as e:
            logger.warning("本地嵌入计算失败（回退到 API）: %s", e)
            return None

    async def _get_api_embedding(self, text: str) -> list[float] | None:
        if self._gateway is None:
            return None
        try:
            resp = await self._gateway.embed(text, settings.embedding_model)
            embedding: list[float] = resp.embedding
            return embedding
        except Exception as e:
            logger.warning("API 嵌入计算失败: %s", e)
            return None


llm_client = LLMClient()
