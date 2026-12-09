from __future__ import annotations

import asyncio
import json
import logging
import os
import shutil
import subprocess
import time
from pathlib import Path
from typing import Any

from app.isolation_policy import CredentialPolicy, is_secret_path
from app.shadow import lazy, paths
from app.shadow import manifest as mf
from app.shadow import worktree as wt
from app.shadow.apply import apply_changes
from app.shadow.paths import (
    project_shadow_dir,
    shadow_manifest_path,
    shadow_meta_path,
    shadow_root,
    shadow_worktree,
)

logger = logging.getLogger(__name__)

_locks: dict[str, asyncio.Lock] = {}
_active_turns: dict[str, int] = {}
_turn_owner: dict[str, str] = {}


def claim_turn(project_id: str, session_id: str) -> str | None:
    if not project_id:
        return None
    owner = _turn_owner.get(project_id)
    if owner and session_id and owner != session_id:
        return (
            "shadow_busy: this project's shadow workspace is in use by another session "
            f"({owner}). 影子同一时刻只允许一个会话写入 —— 请等那一轮结束，"
            "或在该会话里 apply/discard 之后再试"
        )
    _turn_owner[project_id] = session_id or owner or ""
    if session_id:
        meta = load_meta(project_id)
        if meta and meta.get("last_session") != session_id:
            meta["last_session"] = session_id
            _save_meta(project_id, meta)
    mark_turn_active(project_id)
    return None


def release_turn(project_id: str, session_id: str) -> None:
    if not project_id:
        return
    owner = _turn_owner.get(project_id)
    if owner is None:
        return
    if session_id and owner and owner != session_id:
        return
    _turn_owner.pop(project_id, None)
    mark_turn_inactive(project_id)


def shadow_unsupported_reason() -> str:
    try:
        from app.config import settings

        replica = bool(getattr(settings, "engine_replica", False))
    except Exception:  # noqa: BLE001 — 配置读不到时不额外拦
        replica = False
    if replica:
        return (
            "shadow mode is not available on a pooled engine replica "
            "(ENGINE_REPLICA=true): replicas may not share SANDBOX_ROOT, so the same "
            "project's shadow can be invisible to another replica. "
            "请把工作区模式切回 none"
        )
    return ""


def turn_owner(project_id: str) -> str:
    return _turn_owner.get(project_id, "")


def mark_stale(project_id: str, reason: str, paths: list[str] | None = None) -> bool:
    meta = load_meta(project_id)
    if not meta:
        return False
    meta["stale"] = {
        "reason": reason,
        "at": time.time(),
        "paths": [str(item) for item in (paths or [])][:50],
    }
    _save_meta(project_id, meta)
    logger.info("shadow marked stale project=%s reason=%s", project_id, reason)
    return True


def clear_stale(project_id: str) -> None:
    meta = load_meta(project_id)
    if meta and meta.pop("stale", None) is not None:
        _save_meta(project_id, meta)


def materialize_all(real_root: Path, project_id: str) -> dict[str, Any]:
    meta = load_meta(project_id)
    if not meta:
        return {"ok": False, "error": "shadow_not_ready"}
    if not lazy.is_lazy(meta):
        return {"ok": True, "materialized": 0, "mode": lazy.MODE_FULL, "already_full": True}
    worktree = _worktree_of(project_id, meta)
    if not worktree.is_dir():
        return {"ok": False, "error": "shadow_not_ready"}
    if turn_active(project_id):
        return {"ok": False, "error": "shadow_busy"}
    entries: dict[str, mf.FileEntry] = {}
    base = mf.load_manifest(shadow_manifest_path(project_id))
    entries.update(base.files)
    copied, skipped = wt._copy_tracked(
        Path(real_root),
        worktree,
        credential_policy=CredentialPolicy(str(meta.get("credential_policy") or "standard")),
        entries=entries,
    )
    entries = {rel: entry for rel, entry in entries.items() if (worktree / rel).is_file()}
    mf.save_manifest(shadow_manifest_path(project_id), mf.Manifest(files=entries))
    meta["mode"] = lazy.MODE_FULL
    meta["materialized_at"] = time.time()
    _save_meta(project_id, meta)
    return {
        "ok": True,
        "materialized": copied,
        "skipped": skipped,
        "mode": lazy.MODE_FULL,
    }



_last_sweep: float = 0.0
_SWEEP_INTERVAL_SECONDS = 3600.0

MAX_DIFF_BYTES = 2 * 1024 * 1024


def _settings_int(name: str, fallback: int) -> int:
    try:
        from app.config import settings

        value = getattr(settings, name, fallback)
        return int(value)
    except Exception:  # noqa: BLE001 — 配置读不到时用默认值，不让配额组件阻断创建
        return fallback


def quota_bytes() -> int:
    return max(0, _settings_int("shadow_quota_mb", 5120)) * 1024 * 1024


def global_quota_bytes() -> int:
    return max(0, _settings_int("shadow_global_quota_mb", 20480)) * 1024 * 1024


def ttl_seconds() -> float:
    return max(0, _settings_int("shadow_ttl_days", 14)) * 86400.0


def dir_bytes(path: Path) -> int:
    total = 0
    for dirpath, dirnames, filenames in os.walk(path):
        dirnames[:] = [name for name in dirnames if name not in {".git"}]
        for name in filenames:
            try:
                total += (Path(dirpath) / name).lstat().st_size
            except OSError:
                continue
    return total


def estimate_breakdown(
    real_root: Path, *, tracked_content: bool = True
) -> tuple[int, int]:
    total = 0
    excluded = 0
    if tracked_content:
        try:
            proc = wt._git(real_root, "ls-tree", "-r", "-l", "HEAD", check=False)  # noqa: SLF001
            if proc.returncode == 0:
                for line in proc.stdout.decode("utf-8", errors="replace").splitlines():
                    parts = line.split("\t", 1)
                    if len(parts) != 2:
                        continue
                    fields = parts[0].split()
                    if len(fields) >= 4 and fields[3].isdigit():
                        size = int(fields[3])
                        if wt.oversize_reason(parts[1], size, tracked=True) is not None:
                            excluded += size
                            continue
                        total += size
        except Exception as exc:  # noqa: BLE001 — 预估失败不阻断创建（退化成"只查剩余空间"）
            logger.warning("shadow estimate failed: %s", exc)
    try:
        for rel in wt.untracked_paths(real_root):
            if mf.is_noise(rel):
                continue
            try:
                size = (real_root / rel).stat().st_size
            except OSError:
                continue
            if wt.oversize_reason(rel, size) is not None:
                excluded += size
                continue
            total += size
    except Exception:  # noqa: BLE001
        pass
    return total, excluded


def estimate_bytes(real_root: Path, *, tracked_content: bool = True) -> int:
    return estimate_breakdown(real_root, tracked_content=tracked_content)[0]


def check_create_space(
    real_root: Path, project_id: str, *, lazy: bool | None = None
) -> str | None:
    if lazy is None:
        lazy = lazy_enabled()
    estimate, excluded = estimate_breakdown(real_root, tracked_content=not lazy)
    quota = quota_bytes()
    if quota and estimate > quota:
        extra = (
            f" ({excluded / 1024 / 1024:.0f} MB more was excluded: individual files over "
            f"the copy limit are skipped, not copied)"
            if excluded
            else ""
        )
        return (
            f"shadow quota exceeded: this project needs about "
            f"{estimate / 1024 / 1024:.0f} MB but the per-project quota is "
            f"{quota / 1024 / 1024:.0f} MB (see settings.shadow_quota_mb){extra}"
        )

    sweep_shadows()
    used = sum(dir_bytes(project_shadow_dir(pid)) for pid in _known_projects() if pid != project_id)
    global_quota = global_quota_bytes()
    if global_quota and used + estimate > global_quota:
        return (
            f"shadow global quota exceeded: shadows already use "
            f"{used / 1024 / 1024:.0f} MB of {global_quota / 1024 / 1024:.0f} MB "
            f"(settings.shadow_global_quota_mb). 清理旧项目影子后再试"
        )

    try:
        free = shutil.disk_usage(shadow_root()).free
    except OSError:
        return None
    need = 2 * estimate + _settings_int("shadow_min_free_mb", 2048) * 1024 * 1024
    if free < need:
        return (
            f"not enough disk space for a shadow: need about "
            f"{need / 1024 / 1024:.0f} MB free, only {free / 1024 / 1024:.0f} MB available "
            f"on the shadow volume ({shadow_root()})"
        )
    return None


def _known_projects() -> list[str]:
    root = shadow_root()
    try:
        return [item.name for item in root.iterdir() if item.is_dir()]
    except OSError:
        return []


def sweep_shadows(now: float | None = None) -> dict[str, Any]:
    global _last_sweep
    current = time.time() if now is None else now
    _last_sweep = current
    ttl = ttl_seconds()
    removed: list[dict[str, Any]] = []
    freed = 0
    for pid in _known_projects():
        meta = load_meta(pid)
        if not meta:
            continue
        state = str(meta.get("state") or "")
        if state == "creating" or turn_active(pid):
            continue
        updated = float(meta.get("updated_at") or meta.get("created_at") or 0)
        if ttl and current - updated > ttl:
            size = dir_bytes(project_shadow_dir(pid))
            worktree = _worktree_of(pid, meta)
            real = Path(str(meta.get("real_root") or ""))
            try:
                wt.remove_worktree(real if real.is_dir() else None, worktree)
            except Exception as exc:  # noqa: BLE001 — 清理失败不该让 GC 中断其余项
                logger.warning("shadow gc remove failed %s: %s", pid, exc)
                continue
            shutil.rmtree(project_shadow_dir(pid), ignore_errors=True)
            removed.append({"project_id": pid, "reason": "ttl", "bytes": size})
            freed += size
    return {"removed": removed, "freed_bytes": freed, "at": current}


def maybe_sweep() -> None:
    if time.time() - _last_sweep < _SWEEP_INTERVAL_SECONDS:
        return
    try:
        sweep_shadows()
    except Exception as exc:  # noqa: BLE001 — GC 失败不影响创建
        logger.warning("shadow sweep failed: %s", exc)


def usage(project_id: str) -> dict[str, Any]:
    meta = load_meta(project_id)
    size = dir_bytes(project_shadow_dir(project_id)) if meta else 0
    quota = quota_bytes()
    return {
        "size_bytes": size,
        "quota_bytes": quota,
        "over_quota": bool(quota) and size > quota,
    }


def list_shadows() -> dict[str, Any]:
    items: list[dict[str, Any]] = []
    root = shadow_root()
    for pid in _known_projects():
        meta = load_meta(pid)
        if not meta:
            continue
        worktree = _worktree_of(pid, meta)
        updated = float(meta.get("updated_at") or meta.get("created_at") or 0)
        change_count = 0
        try:
            base = mf.load_manifest(shadow_manifest_path(pid))
            tracked = _tracked(Path(str(meta.get("real_root") or "")))
            if tracked is None:
                change_count = -1
            else:
                current = mf.scan(
                    worktree,
                    tracked,
                    previous=base,
                    fallback_root=lazy.fallback_for(meta),
                    lazy=lazy.is_lazy(meta),
                )
                change_count = len(mf.diff(base, current))
        except Exception:  # noqa: BLE001 — 单个影子读失败不影响列表
            change_count = -1
        items.append(
            {
                "project_id": pid,
                "real_root": str(meta.get("real_root") or ""),
                "worktree": str(worktree),
                "state": str(meta.get("state") or ""),
                "created_at": float(meta.get("created_at") or 0),
                "updated_at": updated,
                "size_bytes": dir_bytes(project_shadow_dir(pid)),
                "changes": change_count,
                "busy": turn_active(pid),
                "volume": meta.get("volume") or {},
            }
        )
    items.sort(key=lambda item: item["updated_at"])
    return {
        "root": str(root),
        "volume": _volume_payload(Path(items[0]["real_root"]) if items else root),
        "quota_bytes": quota_bytes(),
        "global_quota_bytes": global_quota_bytes(),
        "ttl_seconds": ttl_seconds(),
        "total_bytes": sum(int(item["size_bytes"]) for item in items),
        "items": items,
    }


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


def _tracked(real_root: Path) -> list[str] | None:
    try:
        return wt.tracked_paths(real_root)
    except Exception as exc:  # noqa: BLE001 — 交给调用方决定（status 报错、创建 fail-closed）
        logger.warning("shadow: cannot read tracked paths for %s: %s", real_root, exc)
        return None


def lazy_enabled() -> bool:
    return (os.environ.get("CHIRON_SHADOW_LAZY") or "").strip().lower() in {"1", "true", "yes"}


async def _reset_runtime_handles() -> None:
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


def repo_drift(real_root: Path, meta: dict[str, Any]) -> dict[str, str]:
    head, branch = wt.repo_state(real_root)
    base_head = str(meta.get("base_head") or "")
    base_branch = str(meta.get("base_branch") or "")
    drift: dict[str, str] = {}
    if not head:
        if not base_head:
            return drift
        drift["head"] = "cannot read the real repository HEAD (repo moved or not readable)"
        return drift
    if base_branch and branch and base_branch != branch:
        drift["branch"] = f"{base_branch} -> {branch}"
    if base_head and base_head != head:
        drift["head"] = f"{base_head[:12]} -> {head[:12]}"
    return drift


def _git_lines_utf8(cwd: Path, *args: str) -> list[str]:
    proc = wt._git(cwd, *args, check=False)  # noqa: SLF001
    if proc.returncode != 0:
        return []
    return [
        line
        for line in proc.stdout.decode("utf-8", errors="replace").splitlines()
        if line.strip()
    ]


def _checkout_overrides(real_root: Path) -> tuple[tuple[str, str], ...]:
    env = wt._git_env()  # noqa: SLF001 — 与影子所有 git 命令同一套最小环境
    env.pop("GIT_CONFIG_GLOBAL", None)
    env.pop("GIT_CONFIG_NOSYSTEM", None)
    overrides: list[tuple[str, str]] = []
    for key in ("core.autocrlf", "core.eol"):
        try:
            proc = subprocess.run(
                ["git", "-C", str(real_root), "config", "--get", key],
                env=env,
                capture_output=True,
                text=True,
                timeout=10,
            )
        except OSError:
            continue
        value = proc.stdout.strip()
        if proc.returncode == 0 and value:
            overrides.append((key, value))
    return tuple(overrides)


def _is_ancestor(cwd: Path, ancestor: str, descendant: str) -> bool:
    if not ancestor or not descendant:
        return False
    proc = wt._git(cwd, "merge-base", "--is-ancestor", ancestor, descendant, check=False)  # noqa: SLF001
    return proc.returncode == 0


def _conflicted_paths(worktree: Path) -> list[str]:
    return _git_lines_utf8(worktree, "diff", "--name-only", "--diff-filter=U")[:100]


def _rewrite_sync_baseline(
    real_root: Path,
    project_id: str,
    meta: dict[str, Any],
    *,
    head: str,
    branch: str,
    previous: mf.Manifest,
    tracked: list[str] | None = None,
) -> bool:
    if tracked is None:
        tracked = _tracked(real_root)
    if tracked is None:
        return False
    scanned = mf.scan(real_root, tracked, previous=previous, lazy=False)
    entries = {rel: entry for rel, entry in scanned.files.items() if entry.tracked}
    for rel, entry in previous.files.items():
        if not entry.tracked and rel not in entries:
            entries[rel] = entry
    mf.save_manifest(shadow_manifest_path(project_id), mf.Manifest(files=entries))
    meta["base_head"] = head
    meta["base_branch"] = branch
    meta["base_commit"] = head
    meta.pop("stale", None)
    _save_meta(project_id, meta)
    return True


def _dirty_secret_paths(project_id: str, real_root: Path, worktree: Path) -> list[str]:
    base = mf.load_manifest(shadow_manifest_path(project_id))
    tracked = _tracked(real_root)
    if tracked is None:
        return []
    meta = load_meta(project_id)
    current = mf.scan(
        worktree,
        tracked,
        previous=base,
        fallback_root=lazy.fallback_for(meta),
        lazy=lazy.is_lazy(meta),
    )
    return [change.path for change in mf.diff(base, current) if change.sensitive]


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
            if not mf.entry_matches_target(old, target, digest=real_hash):
                conflicts.append(change.path)
        elif change.kind == "deleted" and old is not None:
            if target.exists() and not mf.entry_matches_target(old, target, digest=real_hash):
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
        if str(meta.get("state") or "") == "creating":
            progress = meta.get("progress") if isinstance(meta.get("progress"), dict) else {}
            return {
                "state": "creating",
                "project_id": project_id,
                "real_root": str(real_root),
                "shadow_root": str(worktree),
                "changes": {"modified": 0, "added": 0, "deleted": 0, "sensitive": 0},
                "change_list": [],
                "conflicts": [],
                "repo_drift": {},
                "progress": progress,
                "cancelable": True,
            }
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
    if tracked is None:
        return {
            "state": "error",
            "project_id": project_id,
            "real_root": str(real_root),
            "shadow_root": str(worktree),
            "changes": {"modified": 0, "added": 0, "deleted": 0, "sensitive": 0},
            "change_list": [],
            "conflicts": [],
            "repo_drift": {},
            "error": "tracked_unavailable",
            "hint": (
                "无法读取真实仓库的跟踪文件清单（仓库被移动/权限变化/磁盘异常）。"
                "影子状态暂时不可信，请修复仓库后重试"
            ),
            "stale": meta.get("stale") or None,
            "volume": _volume_payload(real_root),
            "skipped": _skipped_payload(meta),
        }
    current = mf.scan(
        worktree,
        tracked,
        previous=base,
        fallback_root=lazy.fallback_for(meta),
        lazy=lazy.is_lazy(meta),
    )
    changes = mf.diff(base, current)
    conflicts = _conflicts(real_root, base, changes)
    counts = {
        "modified": sum(1 for item in changes if item.kind == "modified"),
        "added": sum(1 for item in changes if item.kind == "added"),
        "deleted": sum(1 for item in changes if item.kind == "deleted"),
        "sensitive": sum(1 for item in changes if item.sensitive),
    }
    size_bytes = sum(entry.size for entry in current.files.values())
    disk_bytes = dir_bytes(project_shadow_dir(project_id))
    quota = quota_bytes()
    return {
        "state": "dirty" if changes else "ready",
        "project_id": project_id,
        "real_root": str(real_root),
        "shadow_root": str(worktree),
        "strategy": meta.get("strategy", "git-worktree"),
        "mode": lazy.MODE_LAZY if lazy.is_lazy(meta) else lazy.MODE_FULL,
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
        "repo_drift": repo_drift(real_root, meta),
        "turn_owner": turn_owner(project_id),
        "stale": meta.get("stale") or None,
        "size_bytes": size_bytes,
        "disk_bytes": disk_bytes,
        "quota_bytes": quota,
        "over_quota": bool(quota) and disk_bytes > quota,
        "unmigrated_commits": unmigrated_commits(worktree, str(meta.get("base_commit") or "")),
        "volume": _volume_payload(real_root),
        "skipped": _skipped_payload(meta),
        "busy": _lock(project_id).locked() or turn_active(project_id),
    }


def _skipped_payload(meta: dict[str, Any]) -> dict[str, Any]:
    raw = meta.get("skipped_paths")
    items = raw if isinstance(raw, list) else []
    total_raw = meta.get("skipped_total")
    total = total_raw if isinstance(total_raw, int) else len(items)
    return {
        "total": total,
        "truncated": total > len(items),
        "items": items,
    }


def _volume_payload(real_root: Path) -> dict[str, Any]:
    from app.shadow import clone as clone_mod

    payload = clone_mod.volume_info(shadow_root(), real_root).as_dict()
    invalid = paths.invalid_scope_reason()
    if invalid:
        payload["config_error"] = invalid
    quota = quota_bytes()
    free_raw = payload.get("free_bytes")
    free_bytes = int(free_raw) if isinstance(free_raw, int) else 0
    payload["quota_exceeds_free"] = bool(quota and free_bytes and free_bytes < quota)
    return payload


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
    dirty_secrets = _dirty_secret_paths(project_id, real_root, worktree)
    if dirty_secrets:
        listed = ", ".join(dirty_secrets[:5])
        more = "" if len(dirty_secrets) <= 5 else f" 等 {len(dirty_secrets)} 个"
        raise wt.ShadowError(
            "shadow has pending edits to secret files ("
            f"{listed}{more}); switching credential policy would overwrite them — "
            "apply or discard the shadow first"
        )
    tracked = _tracked(real_root)
    if tracked is None:
        raise wt.ShadowError(
            "cannot switch credential policy: tracked file list is unavailable "
            "(real repository unreadable)"
        )
    wt.refresh_secret_files(
        real_root,
        worktree,
        credential_policy=credential_policy,
        tracked=tracked,
    )
    base = mf.load_manifest(shadow_manifest_path(project_id))
    scanned = mf.scan(
        worktree,
        tracked,
        previous=base,
        fallback_root=lazy.fallback_for(meta),
        lazy=lazy.is_lazy(meta),
    )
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


_cancel_requested: set[str] = set()


def request_cancel(project_id: str) -> bool:
    meta = load_meta(project_id)
    if not meta or str(meta.get("state") or "") != "creating":
        return False
    _cancel_requested.add(project_id)
    return True


def _write_progress_meta(
    project_id: str,
    real_root: Path,
    worktree: Path,
    *,
    phase: str,
    done: int,
    total: int,
    created_at: float,
) -> None:
    now = time.monotonic()
    last = _progress_written.get(project_id, 0.0)
    if now - last < 0.5 and done < total:
        return
    _progress_written[project_id] = now
    _save_meta(
        project_id,
        {
            "version": 1,
            "project_id": project_id,
            "state": "creating",
            "real_root": str(real_root),
            "worktree": str(worktree),
            "created_at": created_at,
            "progress": {"phase": phase, "done": done, "total": total},
        },
    )


_progress_written: dict[str, float] = {}


def _create_locked(
    real_root: Path,
    project_id: str,
    credential_policy: CredentialPolicy,
) -> Path:
    shadow_dir = project_shadow_dir(project_id)
    worktree = shadow_worktree(project_id)
    if shadow_dir.exists():
        wt.remove_worktree(real_root, worktree)
        try:
            import shutil

            shutil.rmtree(shadow_dir, ignore_errors=True)
        except OSError:
            pass
    _cancel_requested.discard(project_id)
    created_at = time.time()
    _write_progress_meta(
        project_id,
        real_root,
        worktree,
        phase="prepare",
        done=0,
        total=0,
        created_at=created_at,
    )

    def _progress(phase: str, done: int, total: int) -> None:
        _write_progress_meta(
            project_id,
            real_root,
            worktree,
            phase=phase,
            done=done,
            total=total,
            created_at=created_at,
        )

    try:
        info = wt.create_worktree(
            real_root,
            worktree,
            project_id,
            credential_policy=credential_policy,
            progress=_progress,
            cancelled=lambda: project_id in _cancel_requested,
            lazy=lazy_enabled(),
        )
    except wt.ShadowError as exc:
        wt.remove_worktree(real_root, worktree)
        try:
            import shutil

            shutil.rmtree(shadow_dir, ignore_errors=True)
        except OSError:
            pass
        _progress_written.pop(project_id, None)
        cancelled = project_id in _cancel_requested
        _cancel_requested.discard(project_id)
        raise wt.ShadowError("shadow creation cancelled" if cancelled else str(exc)) from exc
    _progress_written.pop(project_id, None)
    _cancel_requested.discard(project_id)
    meta = {
        "version": 1,
        "project_id": project_id,
        "state": "ready",
        "created_at": created_at,
        "volume": info.get("volume") or {},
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
    if not project_id:
        raise wt.ShadowError("shadow mode requires a project id")
    unsupported = shadow_unsupported_reason()
    if unsupported:
        raise wt.ShadowError(unsupported)
    real_root = Path(real_root).resolve()
    maybe_sweep()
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
        blocked = check_create_space(real_root, project_id)
        if blocked:
            raise wt.ShadowError(blocked)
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
    force: bool = False,
    skip_checkpoint: bool = False,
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
        stale = meta.get("stale") if isinstance(meta.get("stale"), dict) else None
        if stale:
            return {
                "ok": False,
                "error": "shadow_stale",
                "stale": stale,
                "hint": (
                    "真实项目在这一轮之后被改写过（例如回滚了检查点），影子的基线已失效。"
                    "请选择「重建影子」（保留不了本次改动）或「丢弃影子」，"
                    "再重新生成本轮改动"
                ),
            }
        drift = repo_drift(real_root, meta)
        if drift and not force:
            return {
                "ok": False,
                "error": "shadow_repo_drift",
                "drift": drift,
                "hint": (
                    "真实仓库的分支/HEAD 与影子基线不一致。请在真实项目里确认当前分支，"
                    "然后 discard 重建影子；或带 force=true 显式接受这个上下文"
                ),
            }
        meta_policy = str(meta.get("credential_policy") or "standard")
        if meta_policy == CredentialPolicy.ISOLATED.value:
            credential_policy = CredentialPolicy.ISOLATED

        pre_apply: dict[str, Any] | None = None
        if not skip_checkpoint:
            from app.shadow import checkpoints as shadow_cp

            pre_apply = await asyncio.to_thread(
                shadow_cp.capture,
                real_root,
                kind=shadow_cp.KIND_PRE_APPLY,
                session_id=str(meta.get("last_session") or project_id),
            )
            if pre_apply is None or not pre_apply.get("succeeded"):
                return {
                    "ok": False,
                    "error": "checkpoint_unavailable",
                    "hint": (
                        "无法在写入真实项目前建立还原点，已中止本次应用。"
                        "修好检查点（设置页可看状态）后重试；确实不需要还原点时用 skip_checkpoint=true"
                    ),
                    "pre_apply": pre_apply,
                }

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
            fallback_root=lazy.fallback_for(meta),
            lazy=lazy.is_lazy(meta),
        )
        fresh = load_meta(project_id) or meta
        fresh["state"] = "ready" if not result.conflicts and not result.errors else "dirty"
        if result.shadow_commits and result.commit_from and result.commit_to:
            fresh["unmigrated"] = {
                "from": result.commit_from,
                "to": result.commit_to,
                "commits": result.shadow_commits,
                "patch_dir": result.patch_dir,
                "at": time.time(),
            }
        else:
            fresh.pop("unmigrated", None)
        head, branch = wt.repo_state(real_root)
        if head:
            fresh["base_head"] = head
            fresh["base_branch"] = branch
        _save_meta(project_id, fresh)
        payload = result.as_dict()
        payload["ok"] = not result.errors and not result.conflicts
        if pre_apply is not None:
            payload["pre_apply"] = pre_apply
        if drift:
            payload["forced_drift"] = drift
        if payload["ok"] and fresh.get("stale"):
            fresh.pop("stale", None)
            _save_meta(project_id, fresh)
        return payload


async def sync_shadow(
    real_root: Path,
    project_id: str,
    *,
    mode: str = "rebase",
) -> dict[str, Any]:
    real_root = Path(real_root).resolve()
    mode = "follow" if str(mode or "").strip().lower() == "follow" else "rebase"
    async with _lock(project_id):
        meta = load_meta(project_id)
        worktree = _worktree_of(project_id, meta)
        if not meta or not worktree.is_dir():
            return {"ok": False, "error": "shadow_not_ready"}
        if turn_active(project_id):
            return {"ok": False, "error": "shadow_busy"}
        if _norm_root(str(meta.get("real_root") or "")) != _norm_root(real_root):
            return {"ok": False, "error": "shadow_root_mismatch"}
        if lazy.is_lazy(meta):
            return {
                "ok": False,
                "error": "shadow_lazy_requires_materialize",
                "hint": "懒拷贝影子需要先「物化全部文件」，否则 rebase 会把未物化的 tracked 文件当成已删除",
            }

        head, branch = wt.repo_state(real_root)
        if not head:
            return {"ok": False, "error": "repo_unreadable"}
        base_head = str(meta.get("base_head") or "")
        base_branch = str(meta.get("base_branch") or "")
        if head == base_head and branch == base_branch:
            return {"ok": True, "mode": mode, "noop": True, "replayed_commits": 0}
        eol = _checkout_overrides(real_root)
        if wt.dirty_tracked_paths(real_root, extra_config=eol):
            return {
                "ok": False,
                "error": "repo_dirty",
                "hint": "真实仓库有未提交的 tracked 改动；请先提交或 stash，再同步影子",
            }

        tracked = _tracked(real_root)
        if tracked is None:
            return {"ok": False, "error": "tracked_unavailable"}
        base = mf.load_manifest(shadow_manifest_path(project_id))
        current = mf.scan(worktree, tracked, previous=base, lazy=False)
        changes = mf.diff(base, current)
        base_commit = str(meta.get("base_commit") or "")
        shadow_head = _git_out(worktree, "rev-parse", "HEAD")
        if not shadow_head:
            return {"ok": False, "error": "shadow_head_unreadable"}
        has_commits = bool(base_commit) and shadow_head != base_commit

        if not changes and not has_commits:
            wt._git(  # noqa: SLF001
                worktree, "reset", "--hard", head, check=False, extra_config=eol
            )
            ok = _rewrite_sync_baseline(
                real_root,
                project_id,
                meta,
                head=head,
                branch=branch,
                previous=base,
                tracked=tracked,
            )
            if not ok:
                return {"ok": False, "error": "tracked_unavailable"}
            return {
                "ok": True,
                "mode": "follow",
                "from": {"head": base_head, "branch": base_branch},
                "to": {"head": head, "branch": branch},
                "replayed_commits": 0,
            }

        if mode == "follow":
            return {
                "ok": False,
                "error": "shadow_has_changes",
                "hint": "影子里有未处理改动/提交；请用「同步并保留改动」或先 apply/discard",
                "changes": len(changes),
                "commits": _git_count(worktree, f"{base_commit}..{shadow_head}")
                if base_commit
                else 0,
            }

        if not base_commit:
            return {"ok": False, "error": "no_base_commit"}
        if not _is_ancestor(worktree, base_commit, shadow_head):
            return {
                "ok": False,
                "error": "shadow_history_diverged",
                "hint": "影子 HEAD 不是基线的后代（曾被 reset/checkout 改写）；请 apply 或 discard 后重建",
            }

        orig_head = shadow_head
        snapshot = ""
        if changes:
            staged = wt._git(  # noqa: SLF001
                worktree,
                "add",
                "-u",
                "--",
                ".",
                *(wt._SECRET_EXCLUDES),  # noqa: SLF001
                check=False,
                extra_config=eol,
            )
            if staged.returncode != 0:
                return {
                    "ok": False,
                    "error": "shadow_sync_stage_failed",
                    "detail": staged.stderr.decode("utf-8", errors="replace").strip(),
                }
            has_staged = wt._git(worktree, "diff", "--cached", "--quiet", check=False)  # noqa: SLF001
            if has_staged.returncode != 0:
                committed = wt._git(  # noqa: SLF001
                    worktree,
                    "commit",
                    "-m",
                    "chiron: shadow sync snapshot",
                    "--no-verify",
                    check=False,
                    extra_config=(
                        *eol,
                        ("user.name", "Chiron"),
                        ("user.email", "chiron@localhost"),
                    ),
                )
                if committed.returncode != 0:
                    wt._git(  # noqa: SLF001
                        worktree,
                        "reset",
                        "--mixed",
                        orig_head,
                        check=False,
                        extra_config=eol,
                    )
                    return {
                        "ok": False,
                        "error": "shadow_sync_snapshot_failed",
                        "detail": committed.stderr.decode("utf-8", errors="replace").strip(),
                    }
                snapshot = _git_out(worktree, "rev-parse", "HEAD")

        rebased = wt._git(  # noqa: SLF001
            worktree,
            "rebase",
            "--onto",
            head,
            base_commit,
            check=False,
            extra_config=(*eol, ("merge.renormalize", "true")),
        )
        if rebased.returncode != 0:
            conflicts = _conflicted_paths(worktree)
            detail = rebased.stderr.decode("utf-8", errors="replace").strip()
            wt._git(  # noqa: SLF001
                worktree, "rebase", "--abort", check=False, extra_config=eol
            )
            wt._git(  # noqa: SLF001
                worktree, "reset", "--mixed", orig_head, check=False, extra_config=eol
            )
            return {
                "ok": False,
                "error": "shadow_sync_conflict",
                "conflicts": conflicts,
                "detail": detail,
                "hint": "冲突已中止，影子保持同步前状态。请手动处理冲突，或 apply/discard 后重建",
            }

        if snapshot:
            wt._git(  # noqa: SLF001
                worktree, "reset", "--mixed", "HEAD^", check=False, extra_config=eol
            )

        ok = _rewrite_sync_baseline(
            real_root,
            project_id,
            meta,
            head=head,
            branch=branch,
            previous=base,
            tracked=tracked,
        )
        if not ok:
            return {"ok": False, "error": "tracked_unavailable"}
        return {
            "ok": True,
            "mode": "rebase",
            "from": {"head": base_head, "branch": base_branch},
            "to": {"head": head, "branch": branch},
            "replayed_commits": _git_count(worktree, f"{head}..HEAD"),
            "carried_changes": len(changes),
        }


async def discard_shadow(real_root: Path, project_id: str) -> dict[str, Any]:
    real_root = Path(real_root).resolve()
    if request_cancel(project_id):
        return {"ok": True, "discarded": False, "cancelling": True, "project_id": project_id}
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
        clear_stale(project_id)
        return {"ok": True, "discarded": True, "project_id": project_id}


async def rebuild_shadow(
    real_root: Path,
    project_id: str,
    *,
    credential_policy: CredentialPolicy = CredentialPolicy.STANDARD,
) -> Path:
    real_root = Path(real_root).resolve()
    async with _lock(project_id):
        unsupported = shadow_unsupported_reason()
        if unsupported:
            raise wt.ShadowError(unsupported)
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


def unmigrated_commits(worktree: Path, base_commit: str) -> int:
    if not base_commit:
        return 0
    return _git_count(worktree, f"{base_commit}..HEAD")


async def migrate_commits(
    real_root: Path,
    project_id: str,
    *,
    force: bool = False,
) -> dict[str, Any]:
    real_root = Path(real_root).resolve()
    async with _lock(project_id):
        meta = load_meta(project_id)
        worktree = _worktree_of(project_id, meta)
        if not meta or not worktree.is_dir():
            return {"ok": False, "error": "shadow_not_ready"}
        if turn_active(project_id):
            return {"ok": False, "error": "shadow_busy"}
        drift = repo_drift(real_root, meta)
        if drift and not force:
            return {"ok": False, "error": "shadow_repo_drift", "drift": drift}

        recorded = meta.get("unmigrated") if isinstance(meta.get("unmigrated"), dict) else None
        if recorded:
            return {
                "ok": False,
                "error": "already_applied",
                "patch_dir": str(recorded.get("patch_dir") or ""),
                "commits": int(recorded.get("commits") or 0),
                "hint": (
                    "内容已经应用到项目，提交历史已导出为 patch；"
                    "用 `git am`（或 `git apply`）把它们接到你的分支上"
                ),
            }

        base_commit = str(meta.get("base_commit") or "")
        if not base_commit:
            return {"ok": False, "error": "no_base_commit"}
        shadow_head = _git_out(worktree, "rev-parse", "HEAD")
        if not shadow_head:
            return {"ok": False, "error": "shadow_head_unreadable"}
        range_from, range_to = base_commit, shadow_head
        ahead = _git_count(worktree, f"{range_from}..{range_to}")
        if ahead <= 0:
            return {"ok": False, "error": "no_commits", "commits": 0}

        touched = _git_lines(worktree, "diff", "--name-only", f"{range_from}..{range_to}")
        secret_touched = [rel for rel in touched if is_secret_path(rel)]
        if secret_touched:
            return {
                "ok": False,
                "error": "secret_paths_in_commits",
                "paths": secret_touched[:20],
                "hint": (
                    "待迁移的提交里含密钥文件；迁移会把它们写进真实仓库历史。"
                    "请先在影子里改写/移除这些提交，或放弃迁移改用 patch 自行处理"
                ),
            }

        blocked_paths: set[str] = set(touched)
        dirty = set(wt.dirty_tracked_paths(real_root))
        overlap = sorted(dirty & blocked_paths)
        untracked_overlap = sorted(set(wt.untracked_paths(real_root)) & blocked_paths)
        if overlap or untracked_overlap:
            return {
                "ok": False,
                "error": "dirty_worktree",
                "paths": sorted(set(overlap) | set(untracked_overlap))[:20],
                "hint": (
                    "真实项目里这些文件有未提交改动（或未跟踪同名文件），与待迁移的提交冲突；"
                    "先提交/stash/清理它们，或改用导出的 patch"
                ),
            }
        if _cherry_pick_in_progress(real_root):
            return {
                "ok": False,
                "error": "cherry_pick_in_progress",
                "hint": "上一次迁移停在冲突处；先 `git cherry-pick --continue` 或调用 abort",
            }

        token = f"{int(time.time() * 1000)}-{os.getpid()}"
        branch = f"chiron/shadow-{token}"
        before_head, before_branch = wt.repo_state(real_root)
        journal_dir = project_shadow_dir(project_id) / "journal" / "migrate" / token
        try:
            journal_dir.mkdir(parents=True, exist_ok=True)
            (journal_dir / "before.json").write_text(
                json.dumps(
                    {
                        "token": token,
                        "branch": branch,
                        "before_head": before_head,
                        "before_branch": before_branch,
                        "shadow_head": shadow_head,
                        "range_from": range_from,
                        "range_to": range_to,
                        "commits": ahead,
                        "at": time.time(),
                    },
                    ensure_ascii=False,
                    indent=2,
                ),
                encoding="utf-8",
            )
        except OSError as exc:
            return {"ok": False, "error": f"journal_write_failed: {exc}"}

        created = wt._git(real_root, "branch", branch, range_to, check=False)  # noqa: SLF001
        if created.returncode != 0:
            return {
                "ok": False,
                "error": "branch_failed",
                "detail": created.stderr.decode("utf-8", errors="replace").strip(),
            }
        pick = wt._git(  # noqa: SLF001
            real_root,
            "-c",
            "user.name=Chiron",
            "-c",
            "user.email=chiron@localhost",
            "cherry-pick",
            f"{range_from}..{branch}",
            check=False,
        )
        if pick.returncode != 0:
            conflicts = [
                line
                for line in _git_lines(real_root, "diff", "--name-only", "--diff-filter=U")
                if line
            ]
            meta["migration"] = {
                "token": token,
                "branch": branch,
                "before_head": before_head,
                "at": time.time(),
            }
            _save_meta(project_id, meta)
            return {
                "ok": False,
                "error": "cherry_pick_conflict",
                "branch": branch,
                "token": token,
                "conflicts": conflicts,
                "detail": pick.stderr.decode("utf-8", errors="replace").strip()[:2000],
                "hint": "解决冲突后自行 `git cherry-pick --continue`，或调用 abort 放弃（临时分支会保留）",
            }

        wt._git(real_root, "branch", "-D", branch, check=False)  # noqa: SLF001
        head, branch_now = wt.repo_state(real_root)
        meta["base_head"] = head
        meta["base_branch"] = branch_now
        meta["base_commit"] = head
        meta.pop("unmigrated", None)
        meta.pop("migration", None)
        _save_meta(project_id, meta)
        try:
            base = mf.load_manifest(shadow_manifest_path(project_id))
            tracked = _tracked(real_root)
            if tracked is None:
                raise wt.ShadowError("tracked file list unavailable after migration")
            current = mf.scan(
                worktree,
                tracked,
                previous=base,
                fallback_root=lazy.fallback_for(meta),
                lazy=lazy.is_lazy(meta),
            )
            for rel in touched:
                entry = current.files.get(rel)
                if entry is None:
                    base.files.pop(rel, None)
                else:
                    base.files[rel] = entry
            mf.save_manifest(shadow_manifest_path(project_id), base)
        except Exception as exc:  # noqa: BLE001 — 基线同步失败只影响下一轮 diff 的显示
            logger.warning("shadow migrate: baseline refresh failed: %s", exc)
        return {"ok": True, "commits": ahead, "head": head, "branch": branch_now, "token": token}


async def abort_migration(real_root: Path, project_id: str) -> dict[str, Any]:
    real_root = Path(real_root).resolve()
    async with _lock(project_id):
        meta = load_meta(project_id)
        if not meta:
            return {"ok": False, "error": "shadow_not_ready"}
        info = meta.get("migration") if isinstance(meta.get("migration"), dict) else None
        if not info:
            return {"ok": False, "error": "no_pending_migration"}
        branch = str(info.get("branch") or "")
        wt._git(real_root, "cherry-pick", "--abort", check=False)  # noqa: SLF001
        if branch:
            wt._git(real_root, "branch", "-D", branch, check=False)  # noqa: SLF001
        meta.pop("migration", None)
        _save_meta(project_id, meta)
        return {"ok": True, "branch": branch}


def _cherry_pick_in_progress(real_root: Path) -> bool:
    path = _git_out(real_root, "rev-parse", "--git-path", "CHERRY_PICK_HEAD")
    if not path:
        return False
    candidate = Path(path)
    if not candidate.is_absolute():
        candidate = real_root / candidate
    return candidate.exists()


def _git_out(cwd: Path, *args: str) -> str:
    proc = wt._git(cwd, *args, check=False)  # noqa: SLF001
    if proc.returncode != 0:
        return ""
    return proc.stdout.decode("ascii", errors="replace").strip()


def _git_lines(cwd: Path, *args: str) -> list[str]:
    proc = wt._git(cwd, *args, check=False)  # noqa: SLF001
    if proc.returncode != 0:
        return []
    return [
        line
        for line in proc.stdout.decode("utf-8", errors="replace").splitlines()
        if line.strip()
    ]


def _git_count(cwd: Path, revision_range: str) -> int:
    raw = _git_out(cwd, "rev-list", "--count", revision_range)
    try:
        return int(raw or 0)
    except ValueError:
        return 0


async def active_root(real_root: Path, project_id: str, *, workspace_mode: str) -> str:
    if (workspace_mode or "").strip().lower() != "shadow":
        return str(real_root)
    meta = load_meta(project_id)
    worktree = _worktree_of(project_id, meta)
    if meta and worktree.is_dir():
        return str(worktree)
    return str(real_root)


def diff_file(real_root: Path, project_id: str, rel: str) -> dict[str, Any]:
    import difflib

    meta = load_meta(project_id)
    worktree = _worktree_of(project_id, meta)
    if not meta or not worktree.is_dir():
        return {"error": "shadow_not_ready"}
    normalized = rel.replace("\\", "/").strip("/")
    if not normalized or normalized.startswith("../"):
        return {"error": "unsafe path"}
    current_path = worktree / normalized
    if not current_path.is_file() and lazy.is_lazy(meta):
        real = lazy.real_of(meta)
        if real is not None and (real / normalized).is_file():
            current_path = real / normalized
    base_commit = str(meta.get("base_commit") or "")

    current_size = 0
    if current_path.is_file():
        try:
            current_size = current_path.stat().st_size
        except OSError as exc:
            return {"error": str(exc)}
    base_size = 0
    if base_commit:
        try:
            sized = wt._git(  # noqa: SLF001 — 同包内部复用受控 git 调用
                worktree, "cat-file", "-s", f"{base_commit}:{normalized}", check=False
            )
            if sized.returncode == 0:
                base_size = int(sized.stdout.decode("ascii", errors="replace").strip() or 0)
        except Exception:  # noqa: BLE001 — 探测失败就按 0 处理，后面还有二进制检测兜底
            base_size = 0
    oversized = max(current_size, base_size)
    if oversized > MAX_DIFF_BYTES:
        return {
            "path": normalized,
            "binary": False,
            "diff": "",
            "too_large": True,
            "size": oversized,
            "limit": MAX_DIFF_BYTES,
            "sensitive": is_secret_path(normalized),
        }

    base_text = ""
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
