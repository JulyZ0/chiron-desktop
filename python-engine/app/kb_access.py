from __future__ import annotations

from typing import Any

from app.config import DEFAULT_TENANT_ID


def kb_visibility_tenant(kb_row: Any) -> int:
    if "tenant_id" not in kb_row.keys():
        return 0
    from app.tools.context import to_tenant_int

    return to_tenant_int(kb_row["tenant_id"])


def kb_storage_tenant(kb_row: Any) -> int:
    return kb_visibility_tenant(kb_row) or DEFAULT_TENANT_ID


def kb_access_allowed(kb_row: Any, user_id: str, tenant_id: int = 0) -> bool:
    if str(kb_row["user_id"] or "") == user_id:
        return True
    visibility = str(kb_row["visibility"] or "")
    if visibility == "public":
        return True
    return (
        visibility == "tenant"
        and kb_visibility_tenant(kb_row) == (tenant_id or DEFAULT_TENANT_ID)
    )
