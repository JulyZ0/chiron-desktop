from __future__ import annotations

from typing import Any, Protocol


class VectorStore(Protocol):

    async def insert(
        self,
        collection: str,
        ids: list[str],
        vectors: list[list[float]],
        payloads: list[dict[str, Any]],
    ) -> int:
        ...

    async def search(
        self,
        collection: str,
        query_vector: list[float],
        top_k: int = 5,
        threshold: float = 0.5,
        filter_expr: str | None = None,
    ) -> list[dict[str, Any]]:
        ...

    async def delete(
        self,
        collection: str,
        ids: list[str],
    ) -> int:
        ...

    async def ensure_collection(
        self,
        name: str,
        dim: int,
        index_type: str = "IVF_FLAT",
    ) -> None:
        ...

    async def close(self) -> None:
        ...
