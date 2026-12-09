from __future__ import annotations

import logging
from typing import Any

from fastapi import APIRouter, Depends

from app.api.deps import require_internal_token
from app.db import REQUIRED_TABLES, get_pool

logger = logging.getLogger(__name__)

router = APIRouter(tags=["internal"])


@router.get(
    "/internal/diagnostics/tables",
    dependencies=[Depends(require_internal_token)],
)
async def diagnostics_tables() -> dict[str, Any]:
    required = list(REQUIRED_TABLES)
    try:
        pool = get_pool()
        rows = await pool.fetch(
            """
            SELECT table_name
              FROM information_schema.tables
             WHERE table_schema = 'public'
            """
        )
        existing = {str(row["table_name"]) for row in rows}
    except Exception as exc:  # noqa: BLE001 - 数据库不可达属于"无法判定"，不是 500
        logger.warning("diagnostics: read information_schema failed: %s", exc)
        return {
            "checked": False,
            "required_count": len(required),
            "present": [],
            "missing": [],
            "missing_count": 0,
            "detail": f"无法读取 information_schema: {exc}",
        }

    missing = [t for t in required if t not in existing]
    return {
        "checked": True,
        "required_count": len(required),
        "present_count": len(required) - len(missing),
        "missing": missing,
        "missing_count": len(missing),
        "detail": "" if not missing else "缺少必需表，请执行 alembic upgrade head",
    }


@router.get(
    "/internal/diagnostics/extensions",
    dependencies=[Depends(require_internal_token)],
)
async def diagnostics_extensions() -> dict[str, Any]:
    from app.plugins import descriptor
    from app.plugins.extension_registry import all_descriptors

    detail = ""
    try:
        descriptors = [d.to_dict() for d in all_descriptors()]
    except Exception as exc:  # noqa: BLE001 - 诊断端点不因单侧异常整体失败
        logger.warning("diagnostics: read extension descriptors failed: %s", exc)
        descriptors = []
        detail = f"读取扩展描述失败: {exc}"

    by_source: dict[str, int] = {}
    for item in descriptors:
        source = str(item.get("source") or "")
        by_source[source] = by_source.get(source, 0) + 1

    return {
        "extensions": descriptors,
        "count": len(descriptors),
        "by_source": by_source,
        "known_provides": sorted(descriptor.KNOWN_PROVIDES),
        "executable_provides": sorted(descriptor.EXECUTABLE_PROVIDES),
        "detail": detail,
    }
