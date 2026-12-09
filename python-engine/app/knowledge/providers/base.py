from __future__ import annotations

from collections.abc import Iterable
from dataclasses import dataclass, field
from typing import Any, Protocol, runtime_checkable

PROVIDER_SELFHOSTED = "selfhosted"
PROVIDER_CLOUD = "cloud"
KNOWN_PROVIDERS: tuple[str, ...] = (PROVIDER_SELFHOSTED, PROVIDER_CLOUD)

STATUS_DISABLED = "disabled"
STATUS_READY = "ready"
STATUS_ERROR = "error"


def is_known_provider(name: str) -> bool:
    return name in KNOWN_PROVIDERS


def doc_prefix(doc_id: str) -> str:
    return (doc_id or "").replace("-", "")


def citation_doc_id(doc_name: str) -> str:
    head, sep, _ = (doc_name or "").strip().partition("-")
    return head if sep else ""


def citation_in_scope(doc_name: str, doc_ids: Iterable[str]) -> bool:
    parsed = citation_doc_id(doc_name)
    if not parsed:
        return True
    return parsed in {doc_prefix(d) for d in doc_ids if d}


def citation_doc_key(doc_name: str, doc_ids: Iterable[str]) -> str:
    parsed = citation_doc_id(doc_name)
    if not parsed:
        return ""
    for doc_id in doc_ids:
        if doc_id and doc_prefix(doc_id) == parsed:
            return str(doc_id)
    return ""


@dataclass(frozen=True)
class ProviderContext:

    kb_id: str
    tenant_id: int
    user_id: str
    index_ref: str = ""
    config: dict[str, Any] = field(default_factory=dict)
    doc_ids: tuple[str, ...] = ()


@dataclass(frozen=True)
class HealthResult:
    ok: bool
    status: str
    detail: str = ""


@dataclass(frozen=True)
class SubmitResult:
    doc_id: str
    page_count: int = 0


@dataclass(frozen=True)
class Citation:

    doc_name: str = ""
    page: int | None = None
    block_id: str = ""
    snippet: str = ""
    doc_id: str = ""
    kb_id: str = ""


@dataclass(frozen=True)
class AnswerResult:

    answer: str
    citations: list[Citation] = field(default_factory=list)


@runtime_checkable
class KnowledgeProvider(Protocol):

    name: str

    def health(self) -> HealthResult:
        ...

    def supports(self, filename: str) -> bool:
        ...

    async def prepare_index(self, ctx: ProviderContext) -> str:
        ...

    async def submit_document(
        self, ctx: ProviderContext, *, doc_id: str, filename: str, data: bytes, file_type: str
    ) -> SubmitResult:
        ...

    async def delete_document(self, ctx: ProviderContext, *, pageindex_doc_id: str) -> None:
        ...

    async def answer(self, ctx: ProviderContext, *, question: str) -> AnswerResult:
        ...

    def agent_tools(self, ctx: ProviderContext) -> list[Any]:
        ...

    def agent_instructions(self, ctx: ProviderContext) -> str:
        ...
