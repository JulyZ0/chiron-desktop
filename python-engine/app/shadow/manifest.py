"""影子文件清单：基线、差异、密钥脱敏。

清单是 apply/drift 的**权威**，不是 git status。原因：

* untracked / ignored 配置文件不在 git 索引里，但同样属于“Agent 改了什么”；
* 依赖目录、构建产物、``.chiron`` 执行输出必须排除，否则一次 ``npm install``
  会产生几千个“改动”，apply 时把依赖当源码写回真实项目；
* 密钥文件在 ``credential=isolated`` 下只以脱敏占位存在，清单必须能区分。

路径口径：一律相对项目根、POSIX 分隔符。
"""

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

#: 与 ``git_checkpoint.NOISE_GLOBS`` 对齐的噪声目录。只用于**未跟踪**文件；
#: tracked 文件即使在 dist/ 下也保留（它可能是源码）。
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

#: 小型 ignored 配置：影子需要它们才能跑起来，但不进 git 对象库。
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


def scan(root: Path, tracked: Iterable[str]) -> Manifest:
    """扫描影子工作区，返回可应用文件清单。

    ``tracked`` 是 git 已跟踪路径集合；tracked 文件不受噪声目录过滤，避免把
    名字恰好是 ``dist``/``build`` 的源码目录静默剔掉。
    """
    root = Path(root)
    tracked_set = {_norm(rel) for rel in tracked}
    tracked_prefixes: set[str] = set()
    for rel in tracked_set:
        parent = rel.rsplit("/", 1)[0] if "/" in rel else ""
        while parent:
            tracked_prefixes.add(parent)
            parent = parent.rsplit("/", 1)[0] if "/" in parent else ""

    files: dict[str, FileEntry] = {}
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
            target = root / rel
            try:
                st = target.stat()
            except OSError:
                continue
            if not stat.S_ISREG(st.st_mode):
                continue
            try:
                digest = _sha256(target)
            except OSError:
                continue
            files[rel] = FileEntry(
                sha256=digest,
                size=st.st_size,
                mode=stat.S_IMODE(st.st_mode),
                tracked=is_tracked,
                sensitive=is_secret_path(rel),
            )
    return Manifest(files=files)


@dataclass
class Change:
    path: str
    kind: str  # added | modified | deleted
    tracked: bool = False
    sensitive: bool = False
    size: int = 0


def diff(base: Manifest, current: Manifest) -> list[Change]:
    changes: list[Change] = []
    for rel, entry in current.files.items():
        old = base.files.get(rel)
        if old is None:
            changes.append(
                Change(rel, "added", entry.tracked, entry.sensitive, entry.size)
            )
        elif old.sha256 != entry.sha256:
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
    """把密钥文件内容替换成占位符。

    ``.env`` 保留 key（Agent 需要知道有哪些配置项），值变 ``[redacted]``；
    其他密钥文件整体占位，避免二进制/复杂格式解析失败时把真实内容漏出去。
    """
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
                # 非标准行（多行值续行、`KEY: value`、JSON 片段…）整行占位，
                # 宁可丢掉格式也不要漏出值。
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
                # netrc 是自由格式：整行占位最安全
                newline = line[len(stripped):]
                out.append(f"[redacted]{newline}")
            else:
                out.append(line)
        return "".join(out).encode("utf-8")
    return b"[redacted by Chiron credential policy]\n"


def copy_or_redact(
    src: Path,
    dst: Path,
    rel: str,
    *,
    credential_policy: CredentialPolicy,
) -> bool:
    """复制一个文件到影子；isolated 下对密钥路径写脱敏占位。"""
    try:
        if is_secret_path(rel) and credential_policy is CredentialPolicy.ISOLATED:
            data = redact_bytes(rel, src.read_bytes())
            dst.parent.mkdir(parents=True, exist_ok=True)
            dst.write_bytes(data)
        else:
            dst.parent.mkdir(parents=True, exist_ok=True)
            import shutil

            shutil.copy2(src, dst)
        return True
    except OSError:
        return False
