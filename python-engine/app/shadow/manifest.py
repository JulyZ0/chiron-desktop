from __future__ import annotations

import hashlib
import json
import os
import re
import stat
from collections.abc import Iterable
from dataclasses import asdict, dataclass, field
from pathlib import Path
from typing import Any

from app.isolation_policy import CredentialPolicy, is_secret_path

NOISE_DIRS: frozenset[str] = frozenset(
    {
        ".git",
        ".chiron",
        "node_modules",
        "__pycache__",
        "venv",
        ".venv",
        "dist",
        "build",
        "target",
        "out",
        ".idea",
        ".vscode",
        ".pytest_cache",
        ".mypy_cache",
        ".ruff_cache",
        ".next",
        ".nuxt",
        ".turbo",
        ".cache",
        ".svelte-kit",
        ".parcel-cache",
        ".gradle",
        ".m2",
        "coverage",
    }
)

IGNORED_CONFIG_NAMES: frozenset[str] = frozenset(
    {
        ".env",
        ".npmrc",
        ".netrc",
        ".python-version",
        ".tool-versions",
        ".nvmrc",
        ".node-version",
        ".ruby-version",
        ".go-version",
        ".editorconfig",
        ".env.local",
        ".env.development",
        ".env.test",
        ".env.production",
    }
)

IGNORED_CONFIG_MAX_BYTES = 256 * 1024

_ENV_LINE = re.compile(r"^(\s*(?:export\s+)?[A-Za-z_][A-Za-z0-9_]*\s*=).*$")
_INI_SECRET_LINE = re.compile(
    r"^(\s*(?:[A-Za-z0-9_.-]*(?:token|secret|password|passwd|api[_-]?key|auth)[A-Za-z0-9_.-]*)\s*[=:]\s*).*$",
    re.IGNORECASE,
)


@dataclass(frozen=True)
class FileEntry:
    sha256: str
    size: int
    mode: int
    tracked: bool = False
    sensitive: bool = False
    mtime_ns: int = 0

    @property
    def hashed(self) -> bool:
        return bool(self.sha256)


@dataclass
class Manifest:
    version: int = 1
    files: dict[str, FileEntry] = field(default_factory=dict)

    def to_json(self) -> dict[str, Any]:
        return {
            "version": self.version,
            "files": {rel: asdict(entry) for rel, entry in sorted(self.files.items())},
        }

    @classmethod
    def from_json(cls, raw: Any) -> Manifest:
        if not isinstance(raw, dict):
            return cls()
        files: dict[str, FileEntry] = {}
        for rel, item in (raw.get("files") or {}).items():
            if not isinstance(item, dict):
                continue
            try:
                files[str(rel)] = FileEntry(
                    sha256=str(item.get("sha256") or ""),
                    size=int(item.get("size") or 0),
                    mode=int(item.get("mode") or 0),
                    tracked=bool(item.get("tracked")),
                    sensitive=bool(item.get("sensitive")),
                    mtime_ns=int(item.get("mtime_ns") or 0),
                )
            except (TypeError, ValueError):
                continue
        return cls(version=int(raw.get("version") or 1), files=files)


def save_manifest(path: Path, manifest: Manifest) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_suffix(path.suffix + ".tmp")
    tmp.write_text(json.dumps(manifest.to_json(), ensure_ascii=False, indent=2), encoding="utf-8")
    os.replace(tmp, path)


def load_manifest(path: Path) -> Manifest:
    try:
        return Manifest.from_json(json.loads(path.read_text(encoding="utf-8")))
    except (OSError, ValueError):
        return Manifest()


def _norm(rel: str) -> str:
    return rel.replace("\\", "/").strip("/")


def is_noise(rel: str) -> bool:
    parts = [part for part in _norm(rel).split("/") if part]
    return any(part in NOISE_DIRS for part in parts)


def _sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def fingerprint_matches(entry: FileEntry, st: os.stat_result) -> bool:
    return (
        entry.mtime_ns != 0
        and entry.size == st.st_size
        and entry.mtime_ns == st.st_mtime_ns
    )


def entry_matches_target(entry: FileEntry, target: Path, *, digest: str | None = None) -> bool:
    try:
        st = target.stat()
    except OSError:
        return False
    if not stat.S_ISREG(st.st_mode):
        return False
    if entry.sha256:
        if digest is None:
            try:
                digest = _sha256(target)
            except OSError:
                return False
        return digest == entry.sha256
    return fingerprint_matches(entry, st)


def scan(
    root: Path,
    tracked: Iterable[str],
    previous: Manifest | None = None,
    *,
    fallback_root: Path | None = None,
    lazy: bool = False,
) -> Manifest:
    root = Path(root)
    fallback = Path(fallback_root) if fallback_root is not None else None
    tracked_set = {_norm(rel) for rel in tracked}
    tracked_prefixes: set[str] = set()
    for rel in tracked_set:
        parent = rel.rsplit("/", 1)[0] if "/" in rel else ""
        while parent:
            tracked_prefixes.add(parent)
            parent = parent.rsplit("/", 1)[0] if "/" in parent else ""

    files: dict[str, FileEntry] = {}
    seen: set[str] = set()

    def _absorb(target: Path, rel: str, *, is_tracked: bool, allow_unhashed: bool) -> None:
        try:
            st = target.stat()
        except OSError:
            return
        if not stat.S_ISREG(st.st_mode):
            return
        old = previous.files.get(rel) if previous is not None else None
        if old is not None and fingerprint_matches(old, st):
            digest = old.sha256
            if not digest and not allow_unhashed:
                try:
                    digest = _sha256(target)
                except OSError:
                    return
        elif allow_unhashed and (old is None or not old.sha256):
            digest = ""
        else:
            try:
                digest = _sha256(target)
            except OSError:
                return
        files[rel] = FileEntry(
            sha256=digest,
            size=st.st_size,
            mode=stat.S_IMODE(st.st_mode),
            tracked=is_tracked,
            sensitive=is_secret_path(rel),
            mtime_ns=st.st_mtime_ns,
        )

    for dirpath, dirnames, filenames in os.walk(root):
        current = Path(dirpath)
        try:
            rel_dir = current.relative_to(root).as_posix()
        except ValueError:
            continue
        rel_dir = "" if rel_dir == "." else _norm(rel_dir)
        kept_dirs: list[str] = []
        for name in dirnames:
            child_rel = f"{rel_dir}/{name}" if rel_dir else name
            if name in {".git", ".chiron"}:
                continue
            if name in NOISE_DIRS and child_rel not in tracked_prefixes:
                continue
            kept_dirs.append(name)
        dirnames[:] = kept_dirs
        for name in filenames:
            rel = f"{rel_dir}/{name}" if rel_dir else name
            rel = _norm(rel)
            if not rel or rel == ".git" or rel.startswith(".git/"):
                continue
            if rel.startswith(".chiron/") or rel == ".chiron":
                continue
            is_tracked = rel in tracked_set
            if not is_tracked and is_noise(rel):
                continue
            seen.add(rel)
            _absorb(root / rel, rel, is_tracked=is_tracked, allow_unhashed=False)

    if fallback is not None:
        for rel in tracked_set:
            if rel in seen:
                continue
            candidate = fallback / rel
            try:
                if candidate.is_symlink():
                    continue
            except OSError:
                continue
            _absorb(candidate, rel, is_tracked=True, allow_unhashed=lazy)
    return Manifest(files=files)


@dataclass
class Change:
    path: str
    kind: str
    tracked: bool = False
    sensitive: bool = False
    size: int = 0


def _content_equal(old: FileEntry, new: FileEntry) -> bool:
    if old.sha256 and new.sha256:
        return old.sha256 == new.sha256
    if old.sha256 or new.sha256:
        return False
    return old.size == new.size and old.mtime_ns != 0 and old.mtime_ns == new.mtime_ns


def diff(base: Manifest, current: Manifest) -> list[Change]:
    changes: list[Change] = []
    for rel, entry in current.files.items():
        old = base.files.get(rel)
        if old is None:
            changes.append(
                Change(rel, "added", entry.tracked, entry.sensitive, entry.size)
            )
        elif not _content_equal(old, entry):
            changes.append(
                Change(rel, "modified", entry.tracked, entry.sensitive, entry.size)
            )
    for rel, old in base.files.items():
        if rel not in current.files:
            changes.append(Change(rel, "deleted", old.tracked, old.sensitive, old.size))
    changes.sort(key=lambda item: item.path)
    return changes


def is_ignored_config_name(rel: str) -> bool:
    base = _norm(rel).rsplit("/", 1)[-1].lower()
    return base in IGNORED_CONFIG_NAMES or base.startswith(".env.")


def redact_bytes(rel: str, data: bytes) -> bytes:
    base = _norm(rel).rsplit("/", 1)[-1].lower()
    if base == ".env" or base.startswith(".env."):
        try:
            text = data.decode("utf-8")
        except UnicodeDecodeError:
            return b"[redacted by Chiron credential policy]\n"
        out: list[str] = []
        for line in text.splitlines(keepends=True):
            stripped = line.rstrip("\r\n")
            if not stripped.strip() or stripped.lstrip().startswith("#"):
                out.append(line)
                continue
            match = _ENV_LINE.match(stripped)
            newline = line[len(stripped):]
            if match:
                out.append(f"{match.group(1)}[redacted]{newline}")
            else:
                out.append(f"[redacted]{newline}")
        return "".join(out).encode("utf-8")
    if base in {".npmrc", ".netrc"}:
        try:
            text = data.decode("utf-8")
        except UnicodeDecodeError:
            return b"[redacted by Chiron credential policy]\n"
        out = []
        for line in text.splitlines(keepends=True):
            stripped = line.rstrip("\r\n")
            match = _INI_SECRET_LINE.match(stripped)
            if match:
                newline = line[len(stripped):]
                out.append(f"{match.group(1)}[redacted]{newline}")
            elif base == ".netrc" and stripped.strip() and not stripped.lstrip().startswith("#"):
                newline = line[len(stripped):]
                out.append(f"[redacted]{newline}")
            else:
                out.append(line)
        return "".join(out).encode("utf-8")
    return b"[redacted by Chiron credential policy]\n"


@dataclass(frozen=True)
class Copied:

    sha256: str
    size: int
    mode: int
    mtime_ns: int


def _write_and_hash(dst: Path, chunks: Iterable[bytes]) -> tuple[str, int]:
    digest = hashlib.sha256()
    size = 0
    dst.parent.mkdir(parents=True, exist_ok=True)
    with dst.open("wb") as handle:
        for chunk in chunks:
            digest.update(chunk)
            handle.write(chunk)
            size += len(chunk)
    return digest.hexdigest(), size


def _file_chunks(path: Path, block: int = 1024 * 1024) -> Iterable[bytes]:
    with path.open("rb") as handle:
        while True:
            chunk = handle.read(block)
            if not chunk:
                break
            yield chunk


def copy_or_redact(
    src: Path,
    dst: Path,
    rel: str,
    *,
    credential_policy: CredentialPolicy,
) -> Copied | None:
    try:
        src_stat = src.stat()
        if is_secret_path(rel) and credential_policy is CredentialPolicy.ISOLATED:
            data = redact_bytes(rel, src.read_bytes())
            digest, size = _write_and_hash(dst, (data,))
        else:
            digest, size = _write_and_hash(dst, _file_chunks(src))
            if stat.S_IMODE(src_stat.st_mode) != stat.S_IMODE(dst.stat().st_mode):
                try:
                    os.chmod(dst, stat.S_IMODE(src_stat.st_mode))
                except OSError:
                    pass
        st = dst.stat()
        return Copied(
            sha256=digest,
            size=size,
            mode=stat.S_IMODE(st.st_mode),
            mtime_ns=st.st_mtime_ns,
        )
    except OSError:
        return None
