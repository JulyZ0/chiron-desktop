from __future__ import annotations

import logging
from typing import Any

logger = logging.getLogger(__name__)

PG = "pg"
MILVUS = "milvus"

_MILVUS = frozenset({"milvus"})
_PG = frozenset({"pg", "pgvector", "postgres", "postgresql"})

_warned: set[str] = set()


def resolve(raw: str | None = None) -> str:
    value = (raw if raw is not None else _settings_value() or "").strip().lower()
    if value in _MILVUS:
        return MILVUS
    if value in _PG or not value:
        return PG
    if value not in _warned:
        _warned.add(value)
        logger.warning(
            "未知记忆向量后端 %r（只支持 pg / milvus），按 pg 走 —— PG 是唯一恒在的存储，"
            "退回别的后端会把语义召回变成静默为空",
            value,
        )
    return PG


def _settings_value() -> str:
    from app.config import settings

    return settings.memory_vector_backend


def parse_vector(value: Any) -> list[float] | None:
    if value is None:
        return None
    if isinstance(value, str):
        import json

        try:
            value = json.loads(value)
        except (json.JSONDecodeError, TypeError):
            return None
        if value is None:
            return None
    items = list(value)
    return items or None


class FailureLog:

    __slots__ = ("_name", "_armed")

    def __init__(self, name: str) -> None:
        self._name = name
        self._armed = True

    def failure(self, reason: str) -> None:
        if self._armed:
            self._armed = False
            logger.error(
                "%s 不可用，本次请求将退回 PG 侧读取（同类故障之后降到 debug，"
                "直到它恢复一次为止）：%s",
                self._name,
                reason,
            )
        else:
            logger.debug("%s 仍不可用: %s", self._name, reason)

    def success(self) -> None:
        self._armed = True



_space_warned: set[str] = set()


def active_embedding_model() -> str:
    from app.config import settings

    local = (settings.local_embedding_model or "").strip()
    return local or (settings.embedding_model or "").strip()


def same_vector_space(
    recorded_model: Any,
    recorded_dim: Any,
    *,
    model: str,
    dim: int,
) -> bool:
    if recorded_model is not None and str(recorded_model) != model:
        return False
    if recorded_dim is not None and int(recorded_dim) != dim:
        return False
    return True


def _space_key(recorded: tuple[Any, Any]) -> str:
    model, dim = recorded
    return f"{model or '口径未知'}/{dim if dim is not None else '?'}"


def report_space_mismatch(skipped: list[Any], *, model: str, dim: int) -> int:
    if not skipped:
        return 0
    for key in sorted({_space_key(s) for s in skipped}):
        if key not in _space_warned:
            _space_warned.add(key)
            logger.warning(
                "L3 摘要向量的口径与当前 %s/%d 不符，这些历史行不参与语义判定（同类只警告一次）：%s",
                model,
                dim,
                key,
            )
    return len(skipped)
