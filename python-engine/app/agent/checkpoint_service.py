from __future__ import annotations

import hashlib
import json
import logging
import os
import shutil
import stat
import tempfile
from collections.abc import Mapping, Sequence
from dataclasses import dataclass, field
from pathlib import Path

from app.agent import git_checkpoint as gc

logger = logging.getLogger(__name__)


class BranchChangedError(RuntimeError):
    pass


class TrackedBlacklistedError(RuntimeError):

    def __init__(self, paths: list[str]) -> None:
        preview = ", ".join(paths[:20])
        if len(paths) > 20:
            preview += f" ... (+{len(paths) - 20})"
        super().__init__(
            "已跟踪文件命中检查点黑名单，已停止建点；请先取消跟踪并加入忽略规则，"
            f"或移出项目：{preview}"
        )
        self.paths = paths


@dataclass(frozen=True)
class CheckpointRecord:

    seq: int
    kind: str
    commit_sha: str
    tree_sha: str
    parent_sha: str | None
    head_sha: str | None
    ref_name: str
    file_count: int
    skipped_count: int
    untracked_count: int
    state: str = "ok"
    branch_name: str = ""
    backend: str = ""
    repo_key: str = ""
    byte_size: int = 0
    untracked_sizes: tuple[tuple[str, int], ...] = ()
    raw_files: tuple[tuple[str, str, str, int], ...] = ()
    trigger: str = ""
    head_before: str = ""
    head_after: str = ""
    branch_before: str = ""
    branch_after: str = ""
    branch_changed: bool = False
    exactness: str = "code"
    git_config: dict[str, str] = field(default_factory=dict)
    fs_metadata: tuple[tuple[str, str, int, int, int | None, str, str, str], ...] = ()
    error: str = ""
    error_code: str = ""
    untracked: tuple[tuple[str, str], ...] = ()

    @property
    def succeeded(self) -> bool:
        return self.state == "ok"


def _classify_error(exc: BaseException) -> str:

    if isinstance(exc, BranchChangedError):
        return "branch_changed"
    if isinstance(exc, TrackedBlacklistedError):
        return "tracked_blacklisted"
    if isinstance(exc, gc.GitError):
        return "git"
    if isinstance(exc, OSError):
        return "io"
    return "unknown"


_SETTINGS_CACHE_DIR = "project-settings"


def _settings_cache_path(root: Path, state_dir: Path) -> Path:
    digest = hashlib.sha256(str(Path(root).resolve()).encode("utf-8", errors="replace"))
    return Path(state_dir) / _SETTINGS_CACHE_DIR / (digest.hexdigest()[:32] + ".json")


def cached_project_settings(root: Path, state_dir: Path) -> dict[str, object]:
    import json

    path = _settings_cache_path(root, state_dir)
    try:
        raw = path.read_text(encoding="utf-8")
        data = json.loads(raw)
    except (OSError, ValueError):
        return {}
    return data if isinstance(data, dict) else {}


async def cache_project_settings(session_id: str, root: Path, state_dir: Path) -> None:
    import json

    from app.db_client import get_db_client

    try:
        row = await get_db_client().fetch_one(
            """SELECT w.root_path,
                      COALESCE(s.extra_blacklist, '[]'::jsonb)::text AS extra_blacklist,
                      COALESCE(s.metadata_tier, 1) AS metadata_tier,
                      COALESCE(s.trust_filters, false) AS trust_filters
                 FROM session_map_nodes n
                 JOIN session_map_workspaces w ON w.id = n.workspace_id
                 LEFT JOIN project_checkpoint_settings s ON s.workspace_id = w.id
                WHERE n.session_id = $1 AND n.edge_kind = 'project'
                LIMIT 1""",
            [session_id],
        )
    except Exception as exc:  # noqa: BLE001 — 缓存失败不影响检查点
        logger.warning("checkpoint settings cache lookup failed session=%s: %s", session_id, exc)
        return
    if not row:
        return
    raw_list = row.get("extra_blacklist")
    blacklist: list[str] = []
    if isinstance(raw_list, str) and raw_list:
        try:
            parsed = json.loads(raw_list)
            if isinstance(parsed, list):
                blacklist = [str(x) for x in parsed if str(x).strip()]
        except ValueError:
            blacklist = []
    payload = {
        "extra_blacklist": blacklist,
        "metadata_tier": int(row.get("metadata_tier") or 1),
        "trust_filters": bool(row.get("trust_filters")),
    }
    path = _settings_cache_path(root, state_dir)
    try:
        path.parent.mkdir(parents=True, exist_ok=True)
        tmp = path.with_suffix(".tmp")
        tmp.write_text(json.dumps(payload, ensure_ascii=False), encoding="utf-8")
        os.replace(tmp, path)
    except OSError as exc:
        logger.warning("checkpoint settings cache write failed root=%s: %s", root, exc)


def _head_sha(root: Path, index_file: Path) -> str | None:
    try:
        proc = gc._run_git(root, "rev-parse", "--verify", "--quiet", "HEAD", env=gc._git_env(index_file))
        if proc.returncode != 0:
            return None
        sha = proc.stdout.decode("ascii", errors="replace").strip()
        return sha or None
    except (OSError, ValueError):
        return None


def _current_branch(root: Path, index_file: Path) -> str:
    try:
        proc = gc._run_git(
            root, "rev-parse", "--abbrev-ref", "HEAD", env=gc._git_env(index_file)
        )
        if proc.returncode != 0:
            return ""
        name = proc.stdout.decode("utf-8", errors="replace").strip()
        return "" if not name or name == "HEAD" else name
    except (OSError, ValueError):
        return ""


def _repo_identity(root: Path, *, plain: bool, state_dir: Path, index_file: Path) -> tuple[str, str]:
    if plain:
        shadow = shadow_git_dir(root, state_dir)
        return "plain", hashlib.sha256(os.fsencode(str(shadow.resolve()))).hexdigest()
    try:
        proc = gc._run_git(root, "rev-parse", "--git-common-dir", env=gc._git_env(index_file))
        raw = proc.stdout.decode("utf-8", errors="replace").strip()
        if proc.returncode != 0 or not raw:
            return "git", ""
        common = Path(raw)
        if not common.is_absolute():
            common = (Path(root) / common).resolve()
        return "git", hashlib.sha256(os.fsencode(str(common))).hexdigest()
    except (OSError, ValueError):
        return "git", ""


def _manifest_sizes(root: Path, untracked: Mapping[str, str]) -> tuple[tuple[str, int], ...]:
    out: list[tuple[str, int]] = []
    for path in untracked:
        try:
            out.append((path, (Path(root) / path).stat().st_size))
        except OSError:
            out.append((path, 0))
    return tuple(sorted(out))


def _sensitive_paths(root: Path, tree: str, prefix: str) -> tuple[dict[str, str], dict[str, str]]:
    import os as _os

    try:
        paths = sorted(gc._tree_entries(root, tree, prefix=prefix)[0])
    except Exception:  # noqa: BLE001
        return {}, {}
    if not paths:
        return {}, {}
    env = gc._git_env()
    env["GIT_ATTR_SOURCE"] = tree
    payload = b"".join(_os.fsencode(p) + b"\0" for p in paths)
    proc = gc._run_git(
        root, "check-attr", "-z", "--stdin",
        "filter", "working-tree-encoding", "ident",
        env=env, stdin=payload,
    )
    if proc.returncode != 0:
        return {}, {}
    fields = [f for f in proc.stdout.split(b"\0")]
    sensitive: dict[str, str] = {}
    for i in range(0, len(fields) - 2, 3):
        path = _os.fsdecode(fields[i]).replace(_os.sep, "/")
        attr = fields[i + 1].decode("ascii", errors="replace")
        value = _os.fsdecode(fields[i + 2])
        if value in ("", "unspecified", "unset", "false"):
            continue
        if attr in ("filter", "working-tree-encoding"):
            sensitive[path] = value
        elif attr == "ident" and value == "set":
            sensitive[path] = "ident"
    modes = gc._tree_modes(root, tree, prefix=prefix)
    return sensitive, modes


def _capture_raw(
    root: Path,
    tree: str,
    *,
    prefix: str,
    store_root: Path,
    settings: Mapping[str, object] | None,
) -> tuple[tuple[tuple[str, str, str, int], ...], int]:
    sensitive, modes = _sensitive_paths(root, tree, prefix)
    if not sensitive:
        return (), 0
    store = gc.UntrackedStore(Path(store_root))
    limits = gc.Limits.resolve(settings)
    out: list[tuple[str, str, str, int]] = []
    total = 0
    for path in sorted(sensitive):
        full = Path(root) / path
        try:
            if not full.is_file():
                continue
            size = full.stat().st_size
            if size > limits.max_file_bytes or total + size > limits.max_checkpoint_bytes:
                continue
            data = full.read_bytes()
        except OSError:
            continue
        if data.startswith(b"version https://git-lfs.github.com/spec/"):
            continue
        digest = store.put(data)
        out.append((path, digest, modes.get(path, "100644"), size))
        total += size
    return tuple(out), total


def shadow_git_dir(root: Path, state_dir: Path) -> Path:
    key = hashlib.sha256(os.fsencode(str(Path(root).resolve()))).hexdigest()
    return Path(state_dir) / "shadow" / key


def _plain_manifest(
    root: Path,
    *,
    limits: gc.Limits,
    store: gc.UntrackedStore | None = None,
) -> tuple[dict[str, str], int, int, int]:
    root = Path(root)
    manifest: dict[str, str] = {}
    skipped_secrets = skipped_oversized = total = 0
    for dirpath, dirnames, filenames in os.walk(root, topdown=True, followlinks=False):
        current = Path(dirpath)
        kept: list[str] = []
        for name in dirnames:
            child = current / name
            rel = child.relative_to(root).as_posix()
            if child.is_symlink() or gc._is_junction(child) or gc._is_excluded(f"{rel}/.chiron-probe", gc.NOISE_GLOBS + gc.CHECKPOINT_BLACKLIST_GLOBS):
                continue
            kept.append(name)
        dirnames[:] = kept
        for name in filenames:
            path = current / name
            rel = path.relative_to(root).as_posix()
            if len(os.fsencode(rel)) > gc.MAX_CHECKPOINT_PATH_BYTES:
                skipped_oversized += 1
                continue
            if path.is_symlink() or not path.is_file():
                continue
            if gc._is_excluded(rel, gc.SECRET_GLOBS):
                skipped_secrets += 1
                continue
            if rel == ".git" or gc._is_excluded(rel, gc.NOISE_GLOBS + gc.CHECKPOINT_BLACKLIST_GLOBS):
                continue
            try:
                size = path.stat().st_size
                if size > limits.max_file_bytes or total + size > limits.max_checkpoint_bytes:
                    skipped_oversized += 1
                    continue
                data = path.read_bytes()
                if len(data) > limits.max_file_bytes or total + len(data) > limits.max_checkpoint_bytes:
                    skipped_oversized += 1
                    continue
            except OSError:
                skipped_oversized += 1
                continue
            total += len(data)
            manifest[rel] = store.put(data) if store is not None else hashlib.sha256(data).hexdigest()
    return manifest, skipped_secrets, skipped_oversized, total


def _ensure_shadow_tree(root: Path, git_dir: Path, index_file: Path) -> str:
    if not (git_dir / "HEAD").exists():
        git_dir.parent.mkdir(parents=True, exist_ok=True)
        gc._must(
            gc._run_git(root, "init", "--bare", "-q", "--template=", str(git_dir)),
            "git init shadow",
        )
    index_file.parent.mkdir(parents=True, exist_ok=True)
    env = gc._git_env(index_file)
    gc._must(gc._run_git(git_dir, "read-tree", "--empty", env=env), "read-tree empty shadow")
    return gc._must(gc._run_git(git_dir, "write-tree", env=env), "write-tree empty shadow").decode(
        "ascii"
    ).strip()


def _next_shadow_seq(git_dir: Path, session_id: str) -> int:
    prefix = gc.checkpoint_ref_prefix(session_id)
    proc = gc._run_git(git_dir, "for-each-ref", "--format=%(refname)", prefix)
    if proc.returncode != 0:
        raise gc.GitError("cannot list shadow checkpoint refs: " + proc.stderr.decode(errors="replace"))
    best = 0
    for ref in proc.stdout.decode("utf-8", errors="replace").splitlines():
        tail = ref[len(prefix):] if ref.startswith(prefix) else ""
        head, _, _ = tail.partition("-")
        if head.isdigit():
            best = max(best, int(head))
    return best + 1


def _normal_manifest_path(path: str) -> str:
    text = str(path).replace("\\", "/").strip()
    parts = text.split("/")
    if (
        not text
        or text.startswith("/")
        or (len(text) > 1 and text[1] == ":")
        or any(part in {"", ".", ".."} for part in parts)
    ):
        raise gc.GitError(f"invalid checkpoint path: {path!r}")
    return text


def _plain_destination(root: Path, rel: str) -> Path:
    root_real = Path(root).resolve()
    parts = rel.split("/")
    current = root_real
    for part in parts[:-1]:
        current = current / part
        if current.is_symlink():
            raise gc.GitError(f"restore path escapes project root through symlink: {rel}")
        current.mkdir(exist_ok=True)
        if not current.resolve().is_relative_to(root_real):
            raise gc.GitError(f"restore path escapes project root: {rel}")
    dest = current / parts[-1]
    if not dest.parent.resolve().is_relative_to(root_real):
        raise gc.GitError(f"restore path escapes project root: {rel}")
    return dest


def _plain_delete_target(root: Path, rel: str) -> Path:
    rel = _normal_manifest_path(rel)
    root_real = Path(root).resolve()
    parts = rel.split("/")
    current = root_real
    for part in parts[:-1]:
        current = current / part
        if current.is_symlink() or gc._is_junction(current):
            raise gc.GitError(f"delete path escapes project root through symlink: {rel}")
        if not current.exists():
            raise FileNotFoundError(rel)
        if not current.is_dir():
            raise gc.GitError(f"delete parent is not a directory: {rel}")
    dest = current / parts[-1]
    if not dest.parent.resolve().is_relative_to(root_real):
        raise gc.GitError(f"delete path escapes project root: {rel}")
    return dest


def restore_plain_directory(
    root: Path,
    *,
    manifest: Mapping[str, str],
    store_root: Path,
    paths: Sequence[str] | None = None,
    allow_delete: bool = False,
    fs_metadata: Sequence[gc.FsMetadata] = (),
    precheck: bool = False,
) -> gc.RestoreResult:
    root = Path(root)
    store = gc.UntrackedStore(Path(store_root))
    target = {_normal_manifest_path(path): str(digest) for path, digest in manifest.items() if str(digest)}
    current, _, _, _ = _plain_manifest(root, limits=gc.Limits.resolve(), store=None)
    wanted = set(paths) if paths is not None else None

    removed: list[str] = []
    protected: list[str] = []
    for rel in current.keys() - target.keys():
        if gc._is_excluded(rel, gc.PROTECTED_GLOBS):
            protected.append(rel)
        else:
            removed.append(rel)

    todo = sorted(
        rel
        for rel, digest in target.items()
        if (wanted is None or rel in wanted) and current.get(rel) != digest
    )
    verdicts: tuple[gc.PathVerdict, ...] = ()
    coverage: gc.CoverageLevel = gc.COVERAGE_NONE
    if precheck:
        verdicts = gc.precheck_manifest(target, current, paths=todo)
        coverage = gc.precheck_coverage(verdicts)
    written: list[str] = []
    added: list[str] = []
    failed: list[tuple[str, str]] = []
    stage = Path(tempfile.mkdtemp(prefix="chiron-restore-plain-"))
    staged: list[tuple[str, Path, bool]] = []
    try:
        for i, rel in enumerate(todo):
            try:
                blob = store.get(target[rel])
                staged_path = stage / f"{i}.bin"
                staged_path.write_bytes(blob)
                staged.append((rel, staged_path, rel in current))
            except (gc.GitError, OSError) as exc:
                failed.append((rel, str(exc)))
        for rel, staged_blob, existed in staged:
            try:
                dest = _plain_destination(root, rel)
                fd, tmp_name = tempfile.mkstemp(dir=str(dest.parent), prefix=".chiron-restore-")
                try:
                    with os.fdopen(fd, "wb") as fh:
                        fh.write(staged_blob.read_bytes())
                    mode = stat.S_IMODE(dest.stat().st_mode) if dest.is_file() else 0o644
                    os.chmod(tmp_name, mode)
                    if dest.is_file():
                        try:
                            os.chmod(dest, mode | stat.S_IWRITE)
                        except OSError:
                            pass
                    os.replace(tmp_name, dest)
                except BaseException:
                    try:
                        os.unlink(tmp_name)
                    except OSError:
                        pass
                    raise
                (written if existed else added).append(rel)
            except (OSError, gc.GitError) as exc:
                failed.append((rel, str(exc)))
    finally:
        shutil.rmtree(stage, ignore_errors=True)

    deleted: list[str] = []
    skipped: list[str] = []
    if allow_delete:
        for rel in sorted(removed):
            if wanted is not None and rel not in wanted:
                continue
            try:
                _plain_delete_target(root, rel).unlink()
                deleted.append(rel)
            except FileNotFoundError:
                continue
            except (OSError, gc.GitError) as exc:
                failed.append((rel, str(exc)))
        pruned = gc._prune_empty_dirs(root, deleted)
    else:
        skipped = sorted(rel for rel in removed if wanted is None or rel in wanted)
        pruned = []

    metadata_dirs, metadata_failed = gc.apply_fs_metadata(
        root,
        fs_metadata,
        store=store,
        affected=set(written) | set(added),
    )

    return gc.RestoreResult(
        written=tuple(written),
        added=tuple(added),
        deleted=tuple(deleted),
        pruned_dirs=tuple(pruned),
        failed=tuple(failed),
        skipped_removed=tuple(skipped),
        protected_removed=tuple(sorted(protected)),
        metadata_dirs=tuple(metadata_dirs),
        metadata_failed=tuple(metadata_failed),
        verdicts=verdicts,
        coverage=coverage,
    )




def begin_restore_intent(
    state_dir: Path,
    *,
    checkpoint_id: str | None = None,
    started_head: str = "",
    root: Path | str = "",
    target_tree: str = "",
) -> gc.RestoreIntent | None:
    try:
        return gc.begin_restore_intent(
            state_dir,
            checkpoint_id=checkpoint_id,
            started_head=started_head,
            root=root,
            target_tree=target_tree,
        )
    except OSError as exc:
        logger.warning("restore intent write failed state_dir=%s: %s", state_dir, exc)
        return None


def finish_restore_intent(state_dir: Path) -> bool:
    try:
        return gc.finish_restore_intent(state_dir)
    except OSError as exc:
        logger.warning("restore intent cleanup failed state_dir=%s: %s", state_dir, exc)
        return False


def pending_restore_intent(state_dir: Path) -> gc.RestoreIntent | None:
    return gc.pending_restore_intent(state_dir)


def create_checkpoint(
    root: Path,
    *,
    session_id: str,
    seq: int,
    kind: str,
    state_dir: Path,
    parent_sha: str | None = None,
    settings: Mapping[str, object] | None = None,
) -> CheckpointRecord | None:
    rec = attempt_checkpoint(
        root,
        session_id=session_id,
        seq=seq,
        kind=kind,
        state_dir=state_dir,
        parent_sha=parent_sha,
        settings=settings,
    )
    return rec if rec is not None and rec.succeeded else None


def attempt_checkpoint(
    root: Path,
    *,
    session_id: str,
    seq: int,
    kind: str,
    state_dir: Path,
    parent_sha: str | None = None,
    settings: Mapping[str, object] | None = None,
) -> CheckpointRecord | None:
    if not session_id:
        logger.warning("checkpoint skipped: empty session_id")
        return None

    index_file = state_dir / f"snap-{session_id}.idx"
    store_root = state_dir / "untracked"
    branch_name = ""
    backend = ""
    repo_key = ""
    byte_size = 0
    untracked_sizes: tuple[tuple[str, int], ...] = ()
    raw_files: tuple[tuple[str, str, str, int], ...] = ()
    exactness = "code"
    git_config: dict[str, str] = {}
    head_before = ""
    head_after = ""
    branch_before = ""
    branch_after = ""
    branch_changed = False
    trigger = kind
    fs_metadata: tuple[tuple[str, str, int, int, int | None, str, str, str], ...] = ()

    cached = cached_project_settings(root, state_dir)
    raw_blacklist = cached.get("extra_blacklist") or []
    if not isinstance(raw_blacklist, (list, tuple)):
        raw_blacklist = []
    extra_blacklist = [
        str(item) for item in raw_blacklist if str(item).strip()
    ]
    try:
        metadata_tier = int(str(cached.get("metadata_tier") or 1))
    except (TypeError, ValueError):
        metadata_tier = 1
    effective_settings: Mapping[str, object] = {
        **(settings or {}),
        "extra_blacklist": extra_blacklist,
    }

    try:
        state_dir.mkdir(parents=True, exist_ok=True)
        try:
            gc.resolve_layout(root)
            plain = False
        except gc.GitError:
            plain = True
        backend, repo_key = _repo_identity(
            root, plain=plain, state_dir=state_dir, index_file=index_file
        )
        if not plain:
            blocked = gc.tracked_blacklisted(root, extra=extra_blacklist)
            if blocked:
                raise TrackedBlacklistedError(blocked)

        if plain:
            if state_dir.resolve().is_relative_to(Path(root).resolve()):
                raise gc.GitError("checkpoint state directory must be outside the project root")
            git_dir = shadow_git_dir(root, state_dir)
            shadow_index = state_dir / "shadow-index" / f"snap-{session_id}.idx"
            tree = _ensure_shadow_tree(root, git_dir, shadow_index)
            seq = max(seq, _next_shadow_seq(git_dir, session_id))
            manifest, skipped_secrets, skipped_oversized, plain_bytes = _plain_manifest(
                root,
                limits=gc.Limits.resolve(effective_settings),
                store=gc.UntrackedStore(store_root),
            )
            snap = gc.Snapshot(
                tree=tree,
                untracked=manifest,
                skipped_secrets=skipped_secrets,
                skipped_oversized=skipped_oversized,
            )
            head_sha = None
            commit_root = git_dir
            commit_index = shadow_index
            byte_size = plain_bytes
            untracked_sizes = _manifest_sizes(root, manifest)
        else:
            head_before = _head_sha(root, index_file) or ""
            branch_before = _current_branch(root, index_file)
            head_sha = head_before or None
            branch_name = branch_before
            snap = gc.snapshot(
                root,
                index_file=index_file,
                store_root=store_root,
                settings=effective_settings,
            )
            head_after = _head_sha(root, index_file) or ""
            branch_after = _current_branch(root, index_file)
            commit_root = root
            commit_index = index_file
            if head_before != head_after or branch_before != branch_after:
                branch_changed = True
                raise BranchChangedError(
                    "branch/HEAD changed during checkpoint snapshot: "
                    f"{branch_before or 'detached'}@{head_before[:8]} -> "
                    f"{branch_after or 'detached'}@{head_after[:8]}"
                )
            untracked_sizes = _manifest_sizes(root, snap.untracked)
            try:
                prefix = gc.resolve_layout(root).prefix
            except gc.GitError:
                prefix = ""
            raw_files, _raw_bytes = _capture_raw(
                root, snap.tree,
                prefix=prefix,
                store_root=store_root,
                settings=effective_settings,
            )
            if raw_files:
                exactness = "selective"
            git_config = dict(snap.git_config)
            byte_size = gc.tree_size_bytes(root, snap.tree, prefix=prefix) + sum(
                size for _, size in untracked_sizes
            )

        try:
            fs_meta = gc.collect_fs_metadata(
                root,
                snap.paths(),
                tier=metadata_tier,
                store=gc.UntrackedStore(store_root) if metadata_tier >= 3 else None,
                extra_blacklist=extra_blacklist,
            )
            fs_metadata = tuple(
                (
                    item.path,
                    item.kind,
                    item.mode,
                    item.size,
                    item.mtime_ns,
                    item.link_group,
                    item.acl_sha256,
                    json.dumps(
                        [{"name": n, "sha256": h, "size": sz} for n, h, sz in item.ads],
                        ensure_ascii=False,
                    ),
                )
                for item in fs_meta
            )
        except OSError as exc:  # noqa: BLE001 — 元数据是增强项，失败不阻断建点
            logger.warning("checkpoint fs metadata failed root=%s: %s", root, exc)

        if parent_sha is None:
            parent_sha = gc.latest_checkpoint_commit(
                commit_root,
                session_id,
                before_seq=seq,
                index_file=commit_index,
            )

        commit = gc.commit_tree(
            commit_root,
            tree=snap.tree,
            parent=parent_sha,
            message=f"chiron checkpoint {session_id} #{seq} ({kind})",
            head_sha=head_sha,
            index_file=commit_index,
        )
        ref = gc.checkpoint_ref(session_id, seq, kind)
        gc.write_ref(commit_root, ref, commit, index_file=commit_index)
    except Exception as exc:  # noqa: BLE001 — fail-open 是本模块的契约
        logger.warning("checkpoint failed session=%s seq=%s kind=%s: %s", session_id, seq, kind, exc)
        return CheckpointRecord(
            seq=seq,
            kind=kind,
            commit_sha="",
            tree_sha="",
            parent_sha=parent_sha,
            head_sha=None,
            ref_name="",
            file_count=0,
            skipped_count=0,
            untracked_count=0,
            state="failed",
            branch_name=branch_name,
            backend=backend,
            repo_key=repo_key,
            trigger=trigger,
            head_before=head_before,
            head_after=head_after,
            branch_before=branch_before,
            branch_after=branch_after,
            branch_changed=branch_changed,
            error=str(exc)[:500],
            error_code=_classify_error(exc),
        )

    return CheckpointRecord(
        seq=seq,
        kind=kind,
        commit_sha=commit,
        tree_sha=snap.tree,
        parent_sha=parent_sha,
        head_sha=head_sha,
        ref_name=ref,
        file_count=len(snap.untracked) if plain else len(snap.tree_paths),
        skipped_count=snap.skipped_secrets + snap.skipped_oversized,
        untracked_count=len(snap.untracked),
        branch_name=branch_name,
        backend=backend,
        repo_key=repo_key,
        trigger=trigger,
        head_before=head_before,
        head_after=head_after,
        branch_before=branch_before,
        branch_after=branch_after,
        branch_changed=branch_changed,
        byte_size=byte_size,
        untracked_sizes=untracked_sizes,
        raw_files=raw_files,
        exactness=exactness,
        git_config=git_config,
        fs_metadata=fs_metadata,
        untracked=tuple(sorted(snap.untracked.items())),
    )
