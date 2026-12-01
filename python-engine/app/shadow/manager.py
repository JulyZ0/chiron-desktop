"""影子工作区生命周期：创建、状态、应用、丢弃、重建。

一个项目一份影子（``shadows/{project_id}``），跨会话复用。并发由项目级
``asyncio.Lock`` 串行化：同一时刻只允许一个 Agent 回合/一次 apply 操作。
"""

from __future__ import annotations

import asyncio
import json
import logging
import os
import time
from pathlib import Path
from typing import Any

from app.isolation_policy import CredentialPolicy, is_secret_path
from app.shadow import manifest as mf
from app.shadow import worktree as wt
from app.shadow.apply import apply_changes
from app.shadow.paths import (
    project_shadow_dir,
    shadow_manifest_path,
    shadow_meta_path,
    shadow_worktree,
)

logger = logging.getLogger(__name__)

_locks: dict[str, asyncio.Lock] = {}
#: 正在使用影子的回合计数。apply/discard/rebuild 必须等所有回合退出，
#: 否则会删掉 Agent 正在写的目录。进程内即可：桌面端单引擎进程。
_active_turns: dict[str, int] = {}


def mark_turn_active(project_id: str) -> None:
    if not project_id:
        return
    _active_turns[project_id] = _active_turns.get(project_id, 0) + 1


def mark_turn_inactive(project_id: str) -> None:
    if not project_id:
        return
    remaining = _active_turns.get(project_id, 0) - 1
    if remaining > 0:
        _active_turns[project_id] = remaining
    else:
        _active_turns.pop(project_id, None)


def turn_active(project_id: str) -> bool:
    return _active_turns.get(project_id, 0) > 0


def _lock(project_id: str) -> asyncio.Lock:
    key = project_id or "default"
    lock = _locks.get(key)
    if lock is None:
        lock = asyncio.Lock()
        _locks[key] = lock
    return lock


def _norm_root(value: str | Path) -> str:
    try:
        return os.path.normcase(str(Path(value).resolve()))
    except OSError:
        return os.path.normcase(str(value))


def load_meta(project_id: str) -> dict[str, Any] | None:
    path = shadow_meta_path(project_id)
    try:
        raw = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None
    return raw if isinstance(raw, dict) else None


def _save_meta(project_id: str, meta: dict[str, Any]) -> None:
    path = shadow_meta_path(project_id)
    path.parent.mkdir(parents=True, exist_ok=True)
    raw = dict(meta)
    raw["updated_at"] = time.time()
    tmp = path.with_suffix(".json.tmp")
    tmp.write_text(json.dumps(raw, ensure_ascii=False, indent=2), encoding="utf-8")
    os.replace(tmp, path)


def _worktree_of(project_id: str, meta: dict[str, Any] | None = None) -> Path:
    raw = (meta or {}).get("worktree") if isinstance(meta, dict) else ""
    if raw:
        return Path(str(raw))
    return shadow_worktree(project_id)


def _tracked(real_root: Path) -> list[str]:
    try:
        return wt.tracked_paths(real_root)
    except Exception:  # noqa: BLE001 — 仓库暂不可读时清单按空 tracked 扫描
        return []


async def _reset_runtime_handles() -> None:
    """apply/discard/rebuild 前停掉持有旧影子 cwd 的 shell 与 LSP。"""
    try:
        from app.tools.terminal import _terminal

        await _terminal.close_all()
    except Exception as exc:  # noqa: BLE001
        logger.warning("shadow reset: persistent shell close failed: %s", exc)
    try:
        from app.tools.lsp.tools import manager as lsp_manager

        await lsp_manager().unload_all()
    except Exception as exc:  # noqa: BLE001
        logger.warning("shadow reset: LSP unload failed: %s", exc)


def _conflicts(real_root: Path, base: mf.Manifest, changes: list[mf.Change]) -> list[str]:
    conflicts: list[str] = []
    for change in changes:
        if change.sensitive:
            continue
        target = real_root / change.path
        try:
            real_hash = mf._sha256(target) if target.is_file() else None
        except OSError:
            real_hash = None
        old = base.files.get(change.path)
        if change.kind == "added":
            if target.exists():
                conflicts.append(change.path)
        elif change.kind == "modified" and old is not None:
            if real_hash != old.sha256:
                conflicts.append(change.path)
        elif change.kind == "deleted" and old is not None:
            if target.exists() and real_hash != old.sha256:
                conflicts.append(change.path)
    return conflicts


async def status(real_root: Path, project_id: str) -> dict[str, Any]:
    real_root = Path(real_root)
    meta = load_meta(project_id)
    if not meta:
        return {
            "state": "missing",
            "project_id": project_id,
            "real_root": str(real_root),
            "shadow_root": str(shadow_worktree(project_id)),
            "changes": {"modified": 0, "added": 0, "deleted": 0, "sensitive": 0},
            "change_list": [],
            "conflicts": [],
        }
    worktree = _worktree_of(project_id, meta)
    if not worktree.is_dir():
        return {
            "state": "missing",
            "project_id": project_id,
            "real_root": str(real_root),
            "shadow_root": str(worktree),
            "changes": {"modified": 0, "added": 0, "deleted": 0, "sensitive": 0},
            "change_list": [],
            "conflicts": [],
        }
    base = mf.load_manifest(shadow_manifest_path(project_id))
    tracked = _tracked(real_root)
    current = mf.scan(worktree, tracked)
    changes = mf.diff(base, current)
    conflicts = _conflicts(real_root, base, changes)
    counts = {
        "modified": sum(1 for item in changes if item.kind == "modified"),
        "added": sum(1 for item in changes if item.kind == "added"),
        "deleted": sum(1 for item in changes if item.kind == "deleted"),
        "sensitive": sum(1 for item in changes if item.sensitive),
    }
    return {
        "state": "dirty" if changes else "ready",
        "project_id": project_id,
        "real_root": str(real_root),
        "shadow_root": str(worktree),
        "strategy": meta.get("strategy", "git-worktree"),
        "base_commit": meta.get("base_commit", ""),
        "base_head": meta.get("base_head", ""),
        "base_branch": meta.get("base_branch", ""),
        "credential_policy": meta.get("credential_policy", "standard"),
        "created_at": meta.get("created_at", 0),
        "changes": counts,
        "change_list": [
            {
                "path": item.path,
                "kind": item.kind,
                "tracked": item.tracked,
                "sensitive": item.sensitive,
                "size": item.size,
            }
            for item in changes
        ],
        "conflicts": conflicts,
        "busy": _lock(project_id).locked() or turn_active(project_id),
    }


def _reconcile_credentials_locked(
    project_id: str,
    real_root: Path,
    worktree: Path,
    meta: dict[str, Any],
    credential_policy: CredentialPolicy,
) -> None:
    current = str(meta.get("credential_policy") or "standard")
    if current == credential_policy.value:
        return
    wt.refresh_secret_files(
        real_root,
        worktree,
        credential_policy=credential_policy,
        tracked=_tracked(real_root),
    )
    base = mf.load_manifest(shadow_manifest_path(project_id))
    scanned = mf.scan(worktree, _tracked(real_root))
    # 密钥文件的“基线”跟着当前策略走：切换策略本身不应被当成 Agent 改动。
    for rel in list(base.files) + list(scanned.files):
        if is_secret_path(rel):
            entry = scanned.files.get(rel)
            if entry is None:
                base.files.pop(rel, None)
            else:
                base.files[rel] = entry
    mf.save_manifest(shadow_manifest_path(project_id), base)
    meta["credential_policy"] = credential_policy.value
    _save_meta(project_id, meta)


def _create_locked(
    real_root: Path,
    project_id: str,
    credential_policy: CredentialPolicy,
) -> Path:
    shadow_dir = project_shadow_dir(project_id)
    worktree = shadow_worktree(project_id)
    if shadow_dir.exists():
        # 残留目录（meta 缺失/损坏）可以安全删除；它不是用户数据。
        wt.remove_worktree(real_root, worktree)
        try:
            import shutil

            shutil.rmtree(shadow_dir, ignore_errors=True)
        except OSError:
            pass
    info = wt.create_worktree(
        real_root,
        worktree,
        project_id,
        credential_policy=credential_policy,
    )
    meta = {
        "version": 1,
        "project_id": project_id,
        "state": "ready",
        "created_at": time.time(),
        **info,
    }
    _save_meta(project_id, meta)
    return worktree


async def ensure_shadow(
    real_root: Path,
    project_id: str,
    *,
    credential_policy: CredentialPolicy = CredentialPolicy.STANDARD,
) -> Path:
    """确保影子存在并返回 worktree；失败抛 ShadowError（调用方 fail-closed）。"""
    if not project_id:
        raise wt.ShadowError("shadow mode requires a project id")
    real_root = Path(real_root).resolve()
    async with _lock(project_id):
        meta = load_meta(project_id)
        worktree = _worktree_of(project_id, meta)
        if meta and worktree.is_dir():
            if _norm_root(str(meta.get("real_root") or "")) != _norm_root(real_root):
                raise wt.ShadowError(
                    "shadow belongs to a different project root; discard or rebuild it first"
                )
            _reconcile_credentials_locked(
                project_id, real_root, worktree, meta, credential_policy
            )
            return worktree
        return await asyncio.to_thread(
            _create_locked, real_root, project_id, credential_policy
        )


async def apply_shadow(
    real_root: Path,
    project_id: str,
    *,
    credential_policy: CredentialPolicy = CredentialPolicy.STANDARD,
    allow_delete: bool = False,
    only_paths: list[str] | None = None,
) -> dict[str, Any]:
    real_root = Path(real_root).resolve()
    async with _lock(project_id):
        meta = load_meta(project_id)
        worktree = _worktree_of(project_id, meta)
        if not meta or not worktree.is_dir():
            return {"ok": False, "error": "shadow_not_ready", "state": "missing"}
        if turn_active(project_id):
            return {"ok": False, "error": "shadow_busy"}
        if _norm_root(str(meta.get("real_root") or "")) != _norm_root(real_root):
            return {"ok": False, "error": "shadow_root_mismatch"}
        # 安全不变量：影子创建时若是 isolated，apply 必须继续按 isolated 跳过密钥路径。
        # 否则调用方传 standard 就会把 `[redacted]` 占位写回真实 `.env`。
        meta_policy = str(meta.get("credential_policy") or "standard")
        if meta_policy == CredentialPolicy.ISOLATED.value:
            credential_policy = CredentialPolicy.ISOLATED
        await _reset_runtime_handles()
        base = mf.load_manifest(shadow_manifest_path(project_id))
        result = await asyncio.to_thread(
            apply_changes,
            real_root=real_root,
            worktree=worktree,
            project_id=project_id,
            base=base,
            credential_policy=credential_policy,
            allow_delete=allow_delete,
            only_paths=only_paths,
        )
        meta["state"] = "ready" if not result.conflicts and not result.errors else "dirty"
        _save_meta(project_id, meta)
        payload = result.as_dict()
        payload["ok"] = not result.errors and not result.conflicts
        return payload


async def discard_shadow(real_root: Path, project_id: str) -> dict[str, Any]:
    real_root = Path(real_root).resolve()
    async with _lock(project_id):
        if turn_active(project_id):
            return {"ok": False, "error": "shadow_busy", "discarded": False}
        await _reset_runtime_handles()
        meta = load_meta(project_id)
        worktree = _worktree_of(project_id, meta)
        real = Path(str(meta.get("real_root") or real_root)) if meta else real_root
        await asyncio.to_thread(wt.remove_worktree, real, worktree)
        shadow_dir = project_shadow_dir(project_id)
        try:
            import shutil

            shutil.rmtree(shadow_dir, ignore_errors=True)
        except OSError:
            pass
        return {"ok": True, "discarded": True, "project_id": project_id}


async def rebuild_shadow(
    real_root: Path,
    project_id: str,
    *,
    credential_policy: CredentialPolicy = CredentialPolicy.STANDARD,
) -> Path:
    real_root = Path(real_root).resolve()
    async with _lock(project_id):
        if turn_active(project_id):
            raise wt.ShadowError("shadow is busy: a turn is still running")
        await _reset_runtime_handles()
        meta = load_meta(project_id)
        worktree = _worktree_of(project_id, meta)
        await asyncio.to_thread(wt.remove_worktree, real_root, worktree)
        shadow_dir = project_shadow_dir(project_id)
        try:
            import shutil

            shutil.rmtree(shadow_dir, ignore_errors=True)
        except OSError:
            pass
        return await asyncio.to_thread(
            _create_locked, real_root, project_id, credential_policy
        )


async def active_root(real_root: Path, project_id: str, *, workspace_mode: str) -> str:
    """返回工具实际应该使用的根：shadow 就绪时是 worktree，否则真实项目根。"""
    if (workspace_mode or "").strip().lower() != "shadow":
        return str(real_root)
    meta = load_meta(project_id)
    worktree = _worktree_of(project_id, meta)
    if meta and worktree.is_dir():
        return str(worktree)
    return str(real_root)


def diff_file(real_root: Path, project_id: str, rel: str) -> dict[str, Any]:
    """返回单个文件的 unified diff（基于 base commit / 空文件）。"""
    import difflib

    meta = load_meta(project_id)
    worktree = _worktree_of(project_id, meta)
    if not meta or not worktree.is_dir():
        return {"error": "shadow_not_ready"}
    normalized = rel.replace("\\", "/").strip("/")
    if not normalized or normalized.startswith("../"):
        return {"error": "unsafe path"}
    current_path = worktree / normalized
    base_text = ""
    base_commit = str(meta.get("base_commit") or "")
    if base_commit:
        try:
            proc = wt._git(  # noqa: SLF001 — 同包内部复用受控 git 调用
                worktree,
                "show",
                f"{base_commit}:{normalized}",
                check=False,
            )
            if proc.returncode == 0:
                base_text = proc.stdout.decode("utf-8", errors="replace")
        except Exception:  # noqa: BLE001
            base_text = ""
    try:
        current_bytes = current_path.read_bytes() if current_path.is_file() else b""
    except OSError as exc:
        return {"error": str(exc)}
    if b"\0" in current_bytes or b"\0" in base_text.encode("utf-8", errors="replace"):
        return {"path": normalized, "binary": True, "diff": ""}
    current_text = current_bytes.decode("utf-8", errors="replace")
    diff = "".join(
        difflib.unified_diff(
            base_text.splitlines(keepends=True),
            current_text.splitlines(keepends=True),
            fromfile=f"a/{normalized}",
            tofile=f"b/{normalized}",
        )
    )
    return {
        "path": normalized,
        "binary": False,
        "diff": diff,
        "sensitive": is_secret_path(normalized),
    }
