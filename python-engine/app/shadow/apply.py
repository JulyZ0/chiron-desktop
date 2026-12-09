from __future__ import annotations

import logging
import os
import shutil
import stat
import tempfile
import time
from collections.abc import Iterable
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from app.isolation_policy import CredentialPolicy
from app.shadow import manifest as mf
from app.shadow.worktree import _base_commit

logger = logging.getLogger(__name__)

_COPY_CHUNK = 1024 * 1024


@dataclass
class ApplyResult:
    applied: list[str] = field(default_factory=list)
    skipped_sensitive: list[str] = field(default_factory=list)
    skipped_delete: list[str] = field(default_factory=list)
    conflicts: list[str] = field(default_factory=list)
    errors: list[str] = field(default_factory=list)
    rolled_back: bool = False
    rollback_backup_dir: str = ""
    shadow_commits: int = 0
    patch_dir: str = ""
    patch_files: list[str] = field(default_factory=list)
    commit_from: str = ""
    commit_to: str = ""

    def as_dict(self) -> dict[str, Any]:
        return {
            "applied": self.applied,
            "skipped_sensitive": self.skipped_sensitive,
            "skipped_delete": self.skipped_delete,
            "conflicts": self.conflicts,
            "errors": self.errors,
            "rolled_back": self.rolled_back,
            "rollback_backup_dir": self.rollback_backup_dir,
            "shadow_commits": self.shadow_commits,
            "patch_dir": self.patch_dir,
            "patch_files": self.patch_files,
            "commit_from": self.commit_from,
            "commit_to": self.commit_to,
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


def _apply_mode(target: Path, mode: int | None) -> None:
    if mode is None:
        return
    try:
        if os.name == "nt":
            writable = bool(mode & stat.S_IWRITE)
            os.chmod(target, stat.S_IWRITE | stat.S_IREAD if writable else stat.S_IREAD)
        else:
            os.chmod(target, stat.S_IMODE(mode) & 0o777)
    except OSError as exc:  # pragma: no cover — 无权限改属性时不该让 apply 失败
        logger.warning("shadow apply: restore mode failed for %s: %s", target, exc)


def _atomic_write_from(target: Path, source: Path, mode: int | None = None) -> None:
    target.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=f".{target.name}.", suffix=".tmp", dir=str(target.parent))
    try:
        with os.fdopen(fd, "wb") as out:
            with source.open("rb") as src:
                shutil.copyfileobj(src, out, length=_COPY_CHUNK)
            out.flush()
            os.fsync(out.fileno())
        if target.exists():
            try:
                os.chmod(target, stat.S_IWRITE | stat.S_IREAD)
            except OSError:
                pass
        os.replace(tmp_name, target)
        _apply_mode(target, mode)
    except BaseException:
        try:
            os.unlink(tmp_name)
        except OSError:
            pass
        raise


def _restore(backup: Path, target: Path, *, existed: bool) -> None:
    if existed and backup.exists():
        target.parent.mkdir(parents=True, exist_ok=True)
        try:
            mode = stat.S_IMODE(backup.stat().st_mode)
        except OSError:
            mode = None
        _atomic_write_from(target, backup, mode)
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
    fallback_root: Path | None = None,
    lazy: bool = False,
) -> ApplyResult:
    real_root = Path(real_root).resolve()
    worktree = Path(worktree).resolve()
    current = mf.scan(
        worktree,
        _tracked_paths(real_root),
        previous=base,
        fallback_root=fallback_root,
        lazy=lazy,
    )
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
        old = base.files.get(change.path)
        real_hash = _hash(target) if change.kind != "added" else None
        if change.kind == "added":
            if target.exists():
                result.conflicts.append(change.path)
                continue
        elif change.kind == "modified":
            if old is None or not mf.entry_matches_target(old, target, digest=real_hash):
                result.conflicts.append(change.path)
                continue
        else:
            if target.exists() and (
                old is None or not mf.entry_matches_target(old, target, digest=real_hash)
            ):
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
    modes: dict[str, int] = {}
    backups: dict[str, tuple[Path, bool]] = {}
    applied: list[tuple[str, str, bool]] = []

    def _mode_of(rel: str) -> int | None:
        old = base.files.get(rel)
        if old is not None:
            return old.mode
        entry = current.files.get(rel)
        return entry.mode if entry is not None else None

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
            resolved = _mode_of(change.path)
            if resolved is not None:
                modes[change.path] = resolved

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
                _atomic_write_from(target, staged[change.path], modes.get(change.path))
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
        if not result.errors:
            shutil.rmtree(backup_dir, ignore_errors=True)
        elif backup_dir.exists():
            result.rollback_backup_dir = str(backup_dir)
            logger.error("shadow apply rollback left backups at %s", backup_dir)

    for rel in result.applied:
        entry = current.files.get(rel)
        if entry is None:
            base.files.pop(rel, None)
        else:
            base.files[rel] = entry
    mf.save_manifest(worktree.parent / "manifest.json", base)

    _export_shadow_commits(worktree, journal, token, result)

    try:
        new_base = _base_commit(
            real_root, worktree, paths=[path for path, _kind, _existed in applied]
        )
        _update_meta_base(worktree.parent / "meta.json", new_base)
    except Exception as exc:  # noqa: BLE001 — apply 已成功；base commit 失败只影响下次 diff 的基线
        logger.warning("shadow apply: base commit refresh failed: %s", exc)

    return result


def _tracked_paths(real_root: Path) -> list[str]:
    from app.shadow.worktree import tracked_paths

    return tracked_paths(real_root)


def _export_shadow_commits(
    worktree: Path, journal: Path, token: str, result: ApplyResult
) -> None:
    from app.shadow.worktree import _git  # noqa: SLF001 — 同包内部复用受控 git 调用

    repo = worktree.parent / "meta.json"
    base_commit = ""
    try:
        import json

        raw = json.loads(repo.read_text(encoding="utf-8"))
        if isinstance(raw, dict):
            base_commit = str(raw.get("base_commit") or "")
    except (OSError, ValueError):
        return
    if not base_commit:
        return
    count = _git(worktree, "rev-list", "--count", f"{base_commit}..HEAD", check=False)
    if count.returncode != 0:
        return
    try:
        ahead = int(count.stdout.decode("ascii", errors="replace").strip() or 0)
    except ValueError:
        return
    if ahead <= 0:
        return
    patch_dir = journal / "patch" / token
    try:
        proc = _git(
            worktree, "format-patch", "-q", f"{base_commit}..HEAD", "-o", str(patch_dir), check=False
        )
    except Exception as exc:  # noqa: BLE001 — 导出失败不该让已成功的 apply 变成失败
        logger.warning("shadow apply: export commits failed: %s", exc)
        return
    if proc.returncode != 0:
        logger.warning(
            "shadow apply: format-patch failed: %s",
            proc.stderr.decode("utf-8", errors="replace").strip(),
        )
        return
    result.shadow_commits = ahead
    result.patch_dir = str(patch_dir)
    result.commit_from = base_commit
    result.commit_to = _git(worktree, "rev-parse", "HEAD", check=False).stdout.decode(
        "ascii", errors="replace"
    ).strip()
    try:
        result.patch_files = sorted(item.name for item in patch_dir.iterdir() if item.is_file())
    except OSError:
        result.patch_files = []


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
