from __future__ import annotations

import math
import time
from dataclasses import dataclass, field
from datetime import UTC, datetime
from enum import Enum, StrEnum
from operator import mul as _mul
from typing import Any, Literal


EntryChannel = Literal["web", "api", "quick_execute", "workflow"]


@dataclass
class SessionMeta:

    session_id: str
    tenant_id: int
    user_id: str
    entry_channel: EntryChannel
    mode: str
    started_at: float
    last_active_at: float
    turn_count: int = 0
    total_tokens_in: int = 0
    total_tokens_out: int = 0
    degraded: bool = False
    flags: dict[str, Any] = field(default_factory=dict)

    def mark_turn_complete(self, tokens_in: int, tokens_out: int) -> None:
        self.turn_count += 1
        self.total_tokens_in += tokens_in
        self.total_tokens_out += tokens_out
        self.last_active_at = time.time()

    def mark_degraded(self, reason: str = "") -> None:
        self.degraded = True
        if reason:
            self.flags["degraded_reason"] = reason


@dataclass
class SessionContext:

    meta: SessionMeta | None
    profile_cached: bool
    summaries_prefetched: int




@dataclass
class Scope:

    tenant_id: int
    user_id: str
    session_id: str
    project: str = ""


class MemoryType(StrEnum):

    PROFILE = "profile"
    SUMMARY = "summary"
    TOPIC = "topic"
    LONG_TERM = "long_term"
    SHORT_TERM = "short_term"




class SlotType(StrEnum):

    IDENTITY = "identity"
    PREFERENCE = "preference"
    DECISION = "decision"
    FACT = "fact"


class SourceType(StrEnum):

    USER_CONFIRMED = "user_confirmed"
    DERIVED = "derived"
    TOOL_WRITTEN = "tool_written"


SLOTS: list[str] = [s.value for s in SlotType]

SLOT_LABELS: dict[str, str] = {
    "identity": "身份",
    "preference": "偏好",
    "decision": "关键决策",
    "fact": "长期事实",
}


@dataclass
class ProfileItem:

    slot: SlotType
    item_key: str
    item_value: Any
    confidence: int
    source: SourceType
    version: int
    confirmed_at: float | None
    last_referenced_at: float | None
    created_at: float
    updated_at: float
    id: str | None = None

    def to_dict(self) -> dict[str, Any]:
        slot_val = self.slot.value if isinstance(self.slot, SlotType) else self.slot
        source_val = (
            self.source.value if isinstance(self.source, SourceType) else self.source
        )
        return {
            "id": self.id or f"{slot_val}:{self.item_key}",
            "slot": slot_val,
            "item_key": self.item_key,
            "item_value": self.item_value,
            "confidence": self.confidence,
            "source": source_val,
            "version": self.version,
            "confirmed_at": self.confirmed_at,
            "last_referenced_at": self.last_referenced_at,
            "created_at": self.created_at,
            "updated_at": self.updated_at,
        }


@dataclass
class MemoryEntry:

    id: str
    tenant_id: int
    user_id: str
    slot: Any
    item_key: str
    item_value: Any
    confidence: int
    source: Any
    embedding: list[float] | None = None
    access_count: int = 0
    last_accessed_at: Any = None
    status: str = "active"
    created_at: Any = None
    updated_at: Any = None
    project: str = ""

    def to_dict(self) -> dict[str, Any]:
        return {
            "id": self.id,
            "slot": enum_value(self.slot),
            "key": self.item_key,
            "value": self.item_value,
            "confidence": self.confidence,
            "source": enum_value(self.source),
            "has_embedding": self.embedding is not None,
            "access_count": self.access_count,
            "last_accessed_at": to_iso(self.last_accessed_at),
            "status": self.status,
            "created_at": to_iso(self.created_at),
            "updated_at": to_iso(self.updated_at),
            "project": self.project,
        }


def enum_value(value: Any) -> str:
    return value.value if isinstance(value, Enum) else str(value)


def to_iso(value: Any) -> str | None:
    if value is None:
        return None
    if isinstance(value, datetime):
        if value.tzinfo is None:
            value = value.replace(tzinfo=UTC)
        iso: str = value.isoformat()
        return iso
    if isinstance(value, (int, float)):
        return datetime.fromtimestamp(value, tz=UTC).isoformat()
    return str(value)


@dataclass
class ProfileUpdateResult:

    success: bool
    item: ProfileItem | None
    conflict: ConflictRef | None = None


@dataclass
class ConflictRef:

    conflict_id: str
    slot: SlotType
    item_key: str
    old_value: Any
    new_value: Any
    old_source: SourceType
    old_confirmed_at: float | None

    def to_dict(self) -> dict[str, Any]:
        return {
            "conflict_id": self.conflict_id,
            "slot": self.slot.value,
            "item_key": self.item_key,
            "old_value": self.old_value,
            "new_value": self.new_value,
            "old_source": self.old_source.value,
            "old_confirmed_at": self.old_confirmed_at,
            "status": "pending",
        }




@dataclass
class SummaryEntry:

    id: str
    tenant_id: int
    user_id: str
    session_id: str
    content: str
    topics: list[str] = field(default_factory=list)
    entities: dict[str, list[str]] = field(default_factory=dict)
    turn_start: int = 0
    turn_end: int = 0
    content_hash: str = ""
    access_count: int = 0
    last_accessed_at: float | None = None
    status: str = "active"
    created_at: float = 0.0
    embedding: list[float] | None = None
    embedding_model: str | None = None
    embedding_dim: int | None = None

    @property
    def embed_text(self) -> str:
        if not self.topics:
            return self.content
        return f"{' '.join(self.topics)}\n{self.content}"

    def to_dict(self) -> dict[str, Any]:
        return {
            "id": self.id,
            "session_id": self.session_id,
            "content": self.content,
            "topics": list(self.topics),
            "entities": dict(self.entities),
            "turn_range": [self.turn_start, self.turn_end],
            "access_count": self.access_count,
            "last_accessed_at": self.last_accessed_at,
            "status": self.status,
            "created_at": self.created_at,
            "has_embedding": self.embedding is not None,
        }


@dataclass
class RecalledItem:

    id: str
    content: str
    topics: list[str]
    entities: dict[str, list[str]]
    turn_range: tuple[int, int]
    session_id: str
    access_count: int
    last_accessed_at: float
    created_at: float
    score: float
    source: str = "recent"


@dataclass
class RecallResult:

    profile_block: str = ""
    summary_items: list[RecalledItem] = field(default_factory=list)

    @property
    def has_content(self) -> bool:
        has_profile = (
            bool(self.profile_block.strip())
            and "暂无用户档案信息" not in self.profile_block
        )
        return has_profile or len(self.summary_items) > 0




@dataclass
class MemoryConflict:

    conflict_id: str
    slot: SlotType
    item_key: str
    old_value: Any
    new_value: Any
    source: SourceType
    tenant_id: int
    user_id: str
    created_at: float
    project: str = ""




@dataclass
class MemoryRef:

    memory_type: MemoryType
    slot: SlotType | None = None
    item_key: str | None = None
    memory_id: str | None = None


@dataclass
class TokenUsage:

    prompt_tokens: int
    completion_tokens: int
    total_tokens: int

    @property
    def tokens_in(self) -> int:
        return self.prompt_tokens

    @property
    def tokens_out(self) -> int:
        return self.completion_tokens




def _mul_sum(a: list[float], b: list[float]) -> float:
    return float(sum(map(_mul, a, b)))


def dot_product(a: list[float], b: list[float]) -> float:
    if len(a) != len(b):
        return 0.0
    return _mul_sum(a, b)


def vector_norm(vec: list[float]) -> float:
    return math.sqrt(_mul_sum(vec, vec))


def unit_vector(vec: list[float]) -> list[float] | None:
    if not vec:
        return None
    norm = vector_norm(vec)
    if norm == 0:
        return None
    return [x / norm for x in vec]


class CosineScorer:

    __slots__ = ("_q", "_norm")

    def __init__(self, query: list[float]) -> None:
        self._q = list(query)
        self._norm = vector_norm(self._q)

    def score(self, candidate: list[float]) -> float:
        if self._norm == 0 or not candidate:
            return 0.0
        cand_norm = vector_norm(candidate)
        if cand_norm == 0:
            return 0.0
        return dot_product(self._q, candidate) / (self._norm * cand_norm)


def cosine_similarity(a: list[float], b: list[float]) -> float:
    if len(a) != len(b):
        return 0.0
    norm_a = vector_norm(a)
    norm_b = vector_norm(b)
    if norm_a == 0 or norm_b == 0:
        return 0.0
    return dot_product(a, b) / (norm_a * norm_b)


def recency_decay(when: datetime | None, half_life_days: float = 60.0) -> float:
    if when is None:
        return 0.5
    if half_life_days <= 0:
        return 0.0
    now = datetime.now(UTC)
    if when.tzinfo is None:
        when = when.replace(tzinfo=UTC)
    age_days = max(0.0, (now - when).total_seconds() / 86400.0)
    return math.exp(-age_days / half_life_days)


def rerank_score(
    similarity: float,
    confidence: int,
    last_accessed_at: datetime | None,
    archived: bool = False,
) -> float:
    base = (
        0.7 * max(0.0, min(1.0, similarity))
        + 0.2 * (max(0, min(100, int(confidence))) / 100.0)
        + 0.1 * recency_decay(last_accessed_at)
    )
    return base * 0.5 if archived else base
