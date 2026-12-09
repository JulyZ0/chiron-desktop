from __future__ import annotations

import logging
import os
import re
import shutil
import subprocess
from collections.abc import Callable, Iterable
from pathlib import Path
from typing import Any

from app.isolation_policy import CredentialPolicy, is_secret_path
from app.shadow import manifest as mf
from app.shadow.paths import shadow_manifest_path

logger = logging.getLogger(__name__)

UNTRACKED_MAX_BYTES = 64 * 1024 * 1024

TRACKED_MAX_BYTES = 64 * 1024 * 1024


def oversize_reason(rel: str, size: int, *, tracked: bool = False) -> str | None:
    if mf.is_ignored_config_name(rel):
        too_large = size > mf.IGNORED_CONFIG_MAX_BYTES
        return "ignored_config_too_large" if too_large else None
    limit = TRACKED_MAX_BYTES if tracked else UNTRACKED_MAX_BYTES
    if size <= limit:
        return None
    return "tracked_too_large" if tracked else "untracked_too_large"


MAX_SKIPPED_RECORDS = 200

SKIP_REASONS: dict[str, str] = {
    "tracked_too_large": "tracked file exceeds the shadow copy limit",
    "untracked_too_large": "untracked file exceeds the shadow copy limit",
    "ignored_config_too_large": "ignored config exceeds the shadow copy limit",
    "symlink_or_dir": "symlink or submodule is not expanded in a shadow",
    "unsafe_path": "path escapes the project root",
    "read_failed": "file could not be read while copying",
}

def record_skip(
    sink: list[dict[str, Any]] | None, rel: str, reason: str, size: int
) -> None:
    if sink is None or len(sink) >= MAX_SKIPPED_RECORDS:
        return
    sink.append({"path": _norm(rel), "reason": reason, "size": size})

_SECRET_EXCLUDES: tuple[str, ...] = (
    ":(exclude,glob)**/.env",
    ":(exclude,glob)**/.env.*",
    ":(exclude,glob)**/.npmrc",
    ":(exclude,glob)**/.netrc",
    ":(exclude,glob)**/.ssh/**",
    ":(exclude,glob)**/.aws/**",
    ":(exclude,glob)**/.gnupg/**",
    ":(exclude,glob)**/id_rsa*",
    ":(exclude,glob)**/id_ed25519*",
    ":(exclude,glob)**/id_ecdsa*",
    ":(exclude,glob)**/id_dsa*",
    ":(exclude,glob)**/*.pem",
    ":(exclude,glob)**/*.key",
    ":(exclude,glob)**/*.p12",
    ":(exclude,glob)**/*.pfx",
)


class ShadowError(RuntimeError):
    pass


ProgressFn = Callable[[str, int, int], None]
CancelFn = Callable[[], bool]


def _no_progress(_phase: str, _done: int, _total: int) -> None:
    return None


def _git_env() -> dict[str, str]:
    allow = {"PATH", "SYSTEMROOT", "WINDIR", "COMSPEC", "TEMP", "TMP"}
    env = {key: value for key, value in os.environ.items() if key in allow}
    env.update(
        {
            "GIT_CONFIG_NOSYSTEM": "1",
            "GIT_CONFIG_GLOBAL": os.devnull,
            "GIT_TERMINAL_PROMPT": "0",
            "GIT_OPTIONAL_LOCKS": "0",
            "GIT_LFS_SKIP_SMUDGE": "1",
            "GIT_ALLOW_PROTOCOL": "",
        }
    )
    if os.name == "nt":
        env["GIT_CONFIG_COUNT"] = "1"
        env["GIT_CONFIG_KEY_0"] = "core.longpaths"
        env["GIT_CONFIG_VALUE_0"] = "true"
    return env


def _git(
    cwd: Path,
    *args: str,
    timeout: int = 120,
    check: bool = True,
    extra_config: tuple[tuple[str, str], ...] = (),
) -> subprocess.CompletedProcess[bytes]:
    cmd = ["git", "-C", str(cwd)]
    for key, value in extra_config:
        cmd.extend(("-c", f"{key}={value}"))
    cmd.extend(args)
    proc = subprocess.run(
        cmd,
        cwd=str(cwd),
        env=_git_env(),
        capture_output=True,
        timeout=timeout,
    )
    if check and proc.returncode != 0:
        detail = proc.stderr.decode("utf-8", errors="replace").strip()
        raise ShadowError(f"git {' '.join(args)} failed: {detail or proc.returncode}")
    return proc


def repo_root(real_root: Path) -> Path:
    proc = _git(real_root, "rev-parse", "--show-toplevel", check=False)
    if proc.returncode != 0:
        raise ShadowError("project is not a git repository")
    raw = proc.stdout.decode("utf-8", errors="replace").strip()
    if not raw:
        raise ShadowError("git did not report a repository root")
    return Path(raw).resolve()


def require_repo_root(real_root: Path) -> None:
    root = repo_root(real_root)
    if os.path.normcase(str(root)) != os.path.normcase(str(Path(real_root).resolve())):
        raise ShadowError(
            "shadow mode requires the project root to be the git repository root; "
            "monorepo subdirectories are not supported in v1"
        )


def has_head(real_root: Path) -> bool:
    proc = _git(real_root, "rev-parse", "--verify", "--quiet", "HEAD", check=False)
    return proc.returncode == 0


def synthetic_base_commit(real_root: Path) -> str:
    env = _git_env()
    env.update(
        {
            "GIT_AUTHOR_NAME": "Chiron",
            "GIT_AUTHOR_EMAIL": "chiron@localhost",
            "GIT_COMMITTER_NAME": "Chiron",
            "GIT_COMMITTER_EMAIL": "chiron@localhost",
        }
    )
    tree = subprocess.run(
        ["git", "-C", str(real_root), "mktree"],
        input=b"",
        capture_output=True,
        env=env,
        timeout=120,
    )
    if tree.returncode != 0:
        detail = tree.stderr.decode("utf-8", errors="replace").strip()
        raise ShadowError(f"git mktree for shadow base failed: {detail}")
    tree_sha = tree.stdout.decode("ascii", errors="replace").strip()
    commit = subprocess.run(
        ["git", "-C", str(real_root), "commit-tree", tree_sha, "-m", "chiron shadow base"],
        capture_output=True,
        env=env,
        timeout=120,
    )
    if commit.returncode != 0:
        detail = commit.stderr.decode("utf-8", errors="replace").strip()
        raise ShadowError(f"git commit-tree for shadow base failed: {detail}")
    sha = commit.stdout.decode("ascii", errors="replace").strip()
    if not sha:
        raise ShadowError("git commit-tree for shadow base produced no commit id")
    return sha


def repo_state(real_root: Path) -> tuple[str, str]:
    head = _git(real_root, "rev-parse", "HEAD", check=False)
    branch = _git(real_root, "rev-parse", "--abbrev-ref", "HEAD", check=False)
    head_sha = head.stdout.decode("ascii", errors="replace").strip() if head.returncode == 0 else ""
    branch_name = (
        branch.stdout.decode("utf-8", errors="replace").strip() if branch.returncode == 0 else ""
    )
    if branch_name == "HEAD":
        branch_name = ""
    return head_sha, branch_name


def _split_z(raw: bytes) -> list[str]:
    return [os.fsdecode(item) for item in raw.split(b"\0") if item]


def tracked_paths(real_root: Path) -> list[str]:
    return _split_z(_git(real_root, "ls-files", "-z").stdout)


def _is_plain_relative(rel: str) -> bool:
    normalized = rel.replace("\\", "/")
    if not normalized or normalized.startswith("/") or normalized.startswith("../"):
        return False
    if re.match(r"^[A-Za-z]:", normalized):
        return False
    return ".." not in normalized.split("/")


def dirty_tracked_paths(
    real_root: Path,
    *,
    extra_config: tuple[tuple[str, str], ...] = (),
) -> list[str]:
    proc = _git(
        real_root,
        "status",
        "--porcelain",
        "-z",
        "--untracked-files=no",
        check=False,
        extra_config=extra_config,
    )
    if proc.returncode != 0:
        return []
    out: list[str] = []
    items = proc.stdout.split(b"\0")
    index = 0
    while index < len(items):
        raw = items[index]
        index += 1
        if not raw:
            continue
        text = os.fsdecode(raw)
        status, _, path = text[:2], text[2:3], text[3:]
        if not path:
            continue
        if "R" in status or "C" in status:
            index += 1
        out.append(path)
    return out


def untracked_paths(real_root: Path) -> list[str]:
    return _split_z(
        _git(real_root, "ls-files", "--others", "--exclude-standard", "-z").stdout
    )


def _safe_source(real_root: Path, rel: str) -> Path | None:
    normalized = rel.replace("\\", "/").strip("/")
    if not normalized or normalized.startswith("../") or normalized == "..":
        return None
    candidate = real_root / normalized
    try:
        if not candidate.is_absolute():
            return None
        resolved = candidate.resolve()
    except OSError:
        return None
    try:
        resolved.relative_to(real_root.resolve())
    except ValueError:
        return None
    return resolved


def _copy_tracked(
    real_root: Path,
    worktree: Path,
    *,
    credential_policy: CredentialPolicy,
    entries: dict[str, mf.FileEntry],
    progress: ProgressFn = _no_progress,
    cancelled: CancelFn | None = None,
    skipped_out: list[dict[str, Any]] | None = None,
) -> tuple[int, int]:
    copied = skipped = 0
    made_dirs: set[str] = set()
    items = tracked_paths(real_root)
    total = len(items)
    progress("copy", 0, total)
    for index, rel in enumerate(items, start=1):
        if cancelled is not None and index % 200 == 0 and cancelled():
            raise ShadowError("shadow creation cancelled")
        if index % 200 == 0 or index == total:
            progress("copy", index, total)
        if not _is_plain_relative(rel):
            skipped += 1
            record_skip(skipped_out, rel, "unsafe_path", 0)
            continue
        src = real_root / rel
        dst = worktree / rel
        try:
            if src.is_symlink() or src.is_dir():
                skipped += 1
                record_skip(skipped_out, rel, "symlink_or_dir", 0)
                continue
            if not src.exists():
                try:
                    dst.unlink()
                except FileNotFoundError:
                    pass
                continue
            try:
                size = src.stat().st_size
            except OSError:
                size = 0
            reason = oversize_reason(rel, size, tracked=True)
            if reason is not None:
                skipped += 1
                record_skip(skipped_out, rel, reason, size)
                continue
            parent = str(dst.parent)
            if parent not in made_dirs:
                dst.parent.mkdir(parents=True, exist_ok=True)
                made_dirs.add(parent)
            got = mf.copy_or_redact(src, dst, rel, credential_policy=credential_policy)
            if got is None:
                skipped += 1
                record_skip(skipped_out, rel, "read_failed", 0)
                continue
            entries[_norm(rel)] = _entry(got, tracked=True, rel=rel)
            copied += 1
        except OSError as exc:
            logger.warning("shadow copy tracked failed %s: %s", rel, exc)
            skipped += 1
            record_skip(skipped_out, rel, "read_failed", 0)
    return copied, skipped


def _norm(rel: str) -> str:
    return rel.replace("\\", "/").strip("/")


def _entry(got: mf.Copied, *, tracked: bool, rel: str) -> mf.FileEntry:
    return mf.FileEntry(
        sha256=got.sha256,
        size=got.size,
        mode=got.mode,
        tracked=tracked,
        sensitive=is_secret_path(rel),
        mtime_ns=got.mtime_ns,
    )


def _copy_untracked(
    real_root: Path,
    worktree: Path,
    *,
    credential_policy: CredentialPolicy,
    entries: dict[str, mf.FileEntry],
    skipped_out: list[dict[str, Any]] | None = None,
) -> tuple[int, int]:
    copied = skipped = 0
    for rel in untracked_paths(real_root):
        if mf.is_noise(rel) or mf.is_ignored_config_name(rel):
            continue
        src = _safe_source(real_root, rel)
        if src is None:
            record_skip(skipped_out, rel, "unsafe_path", 0)
            continue
        if not src.is_file():
            continue
        try:
            size = src.stat().st_size
            reason = oversize_reason(rel, size)
            if reason is not None:
                skipped += 1
                record_skip(skipped_out, rel, reason, size)
                continue
            dst = worktree / rel
            got = mf.copy_or_redact(src, dst, rel, credential_policy=credential_policy)
            if got is None:
                skipped += 1
                record_skip(skipped_out, rel, "read_failed", size)
                continue
            entries[_norm(rel)] = _entry(got, tracked=False, rel=rel)
            copied += 1
        except OSError as exc:
            logger.warning("shadow copy untracked failed %s: %s", rel, exc)
            skipped += 1
            record_skip(skipped_out, rel, "read_failed", 0)
    return copied, skipped


def _copy_ignored_configs(
    real_root: Path,
    worktree: Path,
    *,
    credential_policy: CredentialPolicy,
    entries: dict[str, mf.FileEntry],
    tracked: Iterable[str] | None = None,
    skipped_out: list[dict[str, Any]] | None = None,
) -> tuple[int, int]:
    copied = skipped = 0
    known = tracked if tracked is not None else tracked_paths(real_root)
    tracked_set = {rel.replace("\\", "/") for rel in known}
    for dirpath, dirnames, filenames in os.walk(real_root):
        current = Path(dirpath)
        try:
            rel_dir = current.relative_to(real_root).as_posix()
        except ValueError:
            continue
        rel_dir = "" if rel_dir == "." else rel_dir
        dirnames[:] = [name for name in dirnames if name not in mf.NOISE_DIRS]
        for name in filenames:
            rel = f"{rel_dir}/{name}" if rel_dir else name
            rel = rel.replace("\\", "/")
            if rel in tracked_set:
                continue
            if not mf.is_ignored_config_name(rel):
                continue
            src = current / name
            try:
                size = src.stat().st_size if src.is_file() else 0
                reason = oversize_reason(rel, size)
                if not src.is_file() or reason is not None:
                    skipped += 1
                    record_skip(skipped_out, rel, reason or "read_failed", size)
                    continue
                dst = worktree / rel
                got = mf.copy_or_redact(src, dst, rel, credential_policy=credential_policy)
                if got is None:
                    skipped += 1
                    record_skip(skipped_out, rel, "read_failed", size)
                    continue
                entries[_norm(rel)] = _entry(got, tracked=False, rel=rel)
                copied += 1
            except OSError as exc:
                logger.warning("shadow copy ignored config failed %s: %s", rel, exc)
                skipped += 1
                record_skip(skipped_out, rel, "read_failed", 0)
    return copied, skipped


def _base_commit(
    real_root: Path,
    worktree: Path,
    *,
    paths: Iterable[str] | None = None,
    source_root: Path | None = None,
) -> str:
    limited = [_norm(rel) for rel in (paths or ()) if rel]
    if limited:
        return _base_commit_targeted(worktree, limited, source_root=source_root)
    add = _git(
        worktree,
        "add",
        "-u",
        "--",
        ".",
        *_SECRET_EXCLUDES,
        check=False,
        extra_config=(("core.autocrlf", "false"), ("core.eol", "lf")),
    )
    if add.returncode != 0:
        detail = add.stderr.decode("utf-8", errors="replace").strip()
        if "did not match any file" not in detail and "pathspec" not in detail.lower():
            raise ShadowError(f"git add for shadow base failed: {detail}")
    return _commit_tree(worktree)


def _base_commit_targeted(
    worktree: Path, paths: list[str], *, source_root: Path | None = None
) -> str:
    source = Path(source_root) if source_root is not None else worktree
    existing: list[str] = []
    removed: list[str] = []
    for rel in paths:
        if is_secret_path(rel):
            continue
        if source_root is not None and (source / rel).is_symlink():
            continue
        if (source / rel).is_file():
            existing.append(rel)
        elif not (worktree / rel).exists():
            removed.append(rel)
    if removed:
        drop = _git(worktree, "update-index", "--force-remove", "--", *removed, check=False)
        if drop.returncode != 0:
            logger.warning(
                "shadow base: update-index --force-remove failed: %s",
                drop.stderr.decode("utf-8", errors="replace").strip(),
            )
    if existing:
        hashed = subprocess.run(
            ["git", "-C", str(source), "hash-object", "-w", "--stdin-paths"],
            input="\n".join(existing).encode("utf-8"),
            capture_output=True,
            cwd=str(source),
            env=_git_env(),
            timeout=120,
        )
        if hashed.returncode != 0:
            detail = hashed.stderr.decode("utf-8", errors="replace").strip()
            raise ShadowError(f"git hash-object for shadow base failed: {detail}")
        shas = hashed.stdout.decode("ascii", errors="replace").split()
        batch: list[str] = []
        singles: list[tuple[str, str, str]] = []
        for rel, sha in zip(existing, shas, strict=False):
            try:
                mode = "100755" if (source / rel).stat().st_mode & 0o111 else "100644"
            except OSError:
                mode = "100644"
            if "," in rel:
                singles.append((mode, sha, rel))
            else:
                batch.extend(("--cacheinfo", f"{mode},{sha},{rel}"))
        if batch:
            staged = _git(worktree, "update-index", "--add", *batch, check=False)
            if staged.returncode != 0:
                detail = staged.stderr.decode("utf-8", errors="replace").strip()
                logger.warning("shadow base: cacheinfo failed, falling back to add -u: %s", detail)
                return _fallback_add_u(
                    worktree, existing + removed, detail, source_root=source_root
                )
        for mode, sha, rel in singles:
            single = _git(
                worktree, "update-index", "--add", "--cacheinfo", mode, sha, rel, check=False
            )
            if single.returncode != 0:
                detail = single.stderr.decode("utf-8", errors="replace").strip()
                logger.warning("shadow base: cacheinfo failed, falling back to add -u: %s", detail)
                return _fallback_add_u(
                    worktree, existing + removed, detail, source_root=source_root
                )
    return _commit_tree(worktree)


def _fallback_add_u(
    worktree: Path, paths: list[str], detail: str, *, source_root: Path | None = None
) -> str:
    if source_root is not None:
        raise ShadowError(f"git index update for shadow base failed: {detail}")
    add = _git(
        worktree,
        "add",
        "-u",
        "--",
        *paths,
        check=False,
        extra_config=(("core.autocrlf", "false"), ("core.eol", "lf")),
    )
    if add.returncode != 0:
        detail = add.stderr.decode("utf-8", errors="replace").strip() or detail
        raise ShadowError(f"git add for shadow base failed: {detail}")
    return _commit_tree(worktree)


def _commit_tree(worktree: Path) -> str:
    tree = _git(worktree, "write-tree", check=False)
    if tree.returncode != 0:
        detail = tree.stderr.decode("utf-8", errors="replace").strip()
        raise ShadowError(f"git write-tree for shadow base failed: {detail}")
    tree_sha = tree.stdout.decode("ascii", errors="replace").strip()
    parent = _git(worktree, "rev-parse", "HEAD", check=False)
    parent_sha = (
        parent.stdout.decode("ascii", errors="replace").strip() if parent.returncode == 0 else ""
    )
    cmd = ["git", "-C", str(worktree), "commit-tree", tree_sha]
    if parent_sha:
        cmd.extend(("-p", parent_sha))
    cmd.extend(("-m", "chiron shadow base"))
    env = _git_env()
    env.update(
        {
            "GIT_AUTHOR_NAME": "Chiron",
            "GIT_AUTHOR_EMAIL": "chiron@localhost",
            "GIT_COMMITTER_NAME": "Chiron",
            "GIT_COMMITTER_EMAIL": "chiron@localhost",
        }
    )
    commit = subprocess.run(cmd, capture_output=True, cwd=str(worktree), env=env, timeout=120)
    if commit.returncode != 0:
        detail = commit.stderr.decode("utf-8", errors="replace").strip()
        raise ShadowError(f"git commit-tree for shadow base failed: {detail}")
    commit_sha = commit.stdout.decode("ascii", errors="replace").strip()
    moved = _git(worktree, "update-ref", "HEAD", commit_sha, check=False)
    if moved.returncode != 0:
        detail = moved.stderr.decode("utf-8", errors="replace").strip()
        raise ShadowError(f"git update-ref for shadow base failed: {detail}")
    return commit_sha


def create_worktree(
    real_root: Path,
    worktree: Path,
    project_id: str,
    *,
    credential_policy: CredentialPolicy,
    progress: ProgressFn = _no_progress,
    cancelled: CancelFn | None = None,
    lazy: bool = False,
) -> dict[str, object]:
    real_root = Path(real_root).resolve()
    require_repo_root(real_root)
    if worktree.exists():
        raise ShadowError(f"shadow worktree already exists: {worktree}")
    worktree.parent.mkdir(parents=True, exist_ok=True)

    progress("prepare", 0, 0)
    from app.shadow import clone as clone_mod

    volume = clone_mod.volume_info(worktree.parent, real_root)
    head_proc = _git(real_root, "rev-parse", "HEAD", check=False)
    original_head = (
        head_proc.stdout.decode("ascii", errors="replace").strip()
        if head_proc.returncode == 0
        else ""
    )
    branch = _git(real_root, "rev-parse", "--abbrev-ref", "HEAD", check=False).stdout.decode(
        "utf-8", errors="replace"
    ).strip()
    if branch == "HEAD":
        branch = ""
    anchor = original_head or synthetic_base_commit(real_root)

    add = _git(
        real_root,
        "worktree",
        "add",
        "--no-checkout",
        "--detach",
        str(worktree),
        anchor,
        check=False,
    )
    if add.returncode != 0:
        detail = add.stderr.decode("utf-8", errors="replace").strip()
        raise ShadowError(f"git worktree add failed: {detail}")

    read_tree = _git(worktree, "read-tree", anchor, check=False)
    if read_tree.returncode != 0:
        detail = read_tree.stderr.decode("utf-8", errors="replace").strip()
        raise ShadowError(f"git read-tree failed: {detail}")

    entries: dict[str, mf.FileEntry] = {}
    skipped_entries: list[dict[str, Any]] = []
    tracked_list = tracked_paths(real_root)
    if lazy:
        tracked_entries = mf.scan(
            worktree,
            tracked_list,
            previous=None,
            fallback_root=real_root,
            lazy=True,
        )
        entries.update(tracked_entries.files)
        tracked_copied, tracked_skipped = len(tracked_entries.files), 0
    else:
        tracked_copied, tracked_skipped = _copy_tracked(
            real_root,
            worktree,
            credential_policy=credential_policy,
            entries=entries,
            progress=progress,
            cancelled=cancelled,
            skipped_out=skipped_entries,
        )
    untracked_copied, untracked_skipped = _copy_untracked(
        real_root,
        worktree,
        credential_policy=credential_policy,
        entries=entries,
        skipped_out=skipped_entries,
    )
    ignored_copied, ignored_skipped = _copy_ignored_configs(
        real_root,
        worktree,
        credential_policy=credential_policy,
        entries=entries,
        tracked=tracked_list,
        skipped_out=skipped_entries,
    )
    if cancelled is not None and cancelled():
        raise ShadowError("cancelled")

    progress("commit", 0, 0)
    dirty = dirty_tracked_paths(real_root)
    base_commit = (
        _base_commit(real_root, worktree, paths=dirty, source_root=real_root if lazy else None)
        if dirty
        else anchor
    )

    progress("manifest", 0, 0)
    manifest = mf.Manifest(files=entries)
    mf.save_manifest(shadow_manifest_path(project_id), manifest)

    return {
        "real_root": str(real_root),
        "worktree": str(worktree),
        "base_commit": base_commit,
        "base_head": original_head,
        "base_branch": branch,
        "strategy": "git-worktree",
        "mode": "lazy" if lazy else "full",
        "credential_policy": credential_policy.value,
        "materialize": clone_mod.choose_strategy(volume),
        "volume": volume.as_dict(),
        "file_count": len(manifest.files),
        "copied": {
            "tracked": tracked_copied,
            "untracked": untracked_copied,
            "ignored": ignored_copied,
            "skipped": tracked_skipped + untracked_skipped + ignored_skipped,
        },
        "skipped_total": tracked_skipped + untracked_skipped + ignored_skipped,
        "skipped_paths": skipped_entries,
    }


def _rmtree(path: Path) -> None:
    def _onerror(func: object, target: str, _exc: object) -> None:
        try:
            os.chmod(target, 0o700)
            func(target)  # type: ignore[operator]
        except OSError:
            pass

    shutil.rmtree(path, onerror=_onerror)


def remove_worktree(real_root: Path | None, worktree: Path) -> None:
    if real_root is not None:
        root = Path(real_root)
        if root.is_dir():
            _git(root, "worktree", "remove", "--force", str(worktree), check=False)
            _git(root, "worktree", "prune", check=False)
    if worktree.exists():
        _rmtree(worktree)
    journal = worktree.parent / "journal"
    if journal.exists():
        _rmtree(journal)


def refresh_secret_files(
    real_root: Path,
    worktree: Path,
    *,
    credential_policy: CredentialPolicy,
    tracked: Iterable[str] | None = None,
) -> int:
    tracked_set = set(tracked if tracked is not None else tracked_paths(real_root))
    count = 0
    for dirpath, dirnames, filenames in os.walk(real_root):
        current = Path(dirpath)
        try:
            rel_dir = current.relative_to(real_root).as_posix()
        except ValueError:
            continue
        rel_dir = "" if rel_dir == "." else rel_dir
        dirnames[:] = [name for name in dirnames if name not in mf.NOISE_DIRS]
        for name in filenames:
            rel = f"{rel_dir}/{name}" if rel_dir else name
            rel = rel.replace("\\", "/")
            if not is_secret_path(rel):
                continue
            if rel not in tracked_set and not mf.is_ignored_config_name(rel):
                continue
            src = current / name
            try:
                if not src.is_file():
                    continue
                got = mf.copy_or_redact(
                    src, worktree / rel, rel, credential_policy=credential_policy
                )
                if got is not None:
                    count += 1
            except OSError as exc:
                logger.warning("shadow refresh secret failed %s: %s", rel, exc)
    return count
