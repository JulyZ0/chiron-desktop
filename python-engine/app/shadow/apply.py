"""把影子改动事务性应用回真实项目。

规则：

1. **只应用 Agent 改过的路径**（base manifest 与当前影子清单的差异）；
2. 每个路径先做**基线漂移检测**：真实文件当前 hash 必须等于 base manifest；
3. 先 staging 全部新内容，再备份真实文件，最后逐个原子替换；
4. 任一步失败 → 逆序回滚，真实项目保持原样；
5. ``credential=isolated`` 下密钥路径永不应用（影子里的只是脱敏占位）；
6. 删除默认不应用，需要显式 ``allow_delete``。
"""

from __future__ import annotations

import logging
import os
import shutil
import tempfile
import time
from collections.abc import Iterable
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from app.isolation_policy import CredentialPolicy
from app.shadow import manifest as mf
from app.shadow.worktree import _base_commit  # 同包内部复用 base commit 逻辑

logger = logging.getLogger(__name__)


@dataclass
class ApplyResult:
    applied: list[str] = field(default_factory=list)
    skipped_sensitive: list[str] = field(default_factory=list)
    skipped_delete: list[str] = field(default_factory=list)
    conflicts: list[str] = field(default_factory=list)
    errors: list[str] = field(default_factory=list)
    rolled_back: bool = False

    def as_dict(self) -> dict[str, Any]:
        return {
            "applied": self.applied,
            "skipped_sensitive": self.skipped_sensitive,
            "skipped_delete": self.skipped_delete,
            "conflicts": self.conflicts,
            "errors": self.errors,
            "rolled_back": self.rolled_back,
        }


def _norm(rel: str) -> str:
    return rel.replace("\\", "/").strip("/")


def _target(root: Path, rel: str) -> Path:
    normalized = _norm(rel)
    if not normalized or normalized.startswith("../") or normalized == "..":
        raise ValueError(f"unsafe relative path: {rel!r}")
    candidate = (root / normalized).resolve()
    try:
        candidate.relative_to(root.resolve())
    except ValueError:
        raise ValueError(f"path escapes project root: {rel!r}") from None
    return candidate


def _hash(path: Path) -> str | None:
    try:
        if not path.is_file():
            return None
        return mf._sha256(path)
    except OSError:
        return None


def _atomic_write(target: Path, data: bytes) -> None:
    target.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=f".{target.name}.", suffix=".tmp", dir=str(target.parent))
    try:
        with os.fdopen(fd, "wb") as handle:
            handle.write(data)
            handle.flush()
            os.fsync(handle.fileno())
        if target.exists():
            try:
                os.chmod(target, 0o600)
            except OSError:
                pass
        os.replace(tmp_name, target)
    except BaseException:
        try:
            os.unlink(tmp_name)
        except OSError:
            pass
        raise


def _restore(backup: Path, target: Path, *, existed: bool) -> None:
    if existed and backup.exists():
        target.parent.mkdir(parents=True, exist_ok=True)
        _atomic_write(target, backup.read_bytes())
    elif not existed:
        try:
            target.unlink()
        except FileNotFoundError:
            pass


def apply_changes(
    *,
    real_root: Path,
    worktree: Path,
    project_id: str,
    base: mf.Manifest,
    credential_policy: CredentialPolicy,
    allow_delete: bool = False,
    only_paths: Iterable[str] | None = None,
) -> ApplyResult:
    real_root = Path(real_root).resolve()
    worktree = Path(worktree).resolve()
    current = mf.scan(worktree, _tracked_paths(real_root))
    changes = mf.diff(base, current)
    wanted = {_norm(rel) for rel in only_paths} if only_paths else None
    if wanted is not None:
        changes = [change for change in changes if change.path in wanted]

    result = ApplyResult()
    actionable: list[mf.Change] = []
    for change in changes:
        if change.sensitive and credential_policy is CredentialPolicy.ISOLATED:
            result.skipped_sensitive.append(change.path)
            continue
        if change.kind == "deleted" and not allow_delete:
            result.skipped_delete.append(change.path)
            continue
        target = _target(real_root, change.path)
        real_hash = _hash(target)
        if change.kind == "added":
            if target.exists():
                result.conflicts.append(change.path)
                continue
        elif change.kind == "modified":
            if real_hash is None or real_hash != base.files[change.path].sha256:
                result.conflicts.append(change.path)
                continue
        else:  # deleted
            if target.exists() and real_hash != base.files[change.path].sha256:
                result.conflicts.append(change.path)
                continue
        actionable.append(change)

    if result.conflicts:
        return result

    journal = worktree.parent / "journal"
    token = f"{int(time.time() * 1000)}-{os.getpid()}"
    stage_dir = journal / "stage" / token
    backup_dir = journal / "backup" / token

    staged: dict[str, Path] = {}
    backups: dict[str, tuple[Path, bool]] = {}
    applied: list[tuple[str, str, bool]] = []  # (rel, kind, existed)

    try:
        stage_dir.mkdir(parents=True, exist_ok=True)
        for change in actionable:
            if change.kind == "deleted":
                continue
            source = worktree / change.path
            if not source.is_file():
                raise OSError(f"shadow file disappeared: {change.path}")
            staged_path = stage_dir / change.path
            staged_path.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(source, staged_path)
            staged[change.path] = staged_path

        backup_dir.mkdir(parents=True, exist_ok=True)
        for change in actionable:
            target = _target(real_root, change.path)
            if target.exists():
                backup = backup_dir / change.path
                backup.parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(target, backup)
                backups[change.path] = (backup, True)
            else:
                backups[change.path] = (backup_dir / change.path, False)

        for change in actionable:
            target = _target(real_root, change.path)
            if change.kind == "deleted":
                target.unlink(missing_ok=True)
                applied.append((change.path, "deleted", True))
            else:
                _atomic_write(target, staged[change.path].read_bytes())
                applied.append((change.path, change.kind, change.kind == "modified"))
            result.applied.append(change.path)
    except Exception as exc:  # noqa: BLE001 — 任何失败都要回滚
        logger.error("shadow apply failed, rolling back: %s", exc)
        for rel, _kind, _existed in reversed(applied):
            try:
                backup, had_original = backups.get(rel, (backup_dir / rel, False))
                _restore(backup, _target(real_root, rel), existed=had_original)
            except Exception as rollback_exc:  # noqa: BLE001
                logger.error("shadow apply rollback failed for %s: %s", rel, rollback_exc)
                result.errors.append(f"rollback {rel}: {rollback_exc}")
        result.applied.clear()
        result.rolled_back = True
        result.errors.append(str(exc))
        return result
    finally:
        shutil.rmtree(stage_dir, ignore_errors=True)
        # 成功（或无需回滚）时删除备份；回滚失败时**保留**备份，便于人工恢复。
        # 静默删除会让“回滚也失败”变成真正不可恢复。
        if not result.errors:
            shutil.rmtree(backup_dir, ignore_errors=True)
        elif backup_dir.exists():
            logger.error("shadow apply rollback left backups at %s", backup_dir)

    # 更新 base：已应用的路径以影子当前内容为准；未应用的（跳过/冲突）保留旧 base。
    for rel in result.applied:
        entry = current.files.get(rel)
        if entry is None:
            base.files.pop(rel, None)
        else:
            base.files[rel] = entry
    mf.save_manifest(worktree.parent / "manifest.json", base)

    # 让影子回到“干净起点”：Agent 下一轮看到的 git status 只包含新的改动。
    try:
        new_base = _base_commit(real_root, worktree)
        _update_meta_base(worktree.parent / "meta.json", new_base)
    except Exception as exc:  # noqa: BLE001 — apply 已成功；base commit 失败只影响下次 diff 的基线
        logger.warning("shadow apply: base commit refresh failed: %s", exc)

    return result


def _tracked_paths(real_root: Path) -> list[str]:
    from app.shadow.worktree import tracked_paths

    return tracked_paths(real_root)


def _update_meta_base(meta_path: Path, base_commit: str) -> None:
    import json

    try:
        raw = json.loads(meta_path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return
    if isinstance(raw, dict):
        raw["base_commit"] = base_commit
        raw["updated_at"] = time.time()
        tmp = meta_path.with_suffix(".json.tmp")
        tmp.write_text(json.dumps(raw, ensure_ascii=False, indent=2), encoding="utf-8")
        os.replace(tmp, meta_path)
