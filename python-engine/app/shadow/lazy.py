from __future__ import annotations

import logging
from pathlib import Path

logger = logging.getLogger(__name__)

MODE_FULL = "full"
MODE_LAZY = "lazy"


def is_lazy(meta: dict[str, object] | None) -> bool:
    return str((meta or {}).get("mode") or MODE_FULL) == MODE_LAZY


def materialized(meta: dict[str, object] | None) -> bool:
    return not is_lazy(meta)


def real_of(meta: dict[str, object] | None) -> Path | None:
    raw = str((meta or {}).get("real_root") or "").strip()
    if not raw:
        return None
    return Path(raw)


def fallback_for(meta: dict[str, object] | None) -> Path | None:
    if not is_lazy(meta):
        return None
    return real_of(meta)


def shell_denial() -> str | None:
    from app.shadow import manager
    from app.tools.context import get_tool_context

    raw_root = get_tool_context("shadow_root")
    if not raw_root or not str(raw_root).strip():
        return None
    project_id = str(get_tool_context("project_id") or "").strip()
    if not project_id:
        return None
    meta = manager.load_meta(project_id)
    if not meta or not is_lazy(meta):
        return None
    return (
        "shadow_lazy_shell: 这个影子是懒拷贝模式（文件按需读取，未物化到磁盘），"
        "外部命令会把未物化的文件当成不存在，跑构建/测试会得到假失败。"
        "请先在影子工具栏点「物化全部文件」（6–9 s），或改用文件工具读写。"
    )

