from __future__ import annotations

import logging
from pathlib import Path

logger = logging.getLogger(__name__)


def _active_meta() -> dict[str, object] | None:
    try:
        from app.tools.context import get_tool_context
    except Exception:  # noqa: BLE001
        return None
    raw_root = get_tool_context("shadow_root")
    if not raw_root or not str(raw_root).strip():
        return None
    from app.shadow import lazy as lazy_mod
    from app.shadow import manager

    project_id = str(get_tool_context("project_id") or "").strip()
    if not project_id:
        return None
    meta = manager.load_meta(project_id)
    if not meta or not lazy_mod.is_lazy(meta):
        return None
    return meta


def read_roots(worktree_root: Path) -> tuple[Path, Path | None]:
    meta = _active_meta()
    if not meta:
        return worktree_root, None
    raw = str(meta.get("real_root") or "").strip()
    if not raw:
        return worktree_root, None
    real = Path(raw)
    if not real.is_dir():
        return worktree_root, None
    return worktree_root, real


def resolve_read(path: Path, *, worktree_root: Path, fallback: Path | None) -> Path:
    if fallback is None:
        return path
    try:
        if path.exists():
            return path
        rel = path.resolve().relative_to(worktree_root.resolve())
    except (OSError, ValueError):
        return path
    candidate = fallback / rel
    if candidate.exists():
        return candidate
    return path


def resolve_list_roots(worktree_root: Path) -> list[Path]:
    _base, fallback = read_roots(worktree_root)
    return [worktree_root] if fallback is None else [worktree_root, fallback]
