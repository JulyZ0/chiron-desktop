from __future__ import annotations

import fnmatch
import hashlib
import json
import logging
import os
import shutil
import stat
import subprocess
import tempfile
import time
from collections.abc import Callable, Iterable, Iterator, Mapping, Sequence
from contextlib import contextmanager
from contextvars import ContextVar
from dataclasses import dataclass, field
from datetime import UTC, datetime
from functools import wraps
from pathlib import Path
from typing import Literal, ParamSpec, TypeVar, cast

logger = logging.getLogger(__name__)


SECRET_GLOBS: tuple[str, ...] = (
    ".env",
    ".env.*",
    "*.env",
    "*.pem",
    "*.key",
    "*.p12",
    "*.pfx",
    "*.keystore",
    "*.jks",
    "*.ppk",
    "id_rsa*",
    "id_dsa*",
    "id_ecdsa*",
    "id_ed25519*",
    ".ssh/**",
    ".aws/**",
    ".gnupg/**",
    ".npmrc",
    ".netrc",
    "credentials*",
    "*.kdbx",
)

NOISE_GLOBS: tuple[str, ...] = (
    ".git/**",
    "node_modules/**",
    "__pycache__/**",
    "*.pyc",
    "*.pyo",
    ".venv/**",
    "venv/**",
    "dist/**",
    "build/**",
    "target/**",
    "out/**",
    ".idea/**",
    ".vscode/**",
    ".pytest_cache/**",
    ".mypy_cache/**",
    ".ruff_cache/**",
    ".next/**",
    ".nuxt/**",
    ".turbo/**",
)

MAX_CHECKPOINT_PATH_BYTES = 1000

EOL_CONFIG_KEYS: tuple[str, ...] = ("core.autocrlf", "core.eol", "core.safecrlf")


def read_eol_config(root: Path) -> dict[str, str]:
    proc = _run_git(root, "config", "--get-regexp", r"^core\.(autocrlf|eol|safecrlf)$")
    if proc.returncode != 0:
        return {}
    out: dict[str, str] = {}
    for raw in proc.stdout.decode("utf-8", errors="replace").splitlines():
        parts = raw.split(None, 1)
        if not parts:
            continue
        key = parts[0].strip()
        value = parts[1].strip() if len(parts) > 1 else ""
        if key in EOL_CONFIG_KEYS and value:
            out[key] = value
    return out


def _config_args(config: Mapping[str, str] | None) -> list[str]:
    args: list[str] = []
    for key in EOL_CONFIG_KEYS:
        value = (config or {}).get(key)
        if value:
            args += ["-c", f"{key}={value}"]
    return args


ALWAYS_TRUSTED_FILTERS: tuple[str, ...] = ("lfs",)

LFS_POINTER_PREFIX = b"version https://git-lfs.github.com/spec/v1"


def configured_filter_drivers(root: Path) -> dict[str, dict[str, str]]:
    proc = _run_git_unchecked(root, "config", "--null", "--list")
    if proc.returncode != 0:
        return {}
    drivers: dict[str, dict[str, str]] = {}
    for entry in proc.stdout.decode("utf-8", errors="replace").split("\0"):
        if not entry:
            continue
        key, separator, value = entry.partition("\n")
        if not separator or not key.lower().startswith("filter."):
            continue
        parts = key.split(".")
        if len(parts) < 3:
            continue
        attribute = parts[-1].lower()
        if attribute not in ("clean", "smudge", "process", "required"):
            continue
        driver = ".".join(parts[1:-1])
        if not driver:
            continue
        drivers.setdefault(driver, {})[attribute] = value
    return drivers


def filter_override_args(
    root: Path, *, trust_all: bool
) -> tuple[tuple[tuple[str, str], ...], list[str]]:
    overrides: list[tuple[str, str]] = []
    neutralized: list[str] = []
    for driver, entries in sorted(configured_filter_drivers(root).items()):
        trusted = trust_all or driver in ALWAYS_TRUSTED_FILTERS
        if trusted:
            for attribute in ("smudge", "process", "required"):
                if attribute in entries:
                    overrides.append((f"filter.{driver}.{attribute}", entries[attribute]))
            continue
        neutralized.append(driver)
        for attribute in ("clean", "smudge", "process"):
            overrides.append((f"filter.{driver}.{attribute}", ""))
        overrides.append((f"filter.{driver}.required", "false"))
    return tuple(overrides), neutralized


def is_lfs_pointer(data: bytes) -> bool:
    return data[:120].startswith(LFS_POINTER_PREFIX)


CHECKPOINT_BLACKLIST_GLOBS: tuple[str, ...] = (
    "*.exe",
    "*.exe~",
    "*.dll",
    "*.dylib",
    "*.test",
    "*.out",
    "go.work",
    "build/**",
    "out/**",
    "dist/**",
    "__pycache__/**",
    "*.py[cod]",
    ".pytest_cache/**",
    ".ruff_cache/**",
    "*.egg-info/**",
    "node_modules/**",
    ".next/**",
    ".idea/**",
    ".vscode/**",
    "*.swp",
    "*.swo",
    "*~",
)

PROTECTED_GLOBS: tuple[str, ...] = SECRET_GLOBS + NOISE_GLOBS + (".git", ".gitmodules")


def _is_excluded(rel: str, globs: Sequence[str]) -> bool:
    rel = rel.replace(os.sep, "/")
    while rel.startswith("./"):
        rel = rel[2:]
    rel = rel.lstrip("/")
    base = rel.rsplit("/", 1)[-1]
    for pattern in globs:
        if fnmatch.fnmatch(rel, pattern):
            return True
        if pattern.endswith("/**"):
            stem = pattern[:-3]
            if fnmatch.fnmatch(rel, f"{stem}/**") or f"/{stem}/" in f"/{rel}/":
                return True
        elif "/" not in pattern and fnmatch.fnmatch(base, pattern):
            return True
    return False


def _exclude_spec(globs: Sequence[str]) -> list[str]:
    spec: list[str] = []
    for pattern in globs:
        spec.append(f":(exclude,glob){pattern}")
        if not pattern.startswith("**/"):
            spec.append(f":(exclude,glob)**/{pattern}")
    return spec




MIN_CHECKPOINT_BYTES: int = 4 * 1024 * 1024 * 1024


_BYTE_UNITS: dict[str, int] = {
    "": 1,
    "b": 1,
    "k": 1024,
    "kb": 1024,
    "m": 1024**2,
    "mb": 1024**2,
    "g": 1024**3,
    "gb": 1024**3,
    "t": 1024**4,
    "tb": 1024**4,
}


def _as_bytes(value: object) -> int | None:
    if isinstance(value, bool):
        return None
    if isinstance(value, int):
        return value if value >= 0 else None
    if not isinstance(value, str):
        return None
    text = value.strip().lower().replace(" ", "").replace("_", "")
    if not text:
        return None
    number, unit = text, ""
    for suffix in sorted(_BYTE_UNITS, key=len, reverse=True):
        if suffix and text.endswith(suffix):
            number, unit = text[: -len(suffix)], suffix
            break
    try:
        amount = float(number)
    except ValueError:
        return None
    if amount < 0 or amount != amount:
        return None
    return int(amount * _BYTE_UNITS[unit])


def _as_bool(value: object) -> bool | None:
    if isinstance(value, bool):
        return value
    if isinstance(value, str):
        text = value.strip().lower()
        if text in ("1", "true", "yes", "on"):
            return True
        if text in ("0", "false", "no", "off"):
            return False
    return None


@dataclass(frozen=True)
class Limits:

    max_file_bytes: int = 64 * 1024 * 1024
    max_checkpoint_bytes: int = MIN_CHECKPOINT_BYTES

    @classmethod
    def resolve(
        cls,
        settings: Mapping[str, object] | None = None,
        *,
        repo_objects_bytes: int = 0,
    ) -> Limits:
        settings = settings or {}
        adaptive = adaptive_limits(
            repo_objects_bytes, override=_as_bytes(settings.get("max_checkpoint_bytes"))
        )
        file_limit = _as_bytes(settings.get("max_file_bytes"))
        if file_limit is None or file_limit <= 0:
            return adaptive
        return Limits(
            max_file_bytes=file_limit,
            max_checkpoint_bytes=adaptive.max_checkpoint_bytes,
        )


def adaptive_limits(repo_objects_bytes: int = 0, *, override: int | None = None) -> Limits:
    if override is not None and override > 0:
        budget = max(MIN_CHECKPOINT_BYTES, override)
    else:
        budget = max(MIN_CHECKPOINT_BYTES, int(repo_objects_bytes) * 10)
    return Limits(max_checkpoint_bytes=budget)




class GitError(RuntimeError):
    pass


GIT_BIN_ENV = "CHIRON_GIT_BIN"


def git_bin() -> str:
    return (os.environ.get(GIT_BIN_ENV) or "").strip() or "git"


_GIT_INDEX_AND_IDENTITY_ENV = frozenset(
    {
        "GIT_INDEX_FILE",
        "GIT_AUTHOR_NAME",
        "GIT_AUTHOR_EMAIL",
        "GIT_COMMITTER_NAME",
        "GIT_COMMITTER_EMAIL",
        "GIT_ATTR_SOURCE",
    }
)


@dataclass(frozen=True)
class _GitGuard:
    top: Path
    overrides: tuple[tuple[str, str], ...]


_ACTIVE_GIT_GUARD: ContextVar[_GitGuard | None] = ContextVar("chiron_git_guard", default=None)
_P = ParamSpec("_P")
_R = TypeVar("_R")


def _git_env(index_file: Path | None = None) -> dict[str, str]:
    from app.tools.git_tools import _git_environment

    env = _git_environment()
    if index_file is not None:
        env["GIT_INDEX_FILE"] = str(index_file)
    env.update(
        {
            "GIT_AUTHOR_NAME": "Chiron",
            "GIT_AUTHOR_EMAIL": "chiron@local",
            "GIT_COMMITTER_NAME": "Chiron",
            "GIT_COMMITTER_EMAIL": "chiron@local",
        }
    )
    return env


def _git_argv(
    root: Path,
    *args: str,
    overrides: tuple[tuple[str, str], ...] = (),
) -> list[str]:
    from app.tools.git_tools import _GIT_SAFE_CONFIG

    cmd = [git_bin(), "--no-pager", "-C", str(root)]
    safe_config = (*_GIT_SAFE_CONFIG, ("core.alternateRefsCommand", ""))
    for key, value in (*safe_config, *overrides):
        cmd.extend(("-c", f"{key}={value}"))
    cmd.extend(args)
    return cmd


def _run_git_unchecked(
    root: Path,
    *args: str,
    env: Mapping[str, str] | None = None,
    timeout: int = 120,
    stdin: bytes | None = None,
    overrides: tuple[tuple[str, str], ...] = (),
) -> subprocess.CompletedProcess[bytes]:
    exe = git_bin()
    cmd = _git_argv(root, *args, overrides=overrides)
    child_env = _git_env()
    if env is not None:
        for key, value in env.items():
            if key in _GIT_INDEX_AND_IDENTITY_ENV:
                child_env[key] = str(value)
    creationflags = getattr(subprocess, "CREATE_NO_WINDOW", 0) if os.name == "nt" else 0
    try:
        return subprocess.run(
            cmd,
            capture_output=True,
            input=stdin,
            stdin=subprocess.DEVNULL if stdin is None else None,
            env=child_env,
            timeout=timeout,
            creationflags=creationflags,
            check=False,
        )
    except FileNotFoundError as exc:
        raise GitError(
            f"未找到 git（git executable not found）: {exe!r}；"
            f"检查点已跳过。请安装 git，或设置环境变量 {GIT_BIN_ENV} "
            f"指向 git 可执行文件的绝对路径。"
        ) from exc
    except subprocess.TimeoutExpired as exc:
        raise GitError(
            f"git {' '.join(args)} timed out after {timeout}s "
            f"(repository too large or locked by another process)"
        ) from exc


@contextmanager
def _git_guard(root: Path) -> Iterator[None]:
    active = _ACTIVE_GIT_GUARD.get()
    if active is not None and _same_dir(active.top, root):
        yield
        return

    from app.tools.git_tools import _config_overrides

    probe = _run_git_unchecked(root, "config", "--includes", "--null", "--list", timeout=30)
    if probe.returncode != 0:
        detail = probe.stderr.decode("utf-8", errors="replace").strip()
        raise GitError(f"git repository configuration probe failed: {detail or f'exit {probe.returncode}'}")
    try:
        overrides = _config_overrides(probe.stdout.decode("utf-8", errors="replace"))
    except ValueError as exc:
        raise GitError(f"git repository configuration probe failed: {exc}") from exc

    token = _ACTIVE_GIT_GUARD.set(_GitGuard(top=root, overrides=overrides))
    try:
        yield
    finally:
        _ACTIVE_GIT_GUARD.reset(token)


def _guarded_git(func: Callable[_P, _R]) -> Callable[_P, _R]:
    @wraps(func)
    def wrapped(*args: _P.args, **kwargs: _P.kwargs) -> _R:
        raw_root = args[0] if args else kwargs["root"]
        with _git_guard(Path(cast("Path", raw_root))):
            return func(*args, **kwargs)

    return wrapped


def _run_git(
    root: Path,
    *args: str,
    env: Mapping[str, str] | None = None,
    timeout: int = 120,
    stdin: bytes | None = None,
) -> subprocess.CompletedProcess[bytes]:
    active = _ACTIVE_GIT_GUARD.get()
    if active is None or not _same_dir(active.top, root):
        with _git_guard(root):
            return _run_git(root, *args, env=env, timeout=timeout, stdin=stdin)
    return _run_git_unchecked(
        root,
        *args,
        env=env,
        timeout=timeout,
        stdin=stdin,
        overrides=active.overrides,
    )


def _must(proc: subprocess.CompletedProcess[bytes], what: str) -> bytes:
    if proc.returncode != 0:
        detail = proc.stderr.decode("utf-8", errors="replace").strip()
        raise GitError(f"{what} failed (exit={proc.returncode}): {detail}")
    return proc.stdout


def _has_head(root: Path, env: Mapping[str, str] | None = None) -> bool:
    proc = _run_git(root, "rev-parse", "--verify", "--quiet", "HEAD", env=env)
    return proc.returncode == 0


def _is_junction(path: Path) -> bool:
    checker = getattr(path, "is_junction", None)
    try:
        return bool(checker()) if callable(checker) else False
    except OSError:
        return False



def _split_z(raw: bytes) -> list[str]:
    return [os.fsdecode(item) for item in raw.split(b"\0") if item]


def _same_dir(a: Path, b: Path) -> bool:
    try:
        left = os.path.normcase(os.path.realpath(a))
        right = os.path.normcase(os.path.realpath(b))
    except OSError:
        return False
    return left == right


@dataclass(frozen=True)
class RepoLayout:

    root: Path
    top: Path
    prefix: str = ""

    @property
    def nested(self) -> bool:
        return bool(self.prefix)

    def contains(self, repo_path: str) -> bool:
        if not self.prefix:
            return True
        return repo_path.replace(os.sep, "/").startswith(self.prefix)

    def relative(self, repo_path: str) -> str:
        if not self.prefix:
            return repo_path
        text = repo_path.replace(os.sep, "/")
        return text[len(self.prefix):] if text.startswith(self.prefix) else text


@_guarded_git
def resolve_layout(root: Path) -> RepoLayout:
    root = Path(root)
    proc = _run_git(root, "rev-parse", "--show-toplevel")
    detail = proc.stderr.decode("utf-8", errors="replace").strip()
    if proc.returncode != 0:
        raise GitError(
            f"not a git repository: {root}"
            + (f" ({detail})" if detail else "")
            + "；检查点需要版本控制，请先在该目录执行 git init。"
        )
    top_raw = proc.stdout.decode("utf-8", errors="replace").strip()
    if not top_raw:
        raise GitError(f"git rev-parse --show-toplevel returned nothing for {root}")
    top = Path(top_raw)
    if _same_dir(top, root):
        return RepoLayout(root=root, top=top, prefix="")

    proc = _run_git(root, "rev-parse", "--show-prefix")
    prefix = proc.stdout.decode("utf-8", errors="replace").strip().replace("\\", "/")
    if proc.returncode != 0 or not prefix:
        raise GitError(
            f"cannot determine the project prefix inside the git repository: {root} "
            f"(repository top-level: {top_raw})；检查点无法确定快照边界，"
            "请确认项目目录位于仓库工作区内（不要是符号链接跳出去的目录），"
            "或在项目根单独 git init。"
        )
    if not prefix.endswith("/"):
        prefix += "/"
    return RepoLayout(root=root, top=top, prefix=prefix)


def verify_repo_root(root: Path) -> RepoLayout:
    return resolve_layout(root)


def _repo_objects_bytes(root: Path) -> int:
    out = _run_git(root, "count-objects", "-v")
    if out.returncode != 0:
        return 0
    for line in out.stdout.decode("utf-8", errors="replace").splitlines():
        if line.startswith("size:"):
            try:
                return int(line.split(":", 1)[1].strip()) * 1024
            except ValueError:
                return 0
    return 0




class UntrackedStore:

    def __init__(self, root: Path) -> None:
        self.root = Path(root)

    def _path(self, digest: str) -> Path:
        return self.root / digest[:2] / digest[2:]

    def put(self, data: bytes) -> str:
        digest = hashlib.sha256(data).hexdigest()
        target = self._path(digest)
        if target.exists():
            return digest
        target.parent.mkdir(parents=True, exist_ok=True)
        fd, tmp = tempfile.mkstemp(dir=str(target.parent), prefix=".tmp-")
        try:
            with os.fdopen(fd, "wb") as fh:
                fh.write(data)
            os.replace(tmp, target)
        except BaseException:
            try:
                os.unlink(tmp)
            except OSError:
                pass
            raise
        return digest

    def get(self, digest: str) -> bytes:
        data = self._path(digest).read_bytes()
        actual = hashlib.sha256(data).hexdigest()
        if actual != digest:
            raise GitError(f"untracked object corrupt: expected {digest}, got {actual}")
        return data

    def exists(self, digest: str) -> bool:
        return self._path(digest).exists()



UntrackedMode = Literal["store", "tree"]


@dataclass(frozen=True)
class Snapshot:

    tree: str
    untracked: Mapping[str, str] = field(default_factory=dict)
    tree_paths: frozenset[str] = frozenset()
    non_regular: frozenset[str] = frozenset()
    skipped_secrets: int = 0
    skipped_oversized: int = 0
    mode: UntrackedMode = "store"
    raw: Mapping[str, str] = field(default_factory=dict)
    raw_modes: Mapping[str, str] = field(default_factory=dict)
    git_config: Mapping[str, str] = field(default_factory=dict)

    def paths(self) -> frozenset[str]:
        return frozenset(self.tree_paths) | frozenset(self.untracked)


def _tree_entries(
    root: Path, tree: str, *, prefix: str = ""
) -> tuple[frozenset[str], frozenset[str]]:
    args = ["ls-tree", "-r", "-l", "-z"]
    if prefix:
        args.append("--full-name")
    proc = _run_git(root, *args, tree)
    if proc.returncode != 0:
        return frozenset(), frozenset()
    regular: set[str] = set()
    special: set[str] = set()
    for item in proc.stdout.split(b"\0"):
        if not item:
            continue
        meta, _, raw_path = item.partition(b"\t")
        parts = meta.split()
        if len(parts) < 3:
            continue
        mode = parts[0].decode("ascii", errors="replace")
        path = os.fsdecode(raw_path).replace(os.sep, "/")
        if prefix:
            if not path.startswith(prefix):
                continue
            path = path[len(prefix):]
        if mode in ("100644", "100755"):
            regular.add(path)
        else:
            special.add(path)
    return frozenset(regular), frozenset(special)


def _tree_modes(root: Path, tree: str, *, prefix: str = "") -> dict[str, str]:
    args = ["ls-tree", "-r", "-z"]
    if prefix:
        args.append("--full-name")
    proc = _run_git(root, *args, tree)
    if proc.returncode != 0:
        return {}
    out: dict[str, str] = {}
    for item in proc.stdout.split(b"\0"):
        if not item:
            continue
        meta, _, raw_path = item.partition(b"\t")
        parts = meta.split()
        if len(parts) < 3:
            continue
        mode = parts[0].decode("ascii", errors="replace")
        if mode not in ("100644", "100755"):
            continue
        path = os.fsdecode(raw_path).replace(os.sep, "/")
        if prefix:
            if not path.startswith(prefix):
                continue
            path = path[len(prefix):]
        out[path] = mode
    return out


def tree_size_bytes(root: Path, tree: str, *, prefix: str = "") -> int:
    args = ["ls-tree", "-r", "-l", "-z"]
    if prefix:
        args.append("--full-name")
    proc = _run_git(root, *args, tree)
    if proc.returncode != 0:
        return 0
    total = 0
    for item in proc.stdout.split(b"\0"):
        if not item:
            continue
        meta, _, raw_path = item.partition(b"\t")
        parts = meta.split()
        if len(parts) < 4 or parts[0].decode("ascii", errors="replace") not in ("100644", "100755"):
            continue
        path = os.fsdecode(raw_path).replace(os.sep, "/")
        if prefix and not path.startswith(prefix):
            continue
        try:
            total += int(parts[3])
        except ValueError:
            continue
    return total


def latest_checkpoint_commit(
    root: Path,
    session_id: str,
    *,
    before_seq: int | None = None,
    index_file: Path | None = None,
) -> str | None:
    prefix = checkpoint_ref_prefix(session_id)
    proc = _run_git(
        root,
        "for-each-ref",
        "--format=%(refname) %(objectname)",
        prefix,
        env=_git_env(index_file),
    )
    if proc.returncode != 0:
        return None
    best_seq = -1
    best_sha: str | None = None
    for line in proc.stdout.decode("utf-8", errors="replace").splitlines():
        name, _, sha = line.strip().partition(" ")
        if not name.startswith(prefix) or not sha:
            continue
        tail = name[len(prefix):]
        head, _, _ = tail.partition("-")
        if not head.isdigit():
            continue
        seq = int(head)
        if before_seq is not None and seq >= before_seq:
            continue
        if seq > best_seq:
            best_seq = seq
            best_sha = sha
    return best_sha


def staged_paths(root: Path) -> list[str]:
    proc = _run_git(root, "diff", "--cached", "--name-only", "-z")
    if proc.returncode != 0:
        proc = _run_git(root, "ls-files", "-z")
    if proc.returncode != 0:
        return []
    return sorted({p.replace(os.sep, "/") for p in _split_z(proc.stdout)})


def index_patch(root: Path, paths: Sequence[str]) -> bytes:
    if not paths:
        return b""
    proc = _run_git(
        root,
        "diff", "--cached", "--binary", "--no-color", "--relative",
        "--no-ext-diff", "--no-textconv",
        "--", *paths,
    )
    if proc.returncode != 0:
        raise GitError(
            "index patch failed: " + proc.stderr.decode("utf-8", errors="replace").strip()
        )
    return proc.stdout


def apply_index_action(
    root: Path, *, mode: str, paths: Sequence[str]
) -> tuple[list[str], list[tuple[str, str]]]:
    picked = [p for p in paths if p]
    if not picked:
        return [], []
    if mode == "reset":
        proc = _run_git(root, "reset", "-q", "--", *picked)
        if proc.returncode == 0:
            return picked, []
        return [], [(p, proc.stderr.decode("utf-8", errors="replace").strip()) for p in picked]
    if mode == "stage":
        env = _git_env()
        if _git_add_paths(root, picked, env=env, sparse=_sparse_enabled(root)):
            return picked, []
        return [], [(p, "git add failed") for p in picked]
    raise GitError(f"unknown index mode: {mode!r}")


def _restore_parts(rel: str) -> list[str]:
    text = str(rel).replace("\\", "/").strip()
    parts = text.split("/")
    if (
        not text
        or text.startswith("/")
        or (len(text) > 1 and text[1] == ":")
        or any(part in {"", ".", ".."} for part in parts)
    ):
        raise GitError(f"invalid restore path: {rel!r}")
    return parts


def _restore_destination(root: Path, rel: str) -> Path:
    root_real = Path(root).resolve()
    parts = _restore_parts(rel)
    current = root_real
    for part in parts[:-1]:
        current = current / part
        if current.is_symlink() or _is_junction(current):
            raise GitError(f"restore path escapes project root through symlink: {rel}")
        if current.exists() and not current.is_dir():
            raise GitError(f"restore parent is not a directory: {rel}")
        current.mkdir(exist_ok=True)
        if not current.resolve().is_relative_to(root_real):
            raise GitError(f"restore path escapes project root: {rel}")
    dest = current / parts[-1]
    if dest.is_symlink():
        dest.unlink()
    elif dest.is_dir():
        raise GitError(f"restore destination is a directory: {rel}")
    if not dest.parent.resolve().is_relative_to(root_real):
        raise GitError(f"restore path escapes project root: {rel}")
    return dest


def _restore_delete_target(root: Path, rel: str) -> Path:
    root_real = Path(root).resolve()
    parts = _restore_parts(rel)
    current = root_real
    for part in parts[:-1]:
        current = current / part
        if current.is_symlink() or _is_junction(current):
            raise GitError(f"delete path escapes project root through symlink: {rel}")
        if not current.exists():
            raise FileNotFoundError(rel)
        if not current.is_dir():
            raise GitError(f"delete parent is not a directory: {rel}")
    dest = current / parts[-1]
    if not dest.parent.resolve().is_relative_to(root_real):
        raise GitError(f"delete path escapes project root: {rel}")
    return dest


def _full_tree_paths(root: Path, tree: str) -> list[str]:
    proc = _run_git(root, "ls-tree", "-r", "-z", "--name-only", "--full-name", tree)
    if proc.returncode != 0:
        return []
    return [p.replace(os.sep, "/") for p in _split_z(proc.stdout)]


def _restrict_index_to_prefix(layout: RepoLayout, env: Mapping[str, str]) -> None:
    proc = _run_git(layout.top, "ls-files", "-z", "--cached", "--full-name", env=env)
    if proc.returncode != 0:
        return
    outside = [p for p in _split_z(proc.stdout) if not layout.contains(p)]
    if not outside:
        return
    payload = b"".join(os.fsencode(p) + b"\0" for p in outside)
    proc = _run_git(
        layout.top,
        "update-index",
        "--force-remove",
        "-z",
        "--stdin",
        env=env,
        stdin=payload,
    )
    if proc.returncode != 0:
        raise GitError(
            "update-index (restrict to project prefix) failed: "
            + proc.stderr.decode("utf-8", errors="replace").strip()
        )


def _oversized_paths(root: Path, limit: int) -> set[str]:
    if limit <= 0:
        return set()
    candidates: set[str] = set()
    for args in (("ls-files", "-z"), ("ls-files", "-o", "--exclude-standard", "-z")):
        proc = _run_git(root, *args)
        if proc.returncode == 0:
            candidates.update(_split_z(proc.stdout))
    oversized: set[str] = set()
    for rel in candidates:
        try:
            if (root / rel).is_file() and (root / rel).stat().st_size > limit:
                oversized.add(rel)
        except OSError:
            continue
    return oversized


@_guarded_git
def snapshot(
    root: Path,
    *,
    index_file: Path,
    store_root: Path | None = None,
    limits: Limits | None = None,
    settings: Mapping[str, object] | None = None,
    untracked_mode: UntrackedMode = "store",
) -> Snapshot:
    root = Path(root)
    layout = resolve_layout(root)
    prefix = layout.prefix
    index_file = Path(index_file)
    index_file.parent.mkdir(parents=True, exist_ok=True)
    env = _git_env(index_file)
    limits = limits or Limits.resolve(settings, repo_objects_bytes=_repo_objects_bytes(root))

    if _has_head(root, env):
        _must(_run_git(root, "read-tree", "HEAD", env=env), "read-tree HEAD")
    else:
        _must(_run_git(root, "read-tree", "--empty", env=env), "read-tree empty")
    if prefix:
        _restrict_index_to_prefix(layout, env)

    oversized = _oversized_paths(root, limits.max_file_bytes)
    spec = _exclude_spec(list(SECRET_GLOBS))
    spec += [f":(exclude,literal){p}" for p in sorted(oversized)]

    staged_excluded = [
        p
        for p in _index_paths(root, env)
        if _is_excluded(p, SECRET_GLOBS) or p in oversized
    ]
    if staged_excluded:
        payload = b"".join(os.fsencode(p) + b"\0" for p in staged_excluded)
        proc = _run_git(root, "update-index", "--force-remove", "-z", "--stdin", env=env, stdin=payload)
        if proc.returncode != 0:
            raise GitError(
                "update-index failed: "
                + proc.stderr.decode("utf-8", errors="replace").strip()
            )

    add_flag = "-A" if untracked_mode == "tree" else "-u"
    has_candidates = bool(_index_paths(root, env))
    if untracked_mode == "tree" and not has_candidates:
        has_candidates = bool(_untracked_candidates(root))
    if has_candidates:
        proc = _run_git(root, "add", add_flag, "--", ".", *spec, env=env)
        if proc.returncode != 0:
            if b"did not match any file" not in proc.stderr:
                raise GitError(
                    "git add failed: " + proc.stderr.decode("utf-8", errors="replace").strip()
                )

    staged_new: list[str] = []
    if untracked_mode != "tree":
        staged_new = [
            p
            for p in _staged_added_paths(root)
            if not _is_excluded(p, SECRET_GLOBS) and p not in oversized and (root / p).is_file()
        ]
        if staged_new and not _git_add_paths(root, staged_new, env=env, sparse=True):
            raise GitError("git add (staged new) failed")
        sparse_existing = [
            p
            for p in _outside_cone_paths(root, prefix=prefix)
            if (root / p).is_file()
            and not _is_excluded(p, SECRET_GLOBS)
            and p not in oversized
        ]
        if sparse_existing:
            _git_add_paths(root, sparse_existing, env=env, sparse=True)

    tree = _must(_run_git(root, "write-tree", env=env), "write-tree").decode("ascii").strip()

    if prefix:
        stray = [p for p in _full_tree_paths(root, tree) if not p.startswith(prefix)]
        if stray:
            preview = ", ".join(stray[:5]) + (" ..." if len(stray) > 5 else "")
            raise GitError(
                f"checkpoint snapshot leaked paths outside project root {root} "
                f"(prefix {prefix!r}): {preview}；已放弃本次快照，"
                "不会把父仓库的内容写进检查点。"
            )

    untracked: dict[str, str] = {}
    skipped = 0
    raw_blacklist = (settings or {}).get("extra_blacklist", ())
    if not isinstance(raw_blacklist, (list, tuple)):
        raw_blacklist = ()
    extra_blacklist = tuple(
        str(item) for item in raw_blacklist if item
    )
    if untracked_mode == "store":
        untracked, skipped = _collect_untracked(
            root, store_root, index_file, limits, oversized,
            extra_blacklist=extra_blacklist,
        )

    tree_paths, non_regular = _tree_entries(root, tree, prefix=prefix)
    secrets = sum(1 for p in _untracked_candidates(root) if _is_excluded(p, SECRET_GLOBS))

    return Snapshot(
        tree=tree,
        untracked=untracked,
        tree_paths=tree_paths,
        non_regular=non_regular,
        skipped_secrets=secrets,
        skipped_oversized=len(oversized) + skipped,
        mode=untracked_mode,
        git_config=read_eol_config(root),
    )


def _index_paths(root: Path, env: Mapping[str, str]) -> list[str]:
    proc = _run_git(root, "ls-files", "-z", "--cached", env=env)
    if proc.returncode != 0:
        return []
    return [p.replace(os.sep, "/") for p in _split_z(proc.stdout)]


def _staged_added_paths(root: Path) -> list[str]:
    if _run_git(root, "rev-parse", "--verify", "--quiet", "HEAD").returncode != 0:
        proc = _run_git(root, "ls-files", "-z")
        if proc.returncode != 0:
            return []
        return [p.replace(os.sep, "/") for p in _split_z(proc.stdout)]
    proc = _run_git(
        root, "diff", "--cached", "--name-only", "-z", "--relative", "--diff-filter=A", "HEAD"
    )
    if proc.returncode != 0:
        return []
    return [p.replace(os.sep, "/") for p in _split_z(proc.stdout)]


def _sparse_enabled(root: Path) -> bool:
    proc = _run_git(root, "config", "--bool", "core.sparseCheckout")
    return proc.returncode == 0 and proc.stdout.decode("ascii", errors="replace").strip() == "true"


def cone_outside(root: Path, paths: Iterable[str], *, prefix: str = "") -> set[str]:
    items = [p.replace(os.sep, "/") for p in paths if p]
    if not items or not _sparse_enabled(root):
        return set()
    repo_paths = [(prefix + p) if prefix else p for p in items]
    payload = b"".join(os.fsencode(p) + b"\0" for p in repo_paths)
    rules = _run_git(root, "sparse-checkout", "check-rules", "-z", stdin=payload)
    if rules.returncode != 0:
        return set()
    in_cone = {p.replace(os.sep, "/") for p in _split_z(rules.stdout)}
    return {
        p
        for p, repo_path in zip(items, repo_paths, strict=False)
        if repo_path not in in_cone
    }


def _outside_cone_paths(root: Path, *, prefix: str = "") -> list[str]:
    if not _sparse_enabled(root):
        return []
    listed = _run_git(root, "ls-files", "-z", "--full-name")
    if listed.returncode != 0:
        return []
    full_paths = [p for p in _split_z(listed.stdout) if p]
    if not full_paths:
        return []
    payload = b"".join(os.fsencode(p) + b"\0" for p in full_paths)
    rules = _run_git(
        root, "sparse-checkout", "check-rules", "-z",
        stdin=payload,
    )
    if rules.returncode != 0:
        return _skip_worktree_paths(root, prefix=prefix)
    in_cone = {p.replace(os.sep, "/") for p in _split_z(rules.stdout)}
    out: list[str] = []
    for path in full_paths:
        norm = path.replace(os.sep, "/")
        if norm in in_cone:
            continue
        if prefix:
            if not norm.startswith(prefix):
                continue
            norm = norm[len(prefix):]
        out.append(norm)
    return out


def _skip_worktree_paths(root: Path, *, prefix: str = "") -> list[str]:
    proc = _run_git(root, "ls-files", "-v", "-z", "--full-name")
    if proc.returncode != 0:
        return []
    out: list[str] = []
    for item in _split_z(proc.stdout):
        if len(item) <= 2 or item[0] != "S" or item[1] != " ":
            continue
        path = item[2:].replace(os.sep, "/")
        if prefix:
            if not path.startswith(prefix):
                continue
            path = path[len(prefix):]
        out.append(path)
    return out


def _git_add_paths(root: Path, paths: list[str], *, env: Mapping[str, str], sparse: bool) -> bool:
    if not paths:
        return True
    payload = b"".join(os.fsencode(p) + b"\0" for p in paths)
    args = ["add"]
    if sparse:
        args.append("--sparse")
    args += ["--pathspec-from-file=-", "--pathspec-file-nul"]
    proc = _run_git(root, *args, env=env, stdin=payload)
    if proc.returncode == 0:
        return True
    if sparse:
        args = ["add", "--pathspec-from-file=-", "--pathspec-file-nul"]
        proc = _run_git(root, *args, env=env, stdin=payload)
        return proc.returncode == 0
    return False


def raw_diff(root: Path, raw: Mapping[str, str]) -> tuple[list[str], list[str]]:
    restored: list[str] = []
    added: list[str] = []
    for path, digest in raw.items():
        target = Path(root) / path
        if not target.is_file():
            added.append(path)
            continue
        try:
            actual = hashlib.sha256(target.read_bytes()).hexdigest()
        except OSError:
            restored.append(path)
            continue
        if actual != digest:
            restored.append(path)
    return restored, added


def merge_raw_plan(root: Path, plan: DiffPlan, raw: Mapping[str, str]) -> DiffPlan:
    if not raw:
        return plan
    keys = set(raw)
    raw_restored, raw_added = raw_diff(root, raw)
    restored = tuple(dict.fromkeys(
        [p for p in plan.restored if p not in keys] + raw_restored
    ))
    added = tuple(dict.fromkeys(
        [p for p in plan.added if p not in keys] + raw_added
    ))
    removed = tuple(p for p in plan.removed if p not in keys)
    return DiffPlan(
        restored=restored,
        added=added,
        removed=removed,
        protected_removed=plan.protected_removed,
        unsupported=plan.unsupported,
        type_changed=plan.type_changed,
    )


def tracked_blacklisted(
    root: Path, *, extra: Sequence[str] = ()
) -> list[str]:
    proc = _run_git(root, "ls-files", "-z")
    if proc.returncode != 0:
        return []
    blacklist = tuple(CHECKPOINT_BLACKLIST_GLOBS) + tuple(extra)
    return sorted(
        p.replace(os.sep, "/")
        for p in _split_z(proc.stdout)
        if _is_excluded(p, blacklist)
    )


def _untracked_candidates(root: Path) -> list[str]:
    proc = _run_git(root, "ls-files", "-o", "-z")
    if proc.returncode != 0:
        return []
    return _split_z(proc.stdout)


def _collect_untracked(
    root: Path,
    store_root: Path | None,
    index_file: Path,
    limits: Limits,
    oversized: Iterable[str],
    extra_blacklist: Sequence[str] = (),
) -> tuple[dict[str, str], int]:
    if store_root is None:
        store_root = Path(index_file).parent / "untracked"
    store = UntrackedStore(Path(store_root))
    skip = {p.replace(os.sep, "/") for p in oversized}
    manifest: dict[str, str] = {}
    skipped = 0
    total = 0
    for rel in _untracked_candidates(root):
        norm = rel.replace(os.sep, "/")
        if len(os.fsencode(norm)) > MAX_CHECKPOINT_PATH_BYTES:
            skipped += 1
            continue
        excluded = SECRET_GLOBS + NOISE_GLOBS + CHECKPOINT_BLACKLIST_GLOBS + tuple(extra_blacklist)
        if norm in skip or _is_excluded(norm, excluded):
            continue
        path = root / rel
        try:
            if not path.is_file():
                continue
            size = path.stat().st_size
        except OSError:
            continue
        if size > limits.max_file_bytes or total + size > limits.max_checkpoint_bytes:
            skipped += 1
            continue
        try:
            data = path.read_bytes()
        except OSError:
            skipped += 1
            continue
        manifest[norm] = store.put(data)
        total += size
    return manifest, skipped




@dataclass(frozen=True)
class DiffPlan:

    restored: tuple[str, ...] = ()
    added: tuple[str, ...] = ()
    removed: tuple[str, ...] = ()
    protected_removed: tuple[str, ...] = ()
    unsupported: tuple[str, ...] = ()
    type_changed: tuple[str, ...] = ()

    def is_empty(self) -> bool:
        return not (self.restored or self.added or self.removed)


def _tree_diff(root: Path, base: str, target: str) -> list[tuple[str, str]]:
    proc = _run_git(
        root, "diff-tree", "-r", "-z", "--no-commit-id", "--relative", "--name-status", base, target
    )
    if proc.returncode != 0:
        raise GitError(
            "diff-tree failed: " + proc.stderr.decode("utf-8", errors="replace").strip()
        )
    fields = _split_z(proc.stdout)
    out: list[tuple[str, str]] = []
    i = 0
    while i < len(fields):
        status = fields[i]
        if len(status) >= 2 and status[0] in "RC":
            if i + 2 < len(fields):
                out.append((status[0], fields[i + 2]))
            i += 3
        else:
            if i + 1 < len(fields):
                out.append((status[:1], fields[i + 1]))
            i += 2
    return out


@_guarded_git
def diff(
    root: Path,
    *,
    current: Snapshot,
    target: Snapshot,
    protected: Sequence[str] | None = None,
) -> DiffPlan:
    guard = tuple(protected) if protected is not None else PROTECTED_GLOBS

    restored: list[str] = []
    added: list[str] = []
    removed: list[str] = []
    protected_hit: list[str] = []
    type_changed: list[str] = []

    for status, path in _tree_diff(root, current.tree, target.tree):
        if status == "A":
            added.append(path)
        elif status == "D":
            if _is_excluded(path, guard):
                protected_hit.append(path)
            else:
                removed.append(path)
        elif status == "T":
            type_changed.append(path)
            restored.append(path)
        else:
            restored.append(path)

    cur_untracked = {p.replace(os.sep, "/"): h for p, h in current.untracked.items()}
    tgt_untracked = {p.replace(os.sep, "/"): h for p, h in target.untracked.items()}
    for path, digest in tgt_untracked.items():
        if path not in cur_untracked:
            added.append(path)
        elif cur_untracked[path] != digest:
            restored.append(path)
    for path in cur_untracked:
        if path not in tgt_untracked:
            if _is_excluded(path, guard):
                protected_hit.append(path)
            else:
                removed.append(path)

    unsupported = sorted(p for p in target.non_regular if p not in target.tree_paths)

    def _uniq(items: Iterable[str]) -> tuple[str, ...]:
        seen: set[str] = set()
        out: list[str] = []
        for item in items:
            if item not in seen:
                seen.add(item)
                out.append(item)
        return tuple(out)

    return DiffPlan(
        restored=_uniq(restored),
        added=_uniq(added),
        removed=_uniq(removed),
        protected_removed=_uniq(protected_hit),
        unsupported=tuple(unsupported),
        type_changed=_uniq(type_changed),
    )



PathVerdictKind = Literal["externally_modified", "deleted", "type_changed", "untouched"]

PATH_EXTERNALLY_MODIFIED: PathVerdictKind = "externally_modified"
PATH_DELETED: PathVerdictKind = "deleted"
PATH_TYPE_CHANGED: PathVerdictKind = "type_changed"
PATH_UNTOUCHED: PathVerdictKind = "untouched"

CoverageLevel = Literal["complete", "partial", "none"]

COVERAGE_COMPLETE: CoverageLevel = "complete"
COVERAGE_PARTIAL: CoverageLevel = "partial"
COVERAGE_NONE: CoverageLevel = "none"


@dataclass(frozen=True)
class PathVerdict:

    path: str
    kind: PathVerdictKind
    risky: bool
    detail: str = ""

    @property
    def overrides_user_edit(self) -> bool:
        return self.risky


def _status_map(root: Path, current_tree: str, target_tree: str) -> dict[str, str]:
    deltas: dict[str, str] = {}
    for status, path in _tree_diff(root, current_tree, target_tree):
        deltas[path] = status
    return deltas


def _verdict_for_status(status: str | None, path: str) -> PathVerdict | None:
    if status == "D":
        return None
    if status == "A":
        return PathVerdict(path=path, kind=PATH_DELETED, risky=False, detail="检查点之后被删除")
    if status == "T":
        return PathVerdict(path=path, kind=PATH_TYPE_CHANGED, risky=True, detail="类型与检查点不同")
    if status is None:
        return PathVerdict(path=path, kind=PATH_UNTOUCHED, risky=False)
    return PathVerdict(path=path, kind=PATH_EXTERNALLY_MODIFIED, risky=True, detail="内容与检查点不同")


def _verdict_for_identity(path: str, target: str | None, current: str | None) -> PathVerdict | None:
    if target is None:
        return None
    if current is None:
        return PathVerdict(path=path, kind=PATH_DELETED, risky=False, detail="检查点之后被删除")
    if current != target:
        return PathVerdict(
            path=path, kind=PATH_EXTERNALLY_MODIFIED, risky=True, detail="内容与检查点不同"
        )
    return PathVerdict(path=path, kind=PATH_UNTOUCHED, risky=False)


def precheck_manifest(
    target: Mapping[str, str],
    current: Mapping[str, str],
    *,
    paths: Sequence[str] | None = None,
) -> tuple[PathVerdict, ...]:
    tgt = {p.replace(os.sep, "/"): h for p, h in target.items()}
    cur = {p.replace(os.sep, "/"): h for p, h in current.items()}
    candidates = [p.replace(os.sep, "/") for p in paths] if paths is not None else sorted(tgt)
    out: list[PathVerdict] = []
    for path in candidates:
        verdict = _verdict_for_identity(path, tgt.get(path), cur.get(path))
        if verdict is not None:
            out.append(verdict)
    out.sort(key=lambda v: v.path)
    return tuple(out)


@_guarded_git
def precheck_restore(
    root: Path,
    target_tree: str,
    current_tree: str,
    *,
    paths: Sequence[str] | None = None,
    target_untracked: Mapping[str, str] | None = None,
    current_untracked: Mapping[str, str] | None = None,
) -> tuple[PathVerdict, ...]:
    deltas = _status_map(root, current_tree, target_tree)
    tgt_untracked = {p.replace(os.sep, "/"): h for p, h in (target_untracked or {}).items()}
    cur_untracked = {p.replace(os.sep, "/"): h for p, h in (current_untracked or {}).items()}

    if paths is None:
        candidates = [p for p, status in deltas.items() if status != "D"]
        candidates += [p for p in tgt_untracked if p not in deltas]
    else:
        candidates = [p.replace(os.sep, "/") for p in paths]

    out: list[PathVerdict] = []
    for path in candidates:
        if path in tgt_untracked or path in cur_untracked:
            verdict = _verdict_for_identity(path, tgt_untracked.get(path), cur_untracked.get(path))
        else:
            verdict = _verdict_for_status(deltas.get(path), path)
        if verdict is not None:
            out.append(verdict)
    out.sort(key=lambda v: v.path)
    return tuple(out)


def precheck_coverage(
    verdicts: Sequence[PathVerdict], *, unverifiable: Iterable[str] = ()
) -> CoverageLevel:
    if any(True for _ in unverifiable):
        return COVERAGE_PARTIAL
    if not verdicts:
        return COVERAGE_NONE
    return COVERAGE_COMPLETE




@dataclass(frozen=True)
class RestoreResult:

    written: tuple[str, ...] = ()
    added: tuple[str, ...] = ()
    deleted: tuple[str, ...] = ()
    pruned_dirs: tuple[str, ...] = ()
    failed: tuple[tuple[str, str], ...] = ()
    skipped_removed: tuple[str, ...] = ()
    protected_removed: tuple[str, ...] = ()
    sparse_skipped: tuple[str, ...] = ()
    filters_neutralized: tuple[str, ...] = ()
    lfs_fetched: tuple[str, ...] = ()
    metadata_dirs: tuple[str, ...] = ()
    metadata_failed: tuple[tuple[str, str], ...] = ()
    unsupported: tuple[str, ...] = ()
    verdicts: tuple[PathVerdict, ...] = ()
    coverage: CoverageLevel = "none"

    @property
    def ok(self) -> bool:
        return not self.failed

    @property
    def risky_paths(self) -> tuple[str, ...]:
        return tuple(v.path for v in self.verdicts if v.risky)

    @property
    def has_conflicts(self) -> bool:
        return any(v.risky for v in self.verdicts)


def _read_blob(
    root: Path,
    tree: str,
    path: str,
    *,
    attr_source: str | None = None,
    config: Mapping[str, str] | None = None,
    filter_overrides: tuple[tuple[str, str], ...] | None = None,
) -> bytes:
    env = _git_env()
    if attr_source:
        env["GIT_ATTR_SOURCE"] = attr_source
    eol = tuple(
        (key, value)
        for key in EOL_CONFIG_KEYS
        if (value := (config or {}).get(key))
    )
    if filter_overrides is None:
        proc = _run_git(
            root, *_config_args(config), "cat-file", "--filters", f"{tree}:./{path}", env=env
        )
    else:
        proc = _run_git_unchecked(
            root,
            "cat-file", "--filters", f"{tree}:./{path}",
            env=env,
            overrides=(*eol, *filter_overrides),
        )
    if proc.returncode != 0:
        raise GitError(
            f"cat-file failed for {path}: "
            + proc.stderr.decode("utf-8", errors="replace").strip()
        )
    return proc.stdout


def _retry_after_lfs_fetch(
    root: Path,
    tree: str,
    path: str,
    *,
    attr_source: str | None = None,
    config: Mapping[str, str] | None = None,
    filter_overrides: tuple[tuple[str, str], ...] | None = None,
) -> bytes | None:
    probe = _run_git(root, "cat-file", "blob", f"{tree}:./{path}")
    if probe.returncode != 0 or not is_lfs_pointer(probe.stdout):
        return None
    fetch = _run_git(
        root,
        "lfs", "fetch", f"--include={path}", "--exclude=",
        timeout=300,
    )
    if fetch.returncode != 0:
        logger.info(
            "checkpoint restore: lfs fetch failed path=%s: %s",
            path, fetch.stderr.decode("utf-8", errors="replace").strip()[:300],
        )
        return None
    try:
        return _read_blob(
            root, tree, path,
            attr_source=attr_source, config=config, filter_overrides=filter_overrides,
        )
    except GitError:
        return None


@dataclass(frozen=True)
class RollbackPolicy:

    allow_delete: bool = False

    @classmethod
    def from_settings(cls, settings: Mapping[str, object] | None = None) -> RollbackPolicy:
        value = _as_bool((settings or {}).get("allow_delete"))
        return cls(allow_delete=bool(value))


def _prune_empty_dirs(root: Path, paths: Iterable[str]) -> list[str]:
    root = Path(root).resolve()
    removed: list[str] = []
    for rel in paths:
        parent = (root / rel).parent
        while parent != root and root in parent.parents:
            try:
                parent.rmdir()
            except OSError:
                break
            removed.append(str(parent.relative_to(root)).replace(os.sep, "/"))
            parent = parent.parent
    return removed




@dataclass(frozen=True)
class FsMetadata:

    path: str
    kind: str = "file"
    mode: int = 0
    size: int = 0
    mtime_ns: int | None = None
    link_group: str = ""
    acl_sha256: str = ""
    ads: tuple[tuple[str, str, int], ...] = ()


def _empty_dirs(root: Path, extra_blacklist: Sequence[str] = ()) -> list[str]:
    root = Path(root)
    out: list[str] = []
    skip = SECRET_GLOBS + NOISE_GLOBS + CHECKPOINT_BLACKLIST_GLOBS + tuple(extra_blacklist)
    for dirpath, dirnames, filenames in os.walk(root):
        base = Path(dirpath)
        kept: list[str] = []
        for name in dirnames:
            rel = (base / name).relative_to(root).as_posix()
            if name == ".git" or _is_excluded(rel, skip):
                continue
            kept.append(name)
        dirnames[:] = kept
        if base == root:
            continue
        if not dirnames and not filenames:
            out.append(base.relative_to(root).as_posix())
    return sorted(out)


def _ads_entries(path: Path, store: UntrackedStore) -> tuple[tuple[str, str, int], ...]:
    if os.name != "nt" or not hasattr(os, "listxattr"):
        return ()
    getxattr = getattr(os, "getxattr", None)
    if getxattr is None:
        return ()
    try:
        names = os.listxattr(path)
    except OSError:
        return ()
    out: list[tuple[str, str, int]] = []
    for name in names:
        try:
            data: bytes = getxattr(path, name)
        except OSError:
            continue
        out.append((str(name), store.put(data), len(data)))
    return tuple(out)


def _windows_security_descriptor(path: Path) -> bytes | None:
    if os.name != "nt":
        return None
    import ctypes
    from ctypes import wintypes

    advapi32 = ctypes.WinDLL("advapi32", use_last_error=True)
    kernel32 = ctypes.WinDLL("kernel32", use_last_error=True)
    se_file_object = 1
    info = 0x00000001 | 0x00000002 | 0x00000004
    sd = ctypes.c_void_p()
    advapi32.GetNamedSecurityInfoW.restype = wintypes.DWORD
    advapi32.GetNamedSecurityInfoW.argtypes = [
        wintypes.LPCWSTR, ctypes.c_int, wintypes.DWORD,
        ctypes.c_void_p, ctypes.c_void_p, ctypes.c_void_p, ctypes.c_void_p,
        ctypes.POINTER(ctypes.c_void_p),
    ]
    advapi32.GetSecurityDescriptorLength.restype = wintypes.ULONG
    advapi32.GetSecurityDescriptorLength.argtypes = [ctypes.c_void_p]
    kernel32.LocalFree.argtypes = [ctypes.c_void_p]
    try:
        code = advapi32.GetNamedSecurityInfoW(
            str(path), se_file_object, info, None, None, None, None, ctypes.byref(sd)
        )
        if code != 0 or not sd.value:
            return None
        length = int(advapi32.GetSecurityDescriptorLength(sd))
        if length <= 0 or length > 64 * 1024:
            return None
        return ctypes.string_at(sd, length)
    except OSError:
        return None
    finally:
        if sd.value:
            kernel32.LocalFree(sd)


def _read_acl_bytes(path: Path) -> bytes | None:
    sd = _windows_security_descriptor(path)
    if sd is not None:
        return sd
    getxattr = getattr(os, "getxattr", None)
    if getxattr is not None:
        for name in ("system.posix_acl_access", "system.posix_acl_default"):
            try:
                data: bytes = getxattr(path, name)
            except OSError:
                continue
            if data:
                return data
    return None


def _apply_acl_bytes(path: Path, data: bytes) -> None:
    if os.name == "nt":
        import ctypes
        from ctypes import wintypes

        advapi32 = ctypes.WinDLL("advapi32", use_last_error=True)
        info = 0x00000001 | 0x00000002 | 0x00000004
        advapi32.SetFileSecurityW.restype = wintypes.BOOL
        advapi32.SetFileSecurityW.argtypes = [
            wintypes.LPCWSTR, wintypes.DWORD, ctypes.c_void_p,
        ]
        buffer = ctypes.create_string_buffer(data, len(data))
        if not advapi32.SetFileSecurityW(str(path), info, ctypes.cast(buffer, ctypes.c_void_p)):
            raise OSError(ctypes.get_last_error(), "SetFileSecurityW failed")
        return
    if hasattr(os, "setxattr"):
        os.setxattr(path, "system.posix_acl_access", data)
        return
    raise OSError("ACL is not supported on this platform")


def collect_fs_metadata(
    root: Path,
    paths: Iterable[str],
    *,
    tier: int = 1,
    store: UntrackedStore | None = None,
    extra_blacklist: Sequence[str] = (),
) -> list[FsMetadata]:
    if tier <= 0:
        return []
    out: list[FsMetadata] = []
    seen: set[str] = set()
    if tier >= 1:
        for rel in _empty_dirs(root, extra_blacklist):
            if rel not in seen:
                seen.add(rel)
                out.append(FsMetadata(path=rel, kind="empty_dir"))
    if tier < 2:
        return out
    for rel in paths:
        norm = str(rel).replace(os.sep, "/")
        if not norm or norm in seen:
            continue
        target = Path(root) / norm
        try:
            st = target.stat()
        except OSError:
            continue
        if not stat.S_ISREG(st.st_mode):
            continue
        seen.add(norm)
        link_group = ""
        if tier >= 3 and getattr(st, "st_nlink", 1) > 1:
            link_group = hashlib.sha256(
                f"{st.st_dev}:{st.st_ino}".encode("ascii", errors="replace")
            ).hexdigest()[:16]
        ads = _ads_entries(target, store) if (tier >= 3 and store is not None) else ()
        acl_sha256 = ""
        if tier >= 3 and store is not None:
            acl = _read_acl_bytes(target)
            if acl:
                acl_sha256 = store.put(acl)
        out.append(FsMetadata(
            path=norm,
            kind="file",
            mode=stat.S_IMODE(st.st_mode),
            size=int(st.st_size),
            mtime_ns=int(st.st_mtime_ns),
            link_group=link_group,
            acl_sha256=acl_sha256,
            ads=ads,
        ))
    return out


def _link_replace(src: Path, dst: Path) -> None:
    tmp = dst.with_name(dst.name + ".chiron-link")
    try:
        tmp.unlink()
    except FileNotFoundError:
        pass
    os.link(src, tmp)
    try:
        os.replace(tmp, dst)
    except BaseException:
        try:
            os.unlink(tmp)
        except OSError:
            pass
        raise


def apply_fs_metadata(
    root: Path,
    entries: Sequence[FsMetadata],
    *,
    store: UntrackedStore | None = None,
    affected: set[str] | None = None,
) -> tuple[list[str], list[tuple[str, str]]]:
    root = Path(root)
    dirs: list[str] = []
    failed: list[tuple[str, str]] = []

    def want(path: str) -> bool:
        return affected is None or path in affected

    for item in sorted(entries, key=lambda e: e.path.count("/")):
        if item.kind != "empty_dir":
            continue
        try:
            (root / item.path).mkdir(parents=True, exist_ok=True)
            dirs.append(item.path)
        except OSError as exc:
            failed.append((item.path, str(exc)))

    groups: dict[str, list[str]] = {}
    for item in entries:
        if item.kind == "file" and item.link_group:
            if (root / item.path).is_file():
                groups.setdefault(item.link_group, []).append(item.path)
    for members in groups.values():
        if len(members) < 2:
            continue
        rep = members[0]
        for other in members[1:]:
            try:
                _link_replace(root / rep, root / other)
            except OSError as exc:
                failed.append((other, str(exc)))

    for item in entries:
        if item.kind != "file" or not want(item.path):
            continue
        target = root / item.path
        if not target.is_file():
            continue
        if item.mtime_ns is not None:
            try:
                os.utime(target, ns=(item.mtime_ns, item.mtime_ns))
            except OSError as exc:
                failed.append((item.path, str(exc)))
        if item.acl_sha256 and store is not None:
            try:
                _apply_acl_bytes(target, store.get(item.acl_sha256))
            except (OSError, GitError) as exc:
                failed.append((item.path, str(exc)))
        for name, digest, _size in item.ads:
            if store is None:
                continue
            setxattr = getattr(os, "setxattr", None)
            if setxattr is None:
                continue
            try:
                setxattr(target, name, store.get(digest))
            except (OSError, GitError) as exc:
                failed.append((item.path, str(exc)))
    return dirs, failed


@_guarded_git
def restore(
    root: Path,
    *,
    target: Snapshot,
    store_root: Path | None = None,
    paths: Sequence[str] | None = None,
    allow_delete: bool | None = None,
    settings: Mapping[str, object] | None = None,
    trust_filters: bool | None = None,
    protected: Sequence[str] | None = None,
    index_file: Path | None = None,
    fs_metadata: Sequence[FsMetadata] = (),
    precheck: bool = False,
) -> RestoreResult:
    root = Path(root)
    guard = tuple(protected) if protected is not None else PROTECTED_GLOBS

    if allow_delete is None:
        allow_delete = RollbackPolicy.from_settings(settings).allow_delete
    if trust_filters is None:
        trust_filters = bool(_as_bool((settings or {}).get("trust_filters")))
    filter_overrides, neutralized = filter_override_args(root, trust_all=bool(trust_filters))

    if store_root is None:
        if index_file is None:
            raise ValueError("restore() 需要 store_root 或 index_file 之一来确定 CAS 位置")
        store_root = Path(index_file).parent / "untracked"
    store = UntrackedStore(Path(store_root))

    if index_file is not None:
        probe_index = Path(index_file).with_name(Path(index_file).name + ".restore")
    else:
        probe_index = Path(store_root).parent / "restore.idx"

    current = snapshot(
        root,
        index_file=probe_index,
        store_root=Path(store_root),
        untracked_mode=target.mode,
    )
    plan = merge_raw_plan(
        root,
        diff(root, current=current, target=target, protected=guard),
        target.raw,
    )

    wanted = set(paths) if paths is not None else None
    todo = [p for p in (*plan.restored, *plan.added) if wanted is None or p in wanted]

    try:
        mode_prefix = resolve_layout(root).prefix
    except GitError:
        mode_prefix = ""
    outside = cone_outside(root, todo, prefix=mode_prefix)
    sparse_skipped = tuple(p for p in todo if p in outside)
    if outside:
        todo = [p for p in todo if p not in outside]

    verdicts: tuple[PathVerdict, ...] = ()
    coverage: CoverageLevel = COVERAGE_NONE
    if precheck:
        try:
            verdicts = precheck_restore(
                root,
                target.tree,
                current.tree,
                paths=todo,
                target_untracked=target.untracked,
                current_untracked=current.untracked,
            )
            coverage = precheck_coverage(verdicts, unverifiable=plan.unsupported)
        except (GitError, OSError):
            logger.warning("restore precheck failed root=%s", root, exc_info=True)
            verdicts = ()
            coverage = COVERAGE_PARTIAL

    target_modes = _tree_modes(root, target.tree, prefix=mode_prefix)
    target_modes.update(target.raw_modes)

    stage = Path(tempfile.mkdtemp(prefix="chiron-restore-"))
    staged: list[tuple[str, Path]] = []
    failed: list[tuple[str, str]] = []
    lfs_fetched: list[str] = []
    try:
        for i, path in enumerate(todo):
            try:
                if path in target.raw:
                    data = store.get(target.raw[path])
                elif path in target.untracked:
                    data = store.get(target.untracked[path])
                else:
                    try:
                        data = _read_blob(
                            root,
                            target.tree,
                            path,
                            attr_source=target.tree,
                            config=target.git_config,
                            filter_overrides=filter_overrides,
                        )
                    except GitError:
                        recovered = _retry_after_lfs_fetch(
                            root,
                            target.tree,
                            path,
                            attr_source=target.tree,
                            config=target.git_config,
                            filter_overrides=filter_overrides,
                        )
                        if recovered is None:
                            raise
                        data = recovered
                        lfs_fetched.append(path)
            except (GitError, OSError) as exc:
                failed.append((path, str(exc)))
                continue
            blob = stage / f"{i}.bin"
            blob.write_bytes(data)
            staged.append((path, blob))

        written: list[str] = []
        added: list[str] = []
        written_real: set[str] = set()
        for path, blob in staged:
            try:
                dest = _restore_destination(root, path)
                existed = dest.exists()
                data = blob.read_bytes()
                fd, tmp_name = tempfile.mkstemp(dir=str(dest.parent), prefix=".chiron-restore-")
                try:
                    with os.fdopen(fd, "wb") as fh:
                        fh.write(data)
                    if existed and dest.is_file():
                        try:
                            os.chmod(dest, stat.S_IWRITE | stat.S_IREAD)
                        except OSError:
                            pass
                    os.replace(tmp_name, dest)
                except BaseException:
                    try:
                        os.unlink(tmp_name)
                    except OSError:
                        pass
                    raise
                mode = target_modes.get(path)
                if mode == "100755":
                    os.chmod(dest, 0o755)
                elif mode == "100644":
                    os.chmod(dest, 0o644)
                (written if existed else added).append(path)
                try:
                    written_real.add(os.path.normcase(str(dest.resolve())))
                except OSError:
                    pass
            except (OSError, GitError) as exc:
                failed.append((path, str(exc)))
    finally:
        shutil.rmtree(stage, ignore_errors=True)

    deleted: list[str] = []
    skipped: list[str] = []
    pruned: list[str] = []
    if allow_delete:
        for path in plan.removed:
            if wanted is not None and path not in wanted:
                continue
            try:
                target_path = _restore_delete_target(root, path)
                try:
                    key = os.path.normcase(str(target_path.resolve()))
                except OSError:
                    key = ""
                if key and key in written_real:
                    skipped.append(path)
                    continue
                target_path.unlink()
                deleted.append(path)
            except FileNotFoundError:
                continue
            except (OSError, GitError) as exc:
                failed.append((path, str(exc)))
        pruned = _prune_empty_dirs(root, deleted)
    else:
        skipped = list(plan.removed)

    metadata_dirs, metadata_failed = apply_fs_metadata(
        root,
        fs_metadata,
        store=store,
        affected=set(written) | set(added),
    )

    return RestoreResult(
        written=tuple(written),
        added=tuple(added),
        deleted=tuple(deleted),
        pruned_dirs=tuple(pruned),
        failed=tuple(failed),
        skipped_removed=tuple(skipped),
        protected_removed=tuple(plan.protected_removed),
        sparse_skipped=sparse_skipped,
        filters_neutralized=tuple(neutralized),
        lfs_fetched=tuple(lfs_fetched),
        metadata_dirs=tuple(metadata_dirs),
        metadata_failed=tuple(metadata_failed),
        unsupported=plan.unsupported,
        verdicts=verdicts,
        coverage=coverage,
    )



RESTORE_INTENT_DIR = "restore-intent"

RESTORE_INTENT_FILENAME = "pending.json"

RESTORE_INTENT_SCHEMA = 1


@dataclass(frozen=True)
class RestoreIntent:

    checkpoint_id: str | None
    started_head: str
    started_at: float
    created_at: str = ""
    root: str = ""
    target_tree: str = ""
    schema: int = RESTORE_INTENT_SCHEMA

    @property
    def age_seconds(self) -> float:
        return max(0.0, time.time() - self.started_at)

    def to_json(self) -> dict[str, object]:
        return {
            "schema": self.schema,
            "checkpoint_id": self.checkpoint_id,
            "started_head": self.started_head,
            "started_at": self.started_at,
            "created_at": self.created_at,
            "root": self.root,
            "target_tree": self.target_tree,
        }

    @classmethod
    def from_json(cls, raw: object) -> RestoreIntent | None:
        if not isinstance(raw, dict):
            return None
        schema = raw.get("schema")
        if not isinstance(schema, int) or schema < 1:
            return None
        started_at = raw.get("started_at")
        if isinstance(started_at, bool) or not isinstance(started_at, (int, float)):
            return None
        cid = raw.get("checkpoint_id")
        return cls(
            checkpoint_id=str(cid) if cid not in (None, "") else None,
            started_head=str(raw.get("started_head") or ""),
            started_at=float(started_at),
            created_at=str(raw.get("created_at") or ""),
            root=str(raw.get("root") or ""),
            target_tree=str(raw.get("target_tree") or ""),
            schema=schema,
        )


def restore_intent_path(state_dir: Path) -> Path:
    return Path(state_dir) / RESTORE_INTENT_DIR / RESTORE_INTENT_FILENAME


def _write_json_atomic(path: Path, payload: Mapping[str, object]) -> None:
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(dir=str(path.parent), prefix=".intent-", suffix=".tmp")
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as fh:
            json.dump(payload, fh, ensure_ascii=False, indent=2, sort_keys=True)
            fh.write("\n")
            fh.flush()
            os.fsync(fh.fileno())
        os.replace(tmp_name, path)
    except BaseException:
        try:
            os.unlink(tmp_name)
        except OSError:
            pass
        raise


def begin_restore_intent(
    state_dir: Path,
    *,
    checkpoint_id: str | None = None,
    started_head: str = "",
    root: Path | str = "",
    target_tree: str = "",
) -> RestoreIntent:
    intent = RestoreIntent(
        checkpoint_id=str(checkpoint_id) if checkpoint_id not in (None, "") else None,
        started_head=started_head,
        started_at=time.time(),
        created_at=datetime.now(UTC).isoformat(),
        root=str(root),
        target_tree=target_tree,
    )
    _write_json_atomic(restore_intent_path(state_dir), intent.to_json())
    return intent


def finish_restore_intent(state_dir: Path, *, completed: bool = True) -> bool:
    del completed
    path = restore_intent_path(state_dir)
    try:
        path.unlink()
        return True
    except FileNotFoundError:
        return False


def pending_restore_intent(state_dir: Path) -> RestoreIntent | None:
    path = restore_intent_path(state_dir)
    try:
        raw = path.read_text(encoding="utf-8")
    except (OSError, ValueError):
        return None
    try:
        payload = json.loads(raw)
    except ValueError:
        logger.warning("restore intent record is corrupt: %s", path)
        return None
    return RestoreIntent.from_json(payload)




@_guarded_git
def commit_tree(
    root: Path,
    *,
    tree: str,
    parent: str | None = None,
    message: str = "chiron checkpoint",
    head_sha: str | None = None,
    index_file: Path | None = None,
) -> str:
    body = message
    if head_sha:
        body += f"\n\nChiron-Head: {head_sha}"
    args = ["commit-tree", tree, "-m", body]
    if parent:
        args += ["-p", parent]
    proc = _run_git(root, *args, env=_git_env(index_file))
    return _must(proc, "commit-tree").decode("ascii").strip()


def checkpoint_ref_prefix(session_id: str) -> str:
    return f"refs/chiron/checkpoints/{session_id}/"


@_guarded_git
def list_checkpoint_refs(root: Path, session_id: str, *, index_file: Path | None = None) -> list[str]:
    prefix = checkpoint_ref_prefix(session_id)
    try:
        resolve_layout(root)
    except GitError:
        return []
    proc = _run_git(
        root,
        "for-each-ref",
        "--format=%(refname)",
        prefix,
        env=_git_env(index_file),
    )
    if proc.returncode != 0:
        return []
    out: list[str] = []
    for line in proc.stdout.decode("utf-8", errors="replace").splitlines():
        name = line.strip()
        if name.startswith(prefix):
            out.append(name)
    return out


def next_checkpoint_seq(root: Path, session_id: str, *, index_file: Path | None = None) -> int:
    best = 0
    for ref in list_checkpoint_refs(root, session_id, index_file=index_file):
        tail = ref[len(checkpoint_ref_prefix(session_id)):]
        head, _, _kind = tail.partition("-")
        if head.isdigit():
            best = max(best, int(head))
    return best + 1


def checkpoint_ref(session_id: str, seq: int, kind: str) -> str:
    return f"refs/chiron/checkpoints/{session_id}/{seq:06d}-{kind}"


@_guarded_git
def write_ref(root: Path, ref: str, sha: str, *, index_file: Path | None = None) -> None:
    proc = _run_git(root, "update-ref", ref, sha, "", env=_git_env(index_file))
    _must(proc, f"update-ref {ref}")


@_guarded_git
def read_ref(root: Path, ref: str, *, index_file: Path | None = None) -> str | None:
    proc = _run_git(root, "rev-parse", "--verify", "--quiet", ref, env=_git_env(index_file))
    if proc.returncode != 0:
        return None
    value = proc.stdout.decode("ascii", errors="replace").strip()
    return value or None
