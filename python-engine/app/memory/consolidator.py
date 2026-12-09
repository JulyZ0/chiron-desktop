from __future__ import annotations

import hashlib
import logging
import re
import uuid
from collections import Counter
from collections.abc import Awaitable, Callable
from dataclasses import asdict, dataclass
from typing import Any

from app.config import settings
from app.memory.layers import CosineScorer, SummaryEntry
from app.memory.summariser import NothingWorthRememberingError
from app.memory.vector_backend import (
    active_embedding_model,
    report_space_mismatch,
    same_vector_space,
)

logger = logging.getLogger(__name__)

Embedder = Callable[[str], Awaitable[list[float] | None]]
Summariser = Callable[..., Awaitable[str]]


@dataclass
class ConsolidateResult:

    summary: SummaryEntry | None = None
    deduplicated: bool = False
    near_duplicate_of: str | None = None
    skipped: bool = False
    error: str = ""

    def to_dict(self) -> dict[str, Any]:
        return {
            "summary": asdict(self.summary) if self.summary else None,
            "deduplicated": self.deduplicated,
            "near_duplicate_of": self.near_duplicate_of,
            "skipped": self.skipped,
            "error": self.error or None,
        }


class Consolidator:

    def __init__(
        self,
        store: Any,
        embedder: Embedder | None = None,
        summariser: Summariser | None = None,
    ) -> None:
        self._store = store
        self._embedder = embedder
        self._summariser = summariser

    async def consolidate(
        self,
        tenant_id: int,
        user_id: str,
        session_id: str,
        messages: list[dict[str, Any]],
        turn_start: int = 0,
        turn_end: int = 0,
    ) -> ConsolidateResult:
        if not messages:
            return ConsolidateResult(error="no messages to consolidate")

        result = ConsolidateResult()

        try:
            content = (
                await self._summariser(messages, tenant_id)
                if self._summariser
                else _extract_summary(messages)
            )
        except NothingWorthRememberingError:
            result.skipped = True
            return result
        except Exception as e:
            logger.warning("Consolidator summarise failed: %s", e)
            content = _extract_summary(messages)

        content = (content or "").strip()
        if not content:
            content = _extract_summary(messages).strip()
        if not content:
            return ConsolidateResult(error="summary is empty")

        entities = _extract_entities(content)
        topics = _extract_topics(content)

        ch = compute_hash(tenant_id, user_id, content)
        try:
            existing = await self._store.get_by_hash(tenant_id, user_id, ch)
        except Exception:
            existing = None
        if existing is not None:
            result.summary = existing
            result.deduplicated = True
            return result

        entry = SummaryEntry(
            id=new_summary_id(),
            tenant_id=tenant_id,
            user_id=user_id,
            session_id=session_id,
            content=content,
            topics=topics,
            entities=entities,
            turn_start=turn_start,
            turn_end=turn_end,
            content_hash=ch,
            access_count=0,
            last_accessed_at=None,
        )
        embedding: list[float] | None = None
        if self._embedder:
            try:
                embedding = await self._embedder(entry.embed_text)
            except Exception as e:
                logger.warning("Consolidator embed failed: %s", e)
                embedding = None
        if embedding:
            model_tag = active_embedding_model()
            entry.embedding = embedding
            entry.embedding_model = model_tag
            entry.embedding_dim = len(embedding)
        else:
            model_tag = ""

        if embedding:
            dup_id = await self._find_near_duplicate(
                tenant_id, user_id, embedding, model=model_tag, dim=len(embedding)
            )
            if dup_id:
                result.near_duplicate_of = dup_id

        try:
            created = await self._store.insert(entry, embedding)
            result.summary = created
        except Exception as e:
            logger.error("Consolidator write failed: %s", e)
            result.error = str(e)

        return result

    async def _find_near_duplicate(
        self,
        tenant_id: int,
        user_id: str,
        embedding: list[float],
        *,
        model: str,
        dim: int,
    ) -> str | None:
        try:
            existing = await self._store.list_active(
                tenant_id, user_id, limit=50, with_embedding=True
            )
        except Exception:
            return None
        scorer = CosineScorer(embedding)
        threshold = float(settings.memory_dedup_threshold)
        skipped: list[Any] = []
        dup_id: str | None = None
        for e in existing:
            if not e.embedding:
                continue
            recorded = (getattr(e, "embedding_model", None), getattr(e, "embedding_dim", None))
            if not same_vector_space(*recorded, model=model, dim=dim):
                skipped.append(recorded)
                continue
            if scorer.score(e.embedding) > threshold:
                dup_id = str(e.id)
                break
        report_space_mismatch(skipped, model=model, dim=dim)
        return dup_id




def _extract_summary(messages: list[dict[str, Any]]) -> str:
    parts: list[str] = []
    for msg in messages:
        role = msg.get("role", "user")
        content = msg.get("content", "")
        if isinstance(content, str) and content.strip():
            snippet = content[:200].replace("\n", " ")
            parts.append(f"[{role}]: {snippet}")
    return "\n".join(parts) if parts else "(no content)"


def _extract_entities(text: str) -> dict[str, list[str]]:
    entities: dict[str, list[str]] = {}

    urls = re.findall(r'https?://[^\s<>"\')\]]+', text)
    if urls:
        entities["urls"] = urls

    emails = re.findall(r"[\w.+-]+@[\w-]+\.[\w.-]+", text)
    if emails:
        entities["emails"] = emails

    phones = re.findall(r"(?<!\d)1[3-9]\d{9}(?!\d)", text)
    if phones:
        entities["phones"] = phones

    paths = re.findall(
        r"(?:[/\\][\w./\\-]+\.\w+|[\w./\\-]+\.(?:py|js|ts|go|rs|java|cpp|c|md|yaml|yml|json|toml))",
        text,
    )
    if paths:
        entities["file_paths"] = paths

    dates = re.findall(r"\d{4}[-/]\d{1,2}[-/]\d{1,2}", text)
    if dates:
        entities["dates"] = dates

    amounts = re.findall(r"[¥$￥]\s*[\d,]+(?:\.\d+)?(?:万|亿)?", text)
    if amounts:
        entities["amounts"] = amounts

    ips = re.findall(
        r"\b(?:(?:25[0-5]|2[0-4]\d|[01]?\d\d?)\.){3}(?:25[0-5]|2[0-4]\d|[01]?\d\d?)\b",
        text,
    )
    if ips:
        entities["ip_addresses"] = ips

    code_refs = re.findall(r"\b([A-Z][a-zA-Z0-9_]*)\.([a-z][a-zA-Z0-9_]*)\(", text)
    if code_refs:
        entities["code_refs"] = [f"{c[0]}.{c[1]}()" for c in code_refs]

    return entities


def _extract_topics(text: str) -> list[str]:
    m = re.search(r"topics?\s*[:：]\s*(.+)", text, re.IGNORECASE)
    if m:
        raw = m.group(1).strip()
        parts = [
            p.strip().strip("\"'[]") for p in re.split(r"[,，;；]", raw) if p.strip()
        ]
        if parts:
            return parts[:5]

    words = re.findall(r"[\u4e00-\u9fff]{2,4}|[a-zA-Z]{3,}", text)
    freq = Counter(words)
    return [word for word, count in freq.most_common() if count >= 2][:5]


def new_summary_id() -> str:
    return f"sms_{uuid.uuid4().hex[:20]}"


def compute_hash(tenant_id: int, user_id: str, content: str) -> str:
    raw = f"{tenant_id}:{user_id}:{content}"
    return f"sha256:{hashlib.sha256(raw.encode()).hexdigest()[:40]}"
