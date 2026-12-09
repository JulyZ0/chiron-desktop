from __future__ import annotations

from typing import Any

from app.knowledge.status import (
    STATUS_DISABLED,
    STATUS_ERROR,
    STATUS_INDEXING,
    STATUS_READY,
)

DOC_PENDING = "pending"
DOC_INDEXING = "indexing"
DOC_READY = "ready"
DOC_ERROR = "error"

_KB_STATUSES: frozenset[str] = frozenset(
    {STATUS_DISABLED, STATUS_INDEXING, STATUS_READY, STATUS_ERROR}
)

_DOC_STATUSES: tuple[str, ...] = (DOC_PENDING, DOC_INDEXING, DOC_READY, DOC_ERROR)


def _doc_item(row: Any) -> dict[str, Any]:
    data = dict(row)
    status = str(data.get("status") or "").strip().lower() or DOC_PENDING
    if status not in _DOC_STATUSES:
        status = DOC_PENDING
    page_count = data.get("page_count")
    return {
        "id": str(data.get("id") or ""),
        "name": str(data.get("name") or ""),
        "status": status,
        "page_count": page_count if isinstance(page_count, int) else 0,
        "error_message": str(data.get("error_message") or ""),
        "file_size_bytes": data.get("file_size_bytes") or 0,
    }


def aggregate(
    *,
    kb_id: str,
    kb_status: str | None = None,
    kb_error: str | None = None,
    documents: list[Any] | None = None,
) -> dict[str, Any]:
    docs = [_doc_item(row) for row in (documents or [])]
    total = len(docs)
    counts = {name: 0 for name in _DOC_STATUSES}
    for doc in docs:
        counts[doc["status"]] += 1

    done = counts[DOC_READY] + counts[DOC_ERROR]
    percent = round(done * 100 / total) if total else 0

    failed_docs = [d for d in docs if d["status"] == DOC_ERROR]
    error_message = str(kb_error or "").strip()
    if not error_message and failed_docs:
        error_message = "; ".join(
            f"{d['name']}: {d['error_message']}" if d["error_message"] else d["name"]
            for d in failed_docs[:3]
        )

    kb_indexing = str(kb_status or "") == STATUS_INDEXING
    if counts[DOC_INDEXING] or (kb_indexing and counts[DOC_PENDING]):
        status = STATUS_INDEXING
    elif counts[DOC_ERROR]:
        status = STATUS_ERROR
    elif total and counts[DOC_READY] == total:
        status = STATUS_READY
    else:
        raw = str(kb_status or STATUS_DISABLED).strip().lower()
        status = raw if raw in _KB_STATUSES else STATUS_ERROR

    return {
        "kb_id": kb_id,
        "status": status,
        "percent": percent,
        "active": status == STATUS_INDEXING,
        "total": total,
        "indexed": counts[DOC_READY],
        "failed": counts[DOC_ERROR],
        "pending": counts[DOC_PENDING],
        "indexing": counts[DOC_INDEXING],
        "error_message": error_message,
        "documents": docs,
        "failed_documents": failed_docs,
    }
