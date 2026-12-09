from __future__ import annotations

import hashlib
import os
import re
import shutil
import tempfile
import time
from collections.abc import Iterable, Mapping, Sequence
from dataclasses import dataclass, field
from pathlib import Path

from app.agent import checkpoint_service as cs
from app.agent import git_checkpoint as gc


_SHA_RE = re.compile(r"^[0-9a-f]{7,64}$")


@dataclass(frozen=True)
class PreviewResult:

    restored: tuple[str, ...] = ()
    added: tuple[str, ...] = ()
    removed: tuple[str, ...] = ()
    protected_removed: tuple[str, ...] = ()
    unsupported: tuple[str, ...] = ()
    sparse_skipped: tuple[str, ...] = ()
    untracked_omitted: bool = False
    current_files: int = 0
    current_bytes: int = 0
    target_files: int = 0
    target_bytes: int = 0

    def as_dict(self) -> dict[str, object]:
        return {
            "restored": list(self.restored),
            "added": list(self.added),
            "removed": list(self.removed),
            "protected_removed": list(self.protected_removed),
            "unsupported": list(self.unsupported),
            "sparse_skipped": list(self.sparse_skipped),
            "untracked_omitted": self.untracked_omitted,
            "current_files": self.current_files,
            "current_bytes": self.current_bytes,
            "target_files": self.target_files,
            "target_bytes": self.target_bytes,
        }


def _tree_entry_sizes(root: Path, tree: str, *, prefix: str = "") -> dict[str, int]:
    args = ["ls-tree", "-r", "-l", "-z"]
    if prefix:
        args.append("--full-name")
    proc = gc._run_git(root, *args, tree)
    if proc.returncode != 0:
        return {}
    out: dict[str, int] = {}
    for item in proc.stdout.split(b"\0"):
        if not item:
            continue
        meta, _, raw_path = item.partition(b"\t")
        parts = meta.split()
        if len(parts) < 4:
            continue
        if parts[0].decode("ascii", errors="replace") not in ("100644", "100755"):
            continue
        try:
            size = int(parts[3])
        except ValueError:
            continue
        path = os.fsdecode(raw_path).replace(os.sep, "/")
        if prefix:
            if not path.startswith(prefix):
                continue
            path = path[len(prefix):]
        out[path] = size
    return out


def _store_bytes(store_root: Path, digests: Iterable[str]) -> int:
    total = 0
    for digest in digests:
        try:
            total += (Path(store_root) / digest[:2] / digest[2:]).stat().st_size
        except OSError:
            continue
    return total


def preview_diff(
    root: Path,
    *,
    commit_sha: str,
    untracked: Mapping[str, str] | None,
    state_dir: Path,
    session_id: str = "",
    settings: Mapping[str, object] | None = None,
    expected_files: int | None = None,
    backend: str = "",
    repo_key: str = "",
    raw_files: Mapping[str, str] | None = None,
) -> PreviewResult:
    root = Path(root)
    commit = (commit_sha or "").strip().lower()
    if not _SHA_RE.match(commit):
        raise gc.GitError(f"invalid commit sha: {commit_sha!r}")

    shadow_root = cs.shadow_git_dir(root, state_dir)
    try:
        layout = gc.resolve_layout(root)
        current_is_git = True
    except gc.GitError:
        current_is_git = False

    if backend == "plain":
        git_root, prefix, plain = shadow_root, "", True
    elif backend == "git":
        if not current_is_git:
            raise gc.GitError("checkpoint repository not found: this directory is no longer a git work tree")
        if repo_key:
            try:
                _, cur_key = cs._repo_identity(
                    root, plain=False, state_dir=state_dir, index_file=Path(state_dir) / "preview.idx"
                )
            except Exception:  # noqa: BLE001 — 计算不出来就不做这项阻断
                cur_key = ""
            if cur_key and cur_key != repo_key:
                raise gc.GitError(
                    "checkpoint belongs to a different repository (project was moved or re-initialized)"
                )
        git_root, prefix, plain = root, layout.prefix, False
    elif current_is_git:
        git_root, prefix, plain = root, layout.prefix, False
    else:
        git_root, prefix, plain = shadow_root, "", True
        if not git_root.exists():
            raise gc.GitError("checkpoint repository not found for this project")

    if plain and backend == "plain" and not (shadow_root / "HEAD").exists():
        tree = ""
        proc = None
    else:
        proc = gc._run_git(git_root, "rev-parse", "--verify", "--quiet", f"{commit}^{{commit}}")
    if proc is not None and proc.returncode != 0 and not backend and (shadow_root / "HEAD").exists():
        shadow_probe = gc._run_git(
            shadow_root, "rev-parse", "--verify", "--quiet", f"{commit}^{{commit}}"
        )
        if shadow_probe.returncode == 0:
            git_root, prefix, plain = shadow_root, "", True
            proc = shadow_probe
    if proc is not None and proc.returncode != 0:
        raise gc.GitError(
            f"checkpoint commit not found in this repository: {commit_sha}"
        )
    if plain and expected_files and len(untracked or {}) < expected_files:
        raise gc.GitError(
            f"checkpoint file manifest is incomplete: {len(untracked or {})} of "
            f"{expected_files} files known; preview would be inaccurate"
        )
    tree = gc._must(
        gc._run_git(git_root, "rev-parse", "--verify", f"{commit}^{{tree}}"), "rev-parse tree"
    ).decode("ascii").strip()

    workdir = Path(tempfile.mkdtemp(prefix="chiron-preview-"))
    try:
        if plain:
            manifest, _, _, current_total = cs._plain_manifest(
                root, limits=gc.Limits.resolve(settings), store=None
            )
            current = gc.Snapshot(tree="", untracked=manifest)
            current_files = len(manifest)
            current_bytes = current_total
            target_paths: frozenset[str] = frozenset()
            target_special: frozenset[str] = frozenset()
            target_sizes: dict[str, int] = {}
        else:
            current = gc.snapshot(
                root,
                index_file=workdir / "preview.idx",
                store_root=workdir / "untracked",
                settings=settings,
            )
            current_files = len(current.tree_paths) + len(current.untracked)
            current_bytes = sum(
                _tree_entry_sizes(root, current.tree, prefix=prefix).values()
            ) + _store_bytes(workdir / "untracked", current.untracked.values())
            target_paths, target_special = gc._tree_entries(root, tree, prefix=prefix)
            target_sizes = _tree_entry_sizes(root, tree, prefix=prefix)
        omitted = untracked is None
        target_untracked = dict(current.untracked) if omitted else dict(untracked or {})
        target = gc.Snapshot(
            tree=tree,
            untracked=target_untracked,
            tree_paths=target_paths,
            non_regular=target_special,
        )
        if plain:
            restored: list[str] = []
            added: list[str] = []
            removed: list[str] = []
            protected: list[str] = []
            current_files_map = dict(current.untracked)
            for rel, digest in dict(target.untracked).items():
                if rel not in current_files_map:
                    added.append(rel)
                elif current_files_map[rel] != digest:
                    restored.append(rel)
            for rel in current_files_map:
                if rel in target.untracked:
                    continue
                if gc._is_excluded(rel, gc.PROTECTED_GLOBS):
                    protected.append(rel)
                else:
                    removed.append(rel)
            plan = gc.DiffPlan(
                restored=tuple(sorted(restored)),
                added=tuple(sorted(added)),
                removed=tuple(sorted(removed)),
                protected_removed=tuple(sorted(protected)),
            )
        else:
            plan = gc.merge_raw_plan(
                root, gc.diff(root, current=current, target=target), raw_files or {}
            )

        sparse_skipped: tuple[str, ...] = ()
        if not plain:
            outside = gc.cone_outside(root, (*plan.restored, *plan.added), prefix=prefix)
            if outside:
                sparse_skipped = tuple(
                    p for p in (*plan.restored, *plan.added) if p in outside
                )
                plan = gc.DiffPlan(
                    restored=tuple(p for p in plan.restored if p not in outside),
                    added=tuple(p for p in plan.added if p not in outside),
                    removed=plan.removed,
                    protected_removed=plan.protected_removed,
                    unsupported=plan.unsupported,
                )

        raw = raw_files or {}
        target_bytes = sum(target_sizes.values()) + (
            0
            if omitted
            else _store_bytes(Path(state_dir) / "untracked", target_untracked.values())
        ) + _store_bytes(Path(state_dir) / "untracked", raw.values())

        return PreviewResult(
            restored=plan.restored,
            added=plan.added,
            removed=plan.removed,
            protected_removed=plan.protected_removed,
            unsupported=plan.unsupported,
            sparse_skipped=sparse_skipped,
            untracked_omitted=omitted,
            current_files=current_files,
            current_bytes=current_bytes,
            target_files=len(target_paths) + (0 if omitted else len(target_untracked)) + len(raw),
            target_bytes=target_bytes,
        )
    finally:
        shutil.rmtree(workdir, ignore_errors=True)



_DIGEST_RE = re.compile(r"^[0-9a-f]{2}/[0-9a-f]{62}$")

_DEFAULT_RETENTION_DAYS = 90
_MAX_RETENTION_DAYS = 3650
_MIN_UNREFERENCED_AGE_SECONDS = 3600


def clamp_retention_days(value: object) -> int:
    if not isinstance(value, (str, int, float)):
        return _DEFAULT_RETENTION_DAYS
    try:
        days = int(value)
    except (TypeError, ValueError):
        return _DEFAULT_RETENTION_DAYS
    if days < 0:
        return _DEFAULT_RETENTION_DAYS
    return min(days, _MAX_RETENTION_DAYS)


@dataclass(frozen=True)
class RefScan:

    refs: int = 0
    sessions: tuple[str, ...] = ()
    commits: int = 0
    tree_paths: int = 0
    dangling: tuple[str, ...] = ()


def scan_checkpoint_refs(
    roots: Sequence[Path],
    *,
    index_file: Path | None = None,
) -> RefScan:
    prefix = "refs/chiron/checkpoints/"
    sessions: set[str] = set()
    commits: set[str] = set()
    paths: set[str] = set()
    dangling: list[str] = []
    ref_count = 0
    for raw_root in roots:
        root = Path(raw_root)
        if not root.is_dir():
            continue
        try:
            layout = gc.resolve_layout(root)
        except gc.GitError:
            continue
        proc = gc._run_git(
            root,
            "for-each-ref",
            "--format=%(refname) %(objectname)",
            prefix,
            env=gc._git_env(index_file),
        )
        if proc.returncode != 0:
            continue
        for line in proc.stdout.decode("utf-8", errors="replace").splitlines():
            name, _, sha = line.strip().partition(" ")
            if not name.startswith(prefix) or not sha:
                continue
            ref_count += 1
            tail = name[len(prefix):]
            session = tail.split("/", 1)[0]
            if session:
                sessions.add(session)
            exist = gc._run_git(root, "cat-file", "-e", f"{sha}^{{commit}}")
            if exist.returncode != 0:
                dangling.append(name)
                continue
            commits.add(sha)
            tree_paths, _special = gc._tree_entries(
                root, f"{sha}^{{tree}}", prefix=layout.prefix
            )
            paths.update(tree_paths)
    return RefScan(
        refs=ref_count,
        sessions=tuple(sorted(sessions)),
        commits=len(commits),
        tree_paths=len(paths),
        dangling=tuple(dangling),
    )


@dataclass(frozen=True)
class StoreFile:
    digest: str
    path: Path
    size: int
    mtime: float


def iter_store_files(store_root: Path) -> list[StoreFile]:
    root = Path(store_root)
    out: list[StoreFile] = []
    if not root.is_dir():
        return out
    try:
        shards = [d for d in root.iterdir() if d.is_dir()]
    except OSError:
        return out
    for shard in shards:
        name = shard.name
        if len(name) != 2:
            continue
        try:
            files = [f for f in shard.iterdir() if f.is_file()]
        except OSError:
            continue
        for f in files:
            rel = f"{name}/{f.name}"
            if not _DIGEST_RE.match(rel):
                continue
            try:
                st = f.stat()
            except OSError:
                continue
            out.append(StoreFile(digest=name + f.name, path=f, size=st.st_size, mtime=st.st_mtime))
    out.sort(key=lambda item: item.digest)
    return out


@dataclass(frozen=True)
class GcReport:

    scanned: int = 0
    referenced: int = 0
    deleted: int = 0
    freed_bytes: int = 0
    dry_run: bool = True
    expired: int = 0
    orphan: int = 0
    kept_young: int = 0
    store_files: int = 0
    store_bytes: int = 0
    refs: int = 0
    commits: int = 0
    tree_paths: int = 0
    dangling_refs: tuple[str, ...] = ()
    failed: tuple[tuple[str, str], ...] = ()
    planned: tuple[str, ...] = ()

    def as_dict(self) -> dict[str, object]:
        return {
            "scanned": self.scanned,
            "referenced": self.referenced,
            "deleted": self.deleted,
            "freed_bytes": self.freed_bytes,
            "dry_run": self.dry_run,
            "expired": self.expired,
            "orphan": self.orphan,
            "kept_young": self.kept_young,
            "store_files": self.store_files,
            "store_bytes": self.store_bytes,
            "refs": self.refs,
            "commits": self.commits,
            "tree_paths": self.tree_paths,
            "dangling_refs": list(self.dangling_refs),
            "failed": [{"path": p, "error": e} for p, e in self.failed],
            "planned": list(self.planned),
        }


@dataclass
class _Candidates:
    expired: list[StoreFile] = field(default_factory=list)
    kept_young: int = 0


def gc_plan(
    store_root: Path,
    *,
    referenced: Iterable[str],
    manifest_digests: Iterable[str] | None = None,
    retention_days: int = _DEFAULT_RETENTION_DAYS,
    now: float | None = None,
) -> _Candidates:
    live = {d for d in referenced if d}
    all_manifest = {d for d in (manifest_digests or ()) if d}
    cutoff = (now if now is not None else time.time()) - (
        clamp_retention_days(retention_days) * 86400
    )
    out = _Candidates()
    current = now if now is not None else time.time()
    floor_cutoff = current - _MIN_UNREFERENCED_AGE_SECONDS
    for item in iter_store_files(store_root):
        if item.digest in live:
            continue
        if item.mtime >= cutoff or item.mtime >= floor_cutoff:
            out.kept_young += 1
            continue
        out.expired.append(item)
    _ = all_manifest
    return out



_PATCH_SHA_RE = re.compile(r"^[0-9a-f]{64}$")


def patch_dir(patch_root: Path, checkpoint_id: str) -> Path:
    safe = re.sub(r"[^0-9a-zA-Z_-]", "", checkpoint_id or "")[:64]
    if not safe:
        raise gc.GitError("invalid checkpoint id for patch store")
    return Path(patch_root) / safe


def put_patch(patch_root: Path, checkpoint_id: str, data: bytes) -> str:
    if not data:
        return ""
    digest = hashlib.sha256(data).hexdigest()
    folder = patch_dir(patch_root, checkpoint_id)
    folder.mkdir(parents=True, exist_ok=True)
    dest = folder / digest
    if dest.exists():
        return digest
    tmp = folder / (digest + ".tmp")
    try:
        tmp.write_bytes(data)
        os.replace(tmp, dest)
    finally:
        try:
            tmp.unlink()
        except OSError:
            pass
    return digest


def get_patch(patch_root: Path, checkpoint_id: str, sha: str) -> bytes | None:
    digest = (sha or "").strip().lower()
    if not _PATCH_SHA_RE.match(digest):
        return None
    try:
        return (patch_dir(patch_root, checkpoint_id) / digest).read_bytes()
    except OSError:
        return None


def gc_patches(
    patch_root: Path,
    *,
    retention_days: int = 30,
    dry_run: bool = True,
    now: float | None = None,
) -> dict[str, int]:
    root = Path(patch_root)
    if not root.is_dir():
        return {"scanned": 0, "deleted": 0, "freed_bytes": 0}
    cutoff = (now if now is not None else time.time()) - max(0, retention_days) * 86400
    scanned = deleted = freed = 0
    for path in root.rglob("*"):
        if not path.is_file():
            continue
        scanned += 1
        try:
            stat_result = path.stat()
        except OSError:
            continue
        if stat_result.st_mtime >= cutoff:
            continue
        freed += stat_result.st_size
        if dry_run:
            continue
        try:
            path.unlink()
            deleted += 1
        except OSError:
            continue
    if not dry_run:
        for folder in sorted(root.rglob("*"), key=lambda p: len(p.parts), reverse=True):
            if folder.is_dir():
                try:
                    folder.rmdir()
                except OSError:
                    pass
    return {"scanned": scanned, "deleted": deleted, "freed_bytes": freed}


def gc_execute(
    store_root: Path,
    *,
    roots: Sequence[Path],
    referenced: Iterable[str],
    manifest_digests: Iterable[str] | None = None,
    retention_days: int = _DEFAULT_RETENTION_DAYS,
    dry_run: bool = True,
    now: float | None = None,
) -> GcReport:
    store_root = Path(store_root)
    live = {d for d in referenced if d}
    all_manifest = {d for d in (manifest_digests or ()) if d}
    scan = scan_checkpoint_refs(roots)
    files = iter_store_files(store_root)
    store_bytes = sum(f.size for f in files)
    plan = gc_plan(
        store_root,
        referenced=live,
        manifest_digests=all_manifest,
        retention_days=retention_days,
        now=now,
    )

    orphan_count = sum(1 for f in plan.expired if f.digest not in all_manifest)
    expired = plan.expired
    deleted = 0
    freed = 0
    failed: list[tuple[str, str]] = []

    if not dry_run:
        for item in expired:
            try:
                item.path.unlink()
            except FileNotFoundError:
                continue
            except OSError as exc:
                failed.append((item.digest, str(exc)))
                continue
            deleted += 1
            freed += item.size
        _prune_shard_dirs(store_root)
    else:
        freed = sum(f.size for f in expired)

    return GcReport(
        scanned=scan.refs,
        referenced=len(live),
        deleted=deleted if not dry_run else len(expired),
        freed_bytes=freed,
        dry_run=dry_run,
        expired=len(expired),
        orphan=orphan_count,
        kept_young=plan.kept_young,
        store_files=len(files),
        store_bytes=store_bytes,
        refs=scan.refs,
        commits=scan.commits,
        tree_paths=scan.tree_paths,
        dangling_refs=scan.dangling,
        failed=tuple(failed),
        planned=tuple(f.digest for f in expired[:200]),
    )


def prune_orphan_refs(
    roots: Sequence[Path],
    *,
    live_keys: set[tuple[str, int, str]],
    older_than_days: int = 7,
    dry_run: bool = True,
    now: float | None = None,
    assume_repo: bool = False,
) -> tuple[list[str], list[str]]:
    cutoff = (now if now is not None else time.time()) - older_than_days * 86400
    planned: list[str] = []
    deleted: list[str] = []
    for raw_root in roots:
        root = Path(raw_root)
        if not root.is_dir():
            continue
        if not assume_repo:
            try:
                gc.resolve_layout(root)
            except gc.GitError:
                continue
        proc = gc._run_git(
            root,
            "for-each-ref",
            "--format=%(refname) %(committerdate:unix)",
            "refs/chiron/checkpoints/",
        )
        if proc.returncode != 0:
            continue
        for line in proc.stdout.decode("utf-8", errors="replace").splitlines():
            name, _, raw_ts = line.strip().partition(" ")
            tail = name[len("refs/chiron/checkpoints/"):] if name.startswith("refs/chiron/checkpoints/") else ""
            if not tail:
                continue
            session, _, leaf = tail.rpartition("/")
            seq_text, _, kind = leaf.partition("-")
            if not session or not seq_text.isdigit() or not kind:
                continue
            try:
                ts = int(raw_ts)
            except ValueError:
                ts = 0
            if (session, int(seq_text), kind) in live_keys:
                continue
            if ts and ts > cutoff:
                continue
            planned.append(name)
            if dry_run:
                continue
            proc_del = gc._run_git(root, "update-ref", "-d", name)
            if proc_del.returncode == 0:
                deleted.append(name)
    return planned, deleted


def _prune_shard_dirs(store_root: Path) -> None:
    root = Path(store_root)
    try:
        shards = [d for d in root.iterdir() if d.is_dir() and len(d.name) == 2]
    except OSError:
        return
    for shard in shards:
        try:
            shard.rmdir()
        except OSError:
            continue
