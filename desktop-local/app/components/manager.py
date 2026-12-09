from __future__ import annotations

import hashlib
import json
import os
import re
import shutil
import socket
import stat
import subprocess
import sys
import tarfile
import tempfile
import threading
import time
import urllib.error
import urllib.request
import zipfile
from collections.abc import Collection, Iterable, Mapping, Sequence
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any
from urllib.parse import quote

from app.components import manifest_signature
from app.components.lockfile import ComponentDirLock

ENV_BASE_URL = "CHIRON_COMPONENT_BASE_URL"
ENV_BASE_URL_LOCAL = "CHIRON_LOCAL_COMPONENT_BASE_URL"
ENV_PYTHON = "CHIRON_PYTHON"
ENV_NODE = "CHIRON_NODE"

MANIFEST_NAME = "manifest.json"
INSTALLED_NAME = "installed.json"

NAME_PATTERN = re.compile(r"^[a-z0-9][a-z0-9._-]{0,63}$")
VERSION_PATTERN = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$")
HEX_PATTERN = re.compile(r"^[0-9a-f]{64}$")
_DRIVE_PATTERN = re.compile(r"^[A-Za-z]:")

ARCHIVE_SUFFIXES = (".zip", ".tar", ".tar.gz", ".tgz", ".tar.bz2", ".tbz2", ".tar.xz", ".txz")

MAX_FILE_BYTES = 256 * 1024 * 1024
MAX_TOTAL_BYTES = 1024 * 1024 * 1024
MAX_MANIFEST_BYTES = 1024 * 1024

HTTP_TIMEOUT = 30.0
DEFAULT_HEALTH_TIMEOUT = 20.0
STOP_TIMEOUT = 5.0
KILL_TIMEOUT = 3.0
HEALTH_INTERVAL = 0.1

PORT_ATTEMPTS = 2

SUPERVISE_INTERVAL = 1.0
MAX_CRASH_RESTARTS = 3
STABLE_UPTIME = 60.0
RESTART_BACKOFF = (1.0, 2.0, 4.0)

LOG_TAIL_BYTES = 4000

PORT_CONFLICT_PATTERNS = (
    "address already in use",
    "address in use",
    "eaddrinuse",
    "only one usage of each socket address",
    "port is already allocated",
    "could not bind",
    "failed to bind",
    "cannot bind",
    "bind failed",
    "another server might be running",
    "port already in use",
)


def is_port_conflict(text: object) -> bool:
    value = str(text or "").lower()
    if not value:
        return False
    return any(pattern in value for pattern in PORT_CONFLICT_PATTERNS)


LOOPBACK_HOST = "127.0.0.1"


def component_base_url(port: int) -> str:
    return f"http://{LOOPBACK_HOST}:{int(port)}"


class ComponentError(Exception):

    status = 500
    code = "component_error"

    def __init__(self, message: str, **extra: Any) -> None:
        super().__init__(message)
        self.extra: dict[str, Any] = extra


class UnknownComponentError(ComponentError):
    status = 404
    code = "unknown_component"


class InvalidComponentNameError(ComponentError):
    status = 400
    code = "invalid_component_name"


class SourceUnconfiguredError(ComponentError):
    status = 409
    code = "component_source_unconfigured"


class SourceUnavailableError(ComponentError):
    status = 502
    code = "component_source_unavailable"


class NotInSourceError(ComponentError):
    status = 404
    code = "component_not_in_source"


class ManifestInvalidError(ComponentError):
    status = 400
    code = "component_manifest_invalid"


class IntegrityFailedError(ComponentError):
    status = 400
    code = "component_integrity_failed"


class UnsafeEntryError(ComponentError):
    status = 400
    code = "component_unsafe_path"


class NotInstalledError(ComponentError):
    status = 404
    code = "component_not_installed"


class AlreadyRunningError(ComponentError):
    status = 409
    code = "component_running"


class StartFailedError(ComponentError):
    status = 500
    code = "component_start_failed"

    def __init__(self, message: str, *, retryable: bool = False, **extra: Any) -> None:
        super().__init__(message, **extra)
        self.retryable = retryable


class UnsupportedEntryError(ComponentError):
    status = 400
    code = "component_entry_unsupported"


@dataclass(frozen=True)
class ComponentSpec:

    name: str
    title: str
    description: str
    default_entry: str = ""
    env: tuple[tuple[str, str], ...] = ()


@dataclass(frozen=True)
class FileSpec:

    rel: str
    sha256: str


@dataclass(frozen=True)
class ComponentManifest:

    name: str
    version: str
    entry: str
    args: tuple[str, ...]
    files: tuple[FileSpec, ...]
    health_path: str = ""
    health_timeout: float = DEFAULT_HEALTH_TIMEOUT
    raw: Mapping[str, Any] = field(default_factory=dict)


def default_specs() -> tuple[ComponentSpec, ...]:
    from app.components.langextract import COMPONENT as LANGEXTRACT
    from app.components.pageindex import COMPONENT as PAGEINDEX

    return (PAGEINDEX, LANGEXTRACT)


def safe_component_name(raw: str) -> str:
    token = str(raw or "").strip()
    if not token:
        raise InvalidComponentNameError("组件名不能为空")
    if "/" in token or "\\" in token or token in {".", ".."}:
        raise InvalidComponentNameError(f"组件名不能含路径分隔符或上跳：{raw}")
    if not NAME_PATTERN.match(token):
        raise InvalidComponentNameError(f"组件名不合法：{raw}（只允许小写字母、数字与 . _ -）")
    return token


def safe_relative(raw: str, what: str = "路径") -> str:
    text = str(raw or "").strip()
    if not text:
        raise UnsafeEntryError(f"{what}为空")
    normalized = text.replace("\\", "/")
    if normalized.startswith("/") or normalized.startswith("//"):
        raise UnsafeEntryError(f"{what}是绝对路径：{text}")
    if _DRIVE_PATTERN.match(normalized):
        raise UnsafeEntryError(f"{what}带盘符：{text}")
    parts: list[str] = []
    for part in normalized.split("/"):
        if part in ("", "."):
            continue
        if part == "..":
            raise UnsafeEntryError(f"{what}含上跳（..）：{text}")
        parts.append(part)
    if not parts:
        raise UnsafeEntryError(f"{what}规范化后为空：{text}")
    return "/".join(parts)


def ensure_within(root: Path, target: Path) -> Path:
    root_resolved = root.resolve()
    resolved = target.resolve()
    if resolved != root_resolved and root_resolved not in resolved.parents:
        raise UnsafeEntryError(f"路径逃出安装目录：{target}")
    return resolved


def sha256_hex(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def is_archive(rel: str) -> bool:
    lowered = rel.lower()
    return any(lowered.endswith(suffix) for suffix in ARCHIVE_SUFFIXES)


def free_port(*, exclude: Collection[int] = ()) -> int:
    blocked = {int(port) for port in exclude}
    port = 0
    for _ in range(20):
        with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
            sock.bind(("127.0.0.1", 0))
            port = int(sock.getsockname()[1])
        if port not in blocked:
            return port
    return port


def dir_size(root: Path) -> int:
    total = 0
    if not root.is_dir():
        return 0
    for path in root.rglob("*"):
        try:
            if path.is_symlink() or not path.is_file():
                continue
            total += path.stat().st_size
        except OSError:
            continue
    return total


def _normalize_digest(value: Any, what: str) -> str:
    text = str(value or "").strip().lower()
    if text.startswith("sha256:"):
        text = text.split(":", 1)[1].strip()
    if not HEX_PATTERN.match(text):
        raise ManifestInvalidError(f"{what} 的 sha256 不是 64 位十六进制：{value!r}")
    return text


def _parse_files(payload: Mapping[str, Any]) -> list[list[str]]:
    raw_files = payload.get("files")
    if not isinstance(raw_files, list) or not raw_files:
        raise ManifestInvalidError("manifest.files 必须是非空数组（文件相对路径）")
    if len(raw_files) > 256:
        raise ManifestInvalidError("manifest.files 条目过多（上限 256）")

    entries: list[list[str]] = []
    for item in raw_files:
        if isinstance(item, str):
            entries.append([safe_relative(item, "manifest.files 里的文件"), ""])
        elif isinstance(item, dict):
            raw_rel = item.get("path") or item.get("name") or ""
            rel = safe_relative(raw_rel, "manifest.files 里的文件")
            digest = item.get("sha256")
            entries.append([rel, _normalize_digest(digest, f"manifest.files[{rel}]") if digest else ""])
        else:
            raise ManifestInvalidError("manifest.files 的每一项必须是字符串或 {path, sha256} 对象")
    return entries


def _apply_top_level_digests(payload: Mapping[str, Any], entries: list[list[str]]) -> None:
    top = payload.get("sha256")
    if top is None:
        return
    if isinstance(top, str):
        if len(entries) != 1:
            raise ManifestInvalidError(
                "manifest.sha256 是单个摘要，只能配一个 files 项；多文件请用 {\"path\": \"sha256\"} 形式"
            )
        entries[0][1] = _normalize_digest(top, "manifest.sha256")
        return
    if isinstance(top, dict):
        for key, value in top.items():
            rel = safe_relative(key, "manifest.sha256 的键")
            matched = [entry for entry in entries if entry[0] == rel]
            if not matched:
                raise ManifestInvalidError(f"manifest.sha256 里列出了未登记的文件：{rel}")
            matched[0][1] = _normalize_digest(value, f"manifest.sha256[{rel}]")
        return
    raise ManifestInvalidError("manifest.sha256 必须是字符串（单个归档）或对象（逐文件）")


def _parse_args(payload: Mapping[str, Any]) -> tuple[str, ...]:
    raw_args = payload.get("args")
    if raw_args is None:
        return ()
    if not isinstance(raw_args, list):
        raise ManifestInvalidError("manifest.args 必须是字符串数组")
    if len(raw_args) > 64:
        raise ManifestInvalidError("manifest.args 条目过多（上限 64）")
    args: list[str] = []
    for item in raw_args:
        if not isinstance(item, (str, int, float)) or isinstance(item, bool):
            raise ManifestInvalidError("manifest.args 的每一项必须是字符串或数字")
        text = str(item)
        if len(text) > 500:
            raise ManifestInvalidError("manifest.args 单个参数过长（上限 500 字符）")
        args.append(text)
    return tuple(args)


def _parse_health(payload: Mapping[str, Any]) -> tuple[str, float]:
    raw = payload.get("health", payload.get("health_path"))
    if raw is None or raw == "":
        return "", DEFAULT_HEALTH_TIMEOUT
    timeout = DEFAULT_HEALTH_TIMEOUT
    if isinstance(raw, str):
        path = raw
    elif isinstance(raw, dict):
        path = str(raw.get("path") or "")
        raw_timeout = raw.get("timeout_ms", raw.get("timeoutMs"))
        if raw_timeout is not None:
            try:
                timeout = float(raw_timeout) / 1000.0
            except (TypeError, ValueError) as exc:
                raise ManifestInvalidError(f"manifest.health.timeoutMs 不是数字：{raw_timeout!r}") from exc
            if timeout <= 0 or timeout > 300:
                raise ManifestInvalidError("manifest.health.timeoutMs 必须在 (0, 300000] 毫秒内")
    else:
        raise ManifestInvalidError("manifest.health 必须是字符串或 {path, timeoutMs} 对象")

    text = path.strip()
    if not text.startswith("/") or any(ch.isspace() for ch in text):
        raise ManifestInvalidError(f"manifest.health.path 必须是以 / 开头且不含空白的本地路径：{path!r}")
    return text, timeout


def parse_manifest(payload: Mapping[str, Any], expected_name: str) -> ComponentManifest:
    if not isinstance(payload, Mapping):
        raise ManifestInvalidError("manifest.json 必须是 JSON 对象")

    raw_name = str(payload.get("name") or "").strip()
    if not raw_name:
        raise ManifestInvalidError("manifest.name 缺失")
    if raw_name != expected_name:
        raise ManifestInvalidError(f"manifest.name（{raw_name}）与请求的组件（{expected_name}）不一致")

    raw_version = str(payload.get("version") or "").strip()
    if not raw_version:
        raise ManifestInvalidError("manifest.version 缺失")
    if not VERSION_PATTERN.match(raw_version):
        raise ManifestInvalidError(f"manifest.version 不合法：{raw_version!r}（不能含路径分隔符）")

    entries = _parse_files(payload)
    _apply_top_level_digests(payload, entries)
    missing = [rel for rel, digest in entries if not digest]
    if missing:
        raise ManifestInvalidError(
            "以下文件缺少 sha256 校验值，拒绝安装：" + ", ".join(missing) + "（用 manifest.sha256 或 files[].sha256 提供）"
        )

    entry = str(payload.get("entry") or "").strip()
    if not entry:
        raise ManifestInvalidError("manifest.entry 缺失（组件启动入口的相对路径）")
    entry_rel = safe_relative(entry, "manifest.entry")

    health_path, health_timeout = _parse_health(payload)

    return ComponentManifest(
        name=raw_name,
        version=raw_version,
        entry=entry_rel,
        args=_parse_args(payload),
        files=tuple(FileSpec(rel=rel, sha256=digest) for rel, digest in entries),
        health_path=health_path,
        health_timeout=health_timeout,
        raw=dict(payload),
    )


def _http_get(url: str, *, limit: int) -> bytes:
    request = urllib.request.Request(url, headers={"User-Agent": "chiron-local-components/1"})
    try:
        with urllib.request.urlopen(request, timeout=HTTP_TIMEOUT) as response:  # noqa: S310 —— 只允许 http(s)
            status = getattr(response, "status", 200)
            data = response.read(limit + 1)
    except urllib.error.HTTPError as exc:
        if exc.code == 404:
            raise NotInSourceError(f"组件源里没有该资源（404）：{url}") from exc
        raise SourceUnavailableError(f"组件源返回 HTTP {exc.code}：{url}") from exc
    except (urllib.error.URLError, OSError, ValueError) as exc:
        raise SourceUnavailableError(f"无法访问组件源 {url}：{exc}") from exc
    if status != 200:
        raise SourceUnavailableError(f"组件源返回 HTTP {status}：{url}")
    if len(data) > limit:
        raise SourceUnavailableError(f"组件源文件超过上限 {limit} 字节：{url}")
    return data


@dataclass(frozen=True)
class ComponentSource:

    kind: str
    location: str

    @property
    def is_http(self) -> bool:
        return self.kind == "http"

    def describe(self) -> dict[str, Any]:
        if self.is_http:
            return {
                "configured": True,
                "kind": "http",
                "location": self.location,
                "available": True,
                "detail": "HTTP 组件源（可用性在安装时才真正探测）",
            }
        root = Path(self.location)
        available = root.is_dir()
        return {
            "configured": True,
            "kind": "dir",
            "location": str(root),
            "available": available,
            "detail": "本地目录组件源" if available else f"组件源目录不存在：{root}",
        }

    def read_manifest(self, name: str) -> dict[str, Any]:
        raw = self._read(name, MANIFEST_NAME, limit=MAX_MANIFEST_BYTES)
        try:
            parsed = json.loads(raw.decode("utf-8"))
        except (UnicodeDecodeError, ValueError) as exc:
            raise ManifestInvalidError(f"{name} 的 manifest.json 不是合法 JSON：{exc}") from exc
        if not isinstance(parsed, dict):
            raise ManifestInvalidError(f"{name} 的 manifest.json 必须是 JSON 对象")
        return parsed

    def read_file(self, name: str, rel: str) -> bytes:
        safe_rel = safe_relative(rel, f"组件 {name} 的文件")
        return self._read(name, safe_rel, limit=MAX_FILE_BYTES)

    def _read(self, name: str, rel: str, *, limit: int) -> bytes:
        if self.is_http:
            url = f"{self.location.rstrip('/')}/{quote(name)}/{quote(rel)}"
            return _http_get(url, limit=limit)
        root = Path(self.location)
        if not root.is_dir():
            raise SourceUnavailableError(f"组件源目录不存在：{root}（检查 {ENV_BASE_URL}）")
        component_dir = root / name
        if not component_dir.is_dir():
            raise NotInSourceError(f"组件源里没有 {name}：{component_dir}")
        target = ensure_within(component_dir, component_dir / rel)
        if not target.is_file():
            raise NotInSourceError(f"组件源缺少文件：{target}")
        size = target.stat().st_size
        if size > limit:
            raise SourceUnavailableError(f"组件源文件超过上限 {limit} 字节：{target}")
        return target.read_bytes()


def resolve_source(
    settings: Any = None,
    *,
    environ: Mapping[str, str] | None = None,
) -> ComponentSource | None:
    env = os.environ if environ is None else environ
    value = ""
    for key in (ENV_BASE_URL, ENV_BASE_URL_LOCAL):
        raw = str(env.get(key) or "").strip()
        if raw:
            value = raw
            break
    if not value:
        value = str(getattr(settings, "component_base_url", "") or "").strip()
    if not value:
        return None

    lowered = value.lower()
    if lowered.startswith("http://") or lowered.startswith("https://"):
        return ComponentSource(kind="http", location=value)
    if lowered.startswith("file://"):
        return ComponentSource(kind="dir", location=str(Path(value[7:]).expanduser()))
    return ComponentSource(kind="dir", location=str(Path(os.path.expandvars(value)).expanduser()))


def _extract_zip(archive: Path, dest: Path, budget: list[int]) -> None:
    try:
        with zipfile.ZipFile(archive) as zf:
            for info in zf.infolist():
                rel = safe_relative(info.filename, "归档条目")
                target = ensure_within(dest, dest / rel)
                if info.is_dir():
                    target.mkdir(parents=True, exist_ok=True)
                    continue
                mode = (info.external_attr >> 16) & 0o170000
                if mode == stat.S_IFLNK:
                    raise UnsafeEntryError(f"归档含符号链接，拒绝解压：{info.filename}")
                budget[0] += info.file_size
                if budget[0] > MAX_TOTAL_BYTES:
                    raise ManifestInvalidError(f"归档解压后超过上限 {MAX_TOTAL_BYTES} 字节：{archive.name}")
                target.parent.mkdir(parents=True, exist_ok=True)
                with zf.open(info) as src, target.open("wb") as out:
                    shutil.copyfileobj(src, out, 1024 * 1024)
    except zipfile.BadZipFile as exc:
        raise ManifestInvalidError(f"归档损坏，无法解压：{archive.name}（{exc}）") from exc


def _extract_tar(archive: Path, dest: Path, budget: list[int]) -> None:
    try:
        with tarfile.open(archive) as tf:
            for member in tf.getmembers():
                if member.issym() or member.islnk():
                    raise UnsafeEntryError(f"归档含符号链接/硬链接，拒绝解压：{member.name}")
                if not (member.isfile() or member.isdir()):
                    raise UnsafeEntryError(f"归档含不支持的条目类型（设备/管道等）：{member.name}")
                rel = safe_relative(member.name, "归档条目")
                target = ensure_within(dest, dest / rel)
                if member.isdir():
                    target.mkdir(parents=True, exist_ok=True)
                    continue
                budget[0] += member.size
                if budget[0] > MAX_TOTAL_BYTES:
                    raise ManifestInvalidError(f"归档解压后超过上限 {MAX_TOTAL_BYTES} 字节：{archive.name}")
                source = tf.extractfile(member)
                if source is None:
                    raise ManifestInvalidError(f"归档条目不可读：{member.name}")
                target.parent.mkdir(parents=True, exist_ok=True)
                with source, target.open("wb") as out:
                    shutil.copyfileobj(source, out, 1024 * 1024)
    except tarfile.TarError as exc:
        raise ManifestInvalidError(f"归档损坏，无法解压：{archive.name}（{exc}）") from exc


def extract_archive(archive: Path, dest: Path) -> None:
    dest.mkdir(parents=True, exist_ok=True)
    lowered = archive.name.lower()
    budget = [0]
    if lowered.endswith(".zip"):
        _extract_zip(archive, dest, budget)
        return
    if any(lowered.endswith(suffix) for suffix in ARCHIVE_SUFFIXES if suffix != ".zip"):
        _extract_tar(archive, dest, budget)
        return
    raise ManifestInvalidError(f"不支持的归档格式：{archive.name}")


@dataclass
class ProcessRecord:

    name: str
    version: str
    entry: str
    child: subprocess.Popen[bytes]
    port: int
    base_url: str
    started_at: str
    log_path: Path
    log_handle: Any
    stopping: bool = False
    started_mono: float = field(default_factory=time.monotonic)

    def alive(self) -> bool:
        return self.child.poll() is None

    def snapshot(self, *, restarts: int = 0) -> dict[str, Any]:
        return {
            "name": self.name,
            "version": self.version,
            "entry": self.entry,
            "running": self.alive(),
            "pid": self.child.pid,
            "port": self.port,
            "baseUrl": self.base_url,
            "startedAt": self.started_at,
            "log": str(self.log_path),
            "exitCode": self.child.returncode,
            "restarts": restarts,
        }

    def terminate(self) -> None:
        if self.alive():
            try:
                self.child.terminate()
            except OSError:
                pass
            try:
                self.child.wait(timeout=STOP_TIMEOUT)
            except subprocess.TimeoutExpired:
                try:
                    self.child.kill()
                except OSError:
                    pass
                try:
                    self.child.wait(timeout=KILL_TIMEOUT)
                except subprocess.TimeoutExpired:
                    pass
        try:
            self.log_handle.close()
        except OSError:
            pass


class ComponentManager:

    def __init__(
        self,
        settings: Any = None,
        *,
        specs: Iterable[ComponentSpec] | None = None,
        env: Mapping[str, str] | None = None,
        data_dir: str | os.PathLike[str] | None = None,
        inference_proxy: str | None = None,
        source: ComponentSource | None = None,
    ) -> None:
        merged = dict(os.environ)
        merged.update({str(key): str(value) for key, value in (env or {}).items()})
        self._env = merged
        self.settings = settings

        raw_data_dir = data_dir if data_dir is not None else getattr(settings, "data_dir", None)
        self.data_dir = Path(raw_data_dir) if raw_data_dir else Path.cwd() / "chiron-local"
        if inference_proxy is not None:
            self.inference_proxy = str(inference_proxy)
        else:
            self.inference_proxy = str(getattr(settings, "inference_proxy", "") or "")

        self._specs: dict[str, ComponentSpec] = {}
        for spec in specs if specs is not None else default_specs():
            self._specs[spec.name] = spec
        self._source = source
        self._records: dict[str, ProcessRecord] = {}
        self._lock = threading.Lock()
        self._failed_ports: set[int] = set()
        self._supervised: set[str] = set()
        self._crash_counts: dict[str, int] = {}
        self._gave_up: dict[str, str] = {}
        self._supervisor: threading.Thread | None = None
        self._supervisor_stop = threading.Event()

    @property
    def component_root(self) -> Path:
        return self.data_dir / "components"

    def component_dir(self, name: str) -> Path:
        return self.component_root / safe_component_name(name)

    @property
    def log_dir(self) -> Path:
        return self.data_dir / "logs" / "components"

    def dir_lock(self) -> ComponentDirLock:
        return ComponentDirLock(self.component_root / ".lock")

    def specs(self) -> tuple[ComponentSpec, ...]:
        return tuple(self._specs.values())

    def _spec(self, raw: str) -> ComponentSpec:
        token = safe_component_name(raw)
        spec = self._specs.get(token)
        if spec is None:
            raise UnknownComponentError(f"未知组件：{raw}（可选：{' / '.join(self._specs) or '无'}）")
        return spec

    def source(self) -> ComponentSource | None:
        if self._source is None:
            self._source = resolve_source(self.settings, environ=self._env)
        return self._source

    def set_source(self, source: ComponentSource | None) -> None:
        self._source = source

    def require_source(self) -> ComponentSource:
        source = self.source()
        if source is None:
            raise SourceUnconfiguredError(
                f"未配置组件源：请把 {ENV_BASE_URL} 指向本地目录或 HTTP 基址后重启本地后端"
                "（例如 CHIRON_COMPONENT_BASE_URL=/path/to/components）",
            )
        return source

    def source_summary(self) -> dict[str, Any]:
        source = self.source()
        if source is None:
            return {
                "configured": False,
                "kind": "",
                "location": "",
                "available": False,
                "detail": f"未配置 {ENV_BASE_URL}（本地目录或 HTTP 基址）",
            }
        return source.describe()

    def installed(self, name: str) -> dict[str, Any] | None:
        token = safe_component_name(name)
        base = self.component_root / token
        if not base.is_dir():
            return None

        candidates: list[tuple[float, Path, dict[str, Any]]] = []
        for record_file in base.glob(f"*/{INSTALLED_NAME}"):
            try:
                data = json.loads(record_file.read_text("utf-8"))
                mtime = record_file.stat().st_mtime
            except (OSError, ValueError):
                continue
            if not isinstance(data, dict):
                continue
            candidates.append((mtime, record_file.parent, data))
        if candidates:
            candidates.sort(key=lambda item: item[0], reverse=True)
            _, path, data = candidates[0]
            args = data.get("args") if isinstance(data.get("args"), list) else []
            files = data.get("files") if isinstance(data.get("files"), list) else []
            entry = str(data.get("entry") or "")
            return {
                "name": token,
                "version": str(data.get("version") or ""),
                "entry": entry,
                "args": [str(arg) for arg in args],
                "health": str(data.get("health") or ""),
                "dir": str(path),
                "source": str(data.get("source") or ""),
                "sourceKind": str(data.get("sourceKind") or ""),
                "installedAt": str(data.get("installedAt") or ""),
                "files": files,
                "entryExists": bool(entry) and (path / entry).is_file() if entry else False,
                "manual": False,
            }

        manifest_file = base / MANIFEST_NAME
        if manifest_file.is_file():
            try:
                raw = json.loads(manifest_file.read_text("utf-8"))
            except (OSError, ValueError):
                return None
            if not isinstance(raw, dict):
                return None
            entry = str(raw.get("entry") or "")
            args = raw.get("args") if isinstance(raw.get("args"), list) else []
            return {
                "name": token,
                "version": str(raw.get("version") or ""),
                "entry": entry,
                "args": [str(arg) for arg in args],
                "health": "",
                "dir": str(base),
                "source": str(manifest_file),
                "sourceKind": "manual",
                "installedAt": "",
                "files": [],
                "entryExists": bool(entry) and (base / entry).is_file() if entry else False,
                "manual": True,
            }
        return None

    def record(self, name: str) -> ProcessRecord | None:
        token = safe_component_name(name)
        with self._lock:
            record = self._records.get(token)
            if record is not None and not record.alive():
                self._records.pop(token, None)
                return None
            return record

    def is_running(self, name: str) -> bool:
        return self.record(name) is not None

    def list(self) -> list[dict[str, Any]]:
        items: list[dict[str, Any]] = []
        for spec in self._specs.values():
            installed = self.installed(spec.name)
            record = self.record(spec.name)
            running = record is not None
            items.append(
                {
                    "name": spec.name,
                    "title": spec.title,
                    "description": spec.description,
                    "version": installed["version"] if installed else "",
                    "installed": installed is not None,
                    "running": running,
                    "sizeBytes": dir_size(self.component_dir(spec.name)),
                    "entry": installed["entry"] if installed else "",
                    "dir": str(self.component_dir(spec.name)),
                    "pid": record.child.pid if record else None,
                    "baseUrl": record.base_url if record else "",
                    "restarts": self._crash_counts.get(spec.name, 0),
                    "supervisionGaveUp": self._gave_up.get(spec.name, ""),
                }
            )
        return items

    def status(self, name: str) -> dict[str, Any]:
        spec = self._spec(name)
        for item in self.list():
            if item["name"] == spec.name:
                return item
        raise UnknownComponentError(f"未知组件：{name}")

    def install(self, name: str) -> dict[str, Any]:
        spec = self._spec(name)
        if self.is_running(spec.name):
            raise AlreadyRunningError(f"组件 {spec.name} 正在运行，请先停止再安装")
        source = self.require_source()

        raw_manifest = source.read_manifest(spec.name)
        manifest_signature.verify_manifest_signature(raw_manifest)
        manifest = parse_manifest(raw_manifest, spec.name)

        staging_root = self.component_root / ".tmp"
        staging_root.mkdir(parents=True, exist_ok=True)
        staging = Path(tempfile.mkdtemp(prefix=f"{spec.name}-{manifest.version}-", dir=str(staging_root)))
        payload = staging / "payload"
        payload.mkdir()
        installed_files: list[dict[str, Any]] = []
        total = 0

        try:
            for item in manifest.files:
                data = source.read_file(spec.name, item.rel)
                total += len(data)
                if total > MAX_TOTAL_BYTES:
                    raise SourceUnavailableError(f"组件 {spec.name} 的文件总量超过上限 {MAX_TOTAL_BYTES} 字节")
                digest = sha256_hex(data)
                if digest != item.sha256:
                    raise IntegrityFailedError(
                        f"组件 {spec.name} 的文件 {item.rel} 校验失败：期望 {item.sha256}，实际 {digest}",
                        file=item.rel,
                        expected=item.sha256,
                        actual=digest,
                    )
                target = ensure_within(payload, payload / item.rel)
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_bytes(data)
                installed_files.append({"path": item.rel, "sha256": digest, "bytes": len(data)})

            for item in manifest.files:
                if not is_archive(item.rel):
                    continue
                archive = ensure_within(payload, payload / item.rel)
                extract_archive(archive, payload)
                archive.unlink()

            entry_path = ensure_within(payload, payload / manifest.entry)
            if not entry_path.is_file():
                raise ManifestInvalidError(
                    f"组件 {spec.name} 的 entry 在安装包里不存在：{manifest.entry}"
                    "（若 entry 在归档内，请确认 manifest.entry 是解压后的相对路径）"
                )

            version_dir = self.component_dir(spec.name) / manifest.version
            with self.dir_lock():
                if version_dir.exists():
                    shutil.rmtree(version_dir)
                version_dir.parent.mkdir(parents=True, exist_ok=True)
                shutil.move(str(payload), str(version_dir))

                record = {
                    "name": spec.name,
                    "version": manifest.version,
                    "entry": manifest.entry,
                    "args": list(manifest.args),
                    "health": manifest.health_path,
                    "files": installed_files,
                    "source": source.location,
                    "sourceKind": source.kind,
                    "installedAt": _utc_now(),
                }
                (version_dir / INSTALLED_NAME).write_text(
                    json.dumps(record, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
                )
                (version_dir / MANIFEST_NAME).write_text(
                    json.dumps(dict(manifest.raw), ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
                )
                self._prune_other_versions(spec.name, manifest.version)
        finally:
            shutil.rmtree(staging, ignore_errors=True)

        return {
            "name": spec.name,
            "version": manifest.version,
            "installed": True,
            "dir": str(self.component_dir(spec.name) / manifest.version),
            "entry": manifest.entry,
            "args": list(manifest.args),
            "files": installed_files,
            "source": source.location,
            "installedAt": record["installedAt"],
            "requiresSource": False,
        }

    def _prune_other_versions(self, name: str, keep_version: str) -> None:
        base = self.component_dir(name)
        if not base.is_dir():
            return
        for child in base.iterdir():
            if child.name == keep_version or not child.is_dir():
                continue
            if not (child / INSTALLED_NAME).is_file():
                continue
            shutil.rmtree(child, ignore_errors=True)

    def start(self, name: str, *, health_timeout: float | None = None) -> dict[str, Any]:
        spec = self._spec(name)
        existing = self.record(spec.name)
        if existing is not None:
            with self._lock:
                self._supervised.add(spec.name)
                self._gave_up.pop(spec.name, None)
            return existing.snapshot(restarts=self._crash_counts.get(spec.name, 0))

        installed = self.installed(spec.name)
        if installed is None:
            raise NotInstalledError(
                f"组件 {spec.name} 未安装；先调用 POST /v1/components/{spec.name}/install"
                f"（安装目录：{self.component_dir(spec.name)}）"
            )
        if not installed["entry"]:
            raise ManifestInvalidError(f"组件 {spec.name} 的 manifest 缺少 entry，无法启动")
        version_dir = Path(installed["dir"])
        entry = ensure_within(version_dir, version_dir / installed["entry"])
        if not entry.is_file():
            raise NotInstalledError(f"组件 {spec.name} 的 entry 不存在：{entry}")

        failures: list[str] = []
        last_error: ComponentError | None = None
        for attempt in range(1, PORT_ATTEMPTS + 1):
            port = free_port(exclude=self._failed_ports)
            try:
                snapshot = self._start_once(spec, installed, entry, port, health_timeout, attempt)
            except ComponentError as exc:
                last_error = exc
                self._failed_ports.add(port)
                failures.append(f"第 {attempt} 次（端口 {port}）：{exc}")
                if not bool(getattr(exc, "retryable", False)) or attempt >= PORT_ATTEMPTS:
                    break
            else:
                with self._lock:
                    self._supervised.add(spec.name)
                    self._gave_up.pop(spec.name, None)
                return snapshot

        if last_error is None:
            raise StartFailedError(f"组件 {spec.name} 启动失败：没有可用的启动尝试")
        if len(failures) <= 1:
            raise last_error
        raise StartFailedError(
            f"组件 {spec.name} 启动失败：已换端口重试 {len(failures)} 次仍未就绪。"
            f"最后一次：{last_error}\n" + "\n".join(f"  - {item}" for item in failures),
            attempts=failures,
        ) from last_error

    def _start_once(
        self,
        spec: ComponentSpec,
        installed: Mapping[str, Any],
        entry: Path,
        port: int,
        health_timeout: float | None,
        attempt: int,
    ) -> dict[str, Any]:
        argv = self._command(entry, installed.get("args") or [])
        child_env = self._child_env(spec, installed["version"], port)
        self.log_dir.mkdir(parents=True, exist_ok=True)
        log_path = self.log_dir / f"{spec.name}.log"
        handle = log_path.open("ab")
        if attempt > 1:
            handle.write(f"\n=== chiron: 第 {attempt}/{PORT_ATTEMPTS} 次启动（端口 {port}）===\n".encode())
            handle.flush()
        creationflags = getattr(subprocess, "CREATE_NO_WINDOW", 0) if os.name == "nt" else 0
        try:
            child = subprocess.Popen(  # noqa: S603 —— 命令来自已校验的 manifest，不是用户输入拼接
                argv,
                cwd=str(Path(installed["dir"])),
                env=child_env,
                stdin=subprocess.DEVNULL,
                stdout=handle,
                stderr=subprocess.STDOUT,
                creationflags=creationflags,
            )
        except OSError as exc:
            handle.close()
            raise StartFailedError(
                f"组件 {spec.name} 启动失败（{argv[0]}）：{exc}", retryable=False
            ) from exc

        record = ProcessRecord(
            name=spec.name,
            version=installed["version"],
            entry=installed["entry"],
            child=child,
            port=port,
            base_url=component_base_url(port),
            started_at=_utc_now(),
            log_path=log_path,
            log_handle=handle,
        )
        with self._lock:
            self._records[spec.name] = record

        health = {"path": installed.get("health") or "", "checked": False, "ok": False}
        if health["path"]:
            timeout = health_timeout if health_timeout is not None else DEFAULT_HEALTH_TIMEOUT
            try:
                _wait_health(record, str(health["path"]), timeout)
            except ComponentError:
                record.terminate()
                with self._lock:
                    self._records.pop(spec.name, None)
                raise
            health["checked"] = True
            health["ok"] = True

        snapshot = record.snapshot()
        snapshot["attempt"] = attempt
        snapshot["health"] = health
        return snapshot

    def _command(self, entry: Path, args: Sequence[str]) -> list[str]:
        suffix = entry.suffix.lower()
        if suffix == ".py":
            return [self._python(), str(entry), *args]
        if suffix in {".js", ".cjs", ".mjs"}:
            node = self._env.get(ENV_NODE) or shutil.which("node") or "node"
            return [node, str(entry), *args]
        if suffix in {".exe", ".bat", ".cmd", ".sh", ".com", ""}:
            return [str(entry), *args]
        if os.access(entry, os.X_OK):
            return [str(entry), *args]
        raise UnsupportedEntryError(
            f"不支持的组件入口类型：{entry.name}（支持 .py / .js / 可执行文件，或用 CHIRON_PYTHON 指定解释器）"
        )

    def _python(self) -> str:
        return self._env.get(ENV_PYTHON) or sys.executable or "python"

    def _child_env(self, spec: ComponentSpec, version: str, port: int) -> dict[str, str]:
        env = {key: value for key, value in self._env.items() if key not in {ENV_BASE_URL, ENV_BASE_URL_LOCAL}}
        env["CHIRON_DATA_DIR"] = str(self.data_dir)
        if self.inference_proxy:
            env["CHIRON_INFERENCE_PROXY"] = self.inference_proxy
        env["CHIRON_COMPONENT_NAME"] = spec.name
        env["CHIRON_COMPONENT_VERSION"] = version
        env["CHIRON_COMPONENT_PORT"] = str(port)
        env["CHIRON_COMPONENT_HOST"] = LOOPBACK_HOST
        for key, value in spec.env:
            env.setdefault(key, value)
        return env

    def stop(self, name: str) -> dict[str, Any]:
        spec = self._spec(name)
        record = self.record(spec.name)
        with self._lock:
            self._supervised.discard(spec.name)
            if record is not None:
                record.stopping = True
        if record is None:
            return {"name": spec.name, "running": False, "stopped": False, "detail": "组件未在运行"}
        pid = record.child.pid
        record.terminate()
        with self._lock:
            self._records.pop(spec.name, None)
        return {
            "name": spec.name,
            "running": False,
            "stopped": True,
            "pid": pid,
            "exitCode": record.child.returncode,
            "log": str(record.log_path),
        }

    def stop_all(self) -> list[dict[str, Any]]:
        with self._lock:
            names = list(self._records)
            self._supervised.clear()
        results = []
        for name in names:
            try:
                results.append(self.stop(name))
            except ComponentError as exc:  # pragma: no cover —— 已知组件才会进 records
                results.append({"name": name, "running": False, "stopped": False, "detail": str(exc)})
        return results

    def start_supervisor(self) -> None:
        with self._lock:
            if self._supervisor is not None and self._supervisor.is_alive():
                return
            self._supervisor_stop.clear()
            thread = threading.Thread(
                target=self._supervise_loop,
                name="chiron-component-supervisor",
                daemon=True,
            )
            self._supervisor = thread
        thread.start()

    def stop_supervisor(self, *, timeout: float | None = None) -> bool:
        with self._lock:
            thread = self._supervisor
            self._supervisor = None
            self._supervisor_stop.set()
        if thread is None:
            return True
        thread.join(timeout if timeout is not None else STOP_TIMEOUT)
        return not thread.is_alive()

    def _supervise_loop(self) -> None:
        while not self._supervisor_stop.wait(SUPERVISE_INTERVAL):
            try:
                self.supervise_once()
            except Exception:  # noqa: BLE001 —— 监督线程不能因为单次异常就死掉
                continue

    def supervise_once(self) -> list[str]:
        with self._lock:
            names = sorted(self._supervised)
        restarted: list[str] = []
        for name in names:
            try:
                if self._supervise_one(name):
                    restarted.append(name)
            except ComponentError:
                continue
        return restarted

    def _supervise_one(self, name: str) -> bool:
        with self._lock:
            if name not in self._supervised:
                return False
            record = self._records.get(name)
            if record is not None and not record.alive():
                self._records.pop(name, None)
                record = None
            if record is not None and record.stopping:
                return False

        if record is not None:
            if time.monotonic() - record.started_mono >= STABLE_UPTIME:
                with self._lock:
                    self._crash_counts.pop(name, None)
            return False

        with self._lock:
            if name not in self._supervised:
                return False
            count = self._crash_counts.get(name, 0) + 1
            self._crash_counts[name] = count
            if count > MAX_CRASH_RESTARTS:
                self._gave_up[name] = f"连续崩溃 {count} 次（上限 {MAX_CRASH_RESTARTS}），已停止自动拉起"
                self._supervised.discard(name)
                return False
            delay = RESTART_BACKOFF[min(count - 1, len(RESTART_BACKOFF) - 1)]

        if self._supervisor_stop.wait(delay):
            return False
        with self._lock:
            if name not in self._supervised:
                return False
        try:
            self.start(name)
        except ComponentError:
            return False
        return True

    def remove(self, name: str) -> dict[str, Any]:
        spec = self._spec(name)
        if self.is_running(spec.name):
            raise AlreadyRunningError(f"组件 {spec.name} 正在运行，请先停止再卸载")
        base = self.component_dir(spec.name)
        if not base.is_dir():
            raise NotInstalledError(f"组件 {spec.name} 未安装（{base} 不存在）")
        try:
            with self.dir_lock():
                shutil.rmtree(base)
        except OSError as exc:
            raise ComponentError(f"组件 {spec.name} 卸载失败：{exc}") from exc
        return {"name": spec.name, "removed": True, "dir": str(base)}


def _http_ok(url: str, timeout: float) -> bool:
    try:
        with urllib.request.urlopen(url, timeout=timeout) as response:  # noqa: S310 —— 只探 loopback
            return 200 <= int(getattr(response, "status", 200)) < 300
    except (urllib.error.URLError, OSError, ValueError):
        return False


def _wait_health(record: ProcessRecord, path: str, timeout: float) -> None:
    url = f"{record.base_url}{path}"
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if not record.alive():
            tail = _read_log_tail(record.log_path)
            conflict = is_port_conflict(tail)
            hint = "，日志像端口/地址被占用" if conflict else ""
            detail = f"（日志末尾：{tail}）" if tail else ""
            raise StartFailedError(
                f"组件 {record.name} 启动后立即退出（退出码 {record.child.returncode}）{hint}，"
                f"日志：{record.log_path}{detail}",
                retryable=True,
                port_conflict=conflict,
            )
        if _http_ok(url, timeout=1.0):
            return
        time.sleep(HEALTH_INTERVAL)
    tail = _read_log_tail(record.log_path)
    detail = f"（日志末尾：{tail}）" if tail else ""
    raise StartFailedError(
        f"组件 {record.name} 在 {timeout:.1f}s 内没有响应 {url}，日志：{record.log_path}{detail}",
        retryable=True,
        port_conflict=is_port_conflict(tail),
    )


def _read_log_tail(path: Path, limit: int = LOG_TAIL_BYTES) -> str:
    try:
        with path.open("rb") as handle:
            handle.seek(0, os.SEEK_END)
            size = handle.tell()
            handle.seek(max(0, size - limit))
            return handle.read().decode("utf-8", "replace").strip()
    except OSError:
        return ""


def _utc_now() -> str:
    from datetime import UTC, datetime

    return datetime.now(UTC).isoformat()


__all__ = [
    "ARCHIVE_SUFFIXES",
    "AlreadyRunningError",
    "ComponentError",
    "ComponentManager",
    "ComponentManifest",
    "ComponentSource",
    "ComponentSpec",
    "ENV_BASE_URL",
    "ENV_BASE_URL_LOCAL",
    "ENV_NODE",
    "ENV_PYTHON",
    "FileSpec",
    "INSTALLED_NAME",
    "IntegrityFailedError",
    "InvalidComponentNameError",
    "MANIFEST_NAME",
    "ManifestInvalidError",
    "NotInSourceError",
    "NotInstalledError",
    "ProcessRecord",
    "SourceUnavailableError",
    "SourceUnconfiguredError",
    "StartFailedError",
    "UnknownComponentError",
    "UnsafeEntryError",
    "UnsupportedEntryError",
    "default_specs",
    "dir_size",
    "ensure_within",
    "extract_archive",
    "component_base_url",
    "free_port",
    "is_archive",
    "is_port_conflict",
    "PORT_ATTEMPTS",
    "LOOPBACK_HOST",
    "parse_manifest",
    "resolve_source",
    "safe_component_name",
    "safe_relative",
    "sha256_hex",
]
