from __future__ import annotations

import asyncio
import contextlib
import hmac
import importlib.util
import json
import logging
import os
import platform as platform_module
import re
import shutil
import sys
import time
import uuid
from collections.abc import Callable
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any
from urllib.parse import quote

import httpx
from fastapi import APIRouter, Depends, HTTPException, Query, Request
from pydantic import BaseModel, Field

from app.config import DEFAULT_TENANT_ID, settings
from app.db import get_pool
from app.http_client import shared_client

logger = logging.getLogger(__name__)


_NAME_PATTERN = r"[A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?"

PIP_SPEC_RE = re.compile(rf"^{_NAME_PATTERN}(?:[<>=!~]=?[A-Za-z0-9.*+_-]+)?$")

PACKAGE_NAME_RE = re.compile(rf"^{_NAME_PATTERN}$")

MAX_SPEC_LEN = 128
MAX_PACKAGE_NAME_LEN = 128

LIST_TIMEOUT_SECONDS = 30.0
INSTALL_TIMEOUT_SECONDS = 300.0
UNINSTALL_TIMEOUT_SECONDS = 120.0

MAX_OUTPUT_BYTES = 64 * 1024
MAX_JOB_LOG_CHARS = 8000
MAX_PACKAGES = 2000

PYPI_JSON_URL = "https://pypi.org/pypi/{name}/json"
PYPI_TIMEOUT_SECONDS = 8.0
PYPI_CACHE_TTL_SECONDS = 60.0
PYPI_CACHE_MAX_ENTRIES = 200

MAX_JOBS = 50
JOB_RETENTION_SECONDS = 3600.0

SNAPSHOT_DIRNAME = "deps-snapshots"
MAX_SNAPSHOTS = 20
MAX_RESTORE_INSTALLS = 50
RESTORE_INSTALL_TIMEOUT_SECONDS = 900.0
MAX_SNAPSHOT_LABEL_LEN = 120
SNAPSHOT_SCHEMA_VERSION = 1

DEPS_SNAPSHOT_TABLE = "deps_snapshots"
SNAPSHOT_STORAGE_PG = "pg"
SNAPSHOT_STORAGE_FILE = "file"

CONFLICT_CHECK_TIMEOUT_SECONDS = 30.0
MAX_CONFLICT_OUTPUT_CHARS = 4000

TOOL_UV = "uv"
TOOL_PIP = "pip"
TOOL_METADATA = "metadata"
TOOL_KINDS = (TOOL_UV, TOOL_PIP, TOOL_METADATA)

NO_MUTATION_TOOL_MESSAGE = (
    "运行环境未包含 pip/uv，请安装 uv 或设置 CHIRON_UV_BIN"
)
READ_ONLY_TOOL_HINT = (
    "当前只能用标准库元数据读取已安装包（无 pip/uv），安装与卸载不可用；"
    "请安装 uv 或设置 CHIRON_UV_BIN"
)

RESOURCES_DIR_ENV = "CHIRON_RESOURCES_DIR"
UV_BIN_ENV = "CHIRON_UV_BIN"

_UV_UNSUPPORTED_RE = re.compile(
    r"unrecognized subcommand|unsupported subcommand|unexpected argument|no such command",
    re.IGNORECASE,
)

SNAPSHOT_ID_RE = re.compile(r"^\d{8}T\d{9}Z-[a-z0-9]{6}$")

router = APIRouter(prefix="/internal/deps", tags=["deps"])




def require_internal_token(request: Request) -> None:
    expected = (settings.internal_token or "").strip()
    if not expected:
        raise HTTPException(
            status_code=503,
            detail="INTERNAL_TOKEN is not configured on the engine; refusing dependency management",
        )
    provided = request.headers.get("X-Internal-Token", "")
    if not provided or not hmac.compare_digest(provided, expected):
        raise HTTPException(status_code=401, detail="invalid internal token")




def resolve_identity(request: Request) -> tuple[int, str]:
    tenant_raw: Any = getattr(request.state, "tenant_id", None)
    if tenant_raw in (None, ""):
        tenant_raw = request.headers.get("X-Tenant-Id", "")
    try:
        tenant_id = int(tenant_raw)
    except (TypeError, ValueError):
        tenant_id = 0
    if tenant_id <= 0:
        tenant_id = DEFAULT_TENANT_ID

    user_id = str(
        getattr(request.state, "user_id", None)
        or request.headers.get("X-User-Id", "")
        or request.query_params.get("user_id", "")
    ).strip()
    return tenant_id, user_id[:64]




@dataclass(frozen=True)
class ConflictCheck:

    ok: bool
    output: str
    timed_out: bool = False
    skipped: bool = False
    note: str = ""
    tool: str = ""


async def check_dependency_conflicts() -> ConflictCheck:
    run = await _run_tool("check", timeout=CONFLICT_CHECK_TIMEOUT_SECONDS)
    if not run.ran:
        return ConflictCheck(ok=True, output="", skipped=True, note=run.skipped_reason, tool=run.tool.kind)
    result = run.result
    assert result is not None
    if result.timed_out:
        return ConflictCheck(ok=True, output="", timed_out=True, tool=run.tool.kind)
    if result.ok:
        return ConflictCheck(ok=True, output="", tool=run.tool.kind)
    if run.tool.kind == TOOL_UV and uv_check_unsupported(result):
        return ConflictCheck(
            ok=True,
            output="",
            skipped=True,
            note="uv pip check is unavailable in this uv build; dependency pre-check skipped",
            tool=run.tool.kind,
        )
    text = redact_output(result.output or "").strip()
    return ConflictCheck(
        ok=False, output=text[-MAX_CONFLICT_OUTPUT_CHARS:], tool=run.tool.kind
    )


def conflict_http_exception(check: ConflictCheck) -> HTTPException:
    return HTTPException(
        status_code=409,
        detail={
            "error": (
                "dependency conflicts detected: the current environment is already broken, "
                "so installing or restoring on top of it is unsafe"
            ),
            "conflicts": check.output or "pip check exited with a non-zero status",
            "hint": "run `pip check` with the engine interpreter and resolve the listed requirements first",
        },
    )




def pip_spec_ok(spec: str) -> bool:
    return PIP_SPEC_RE.fullmatch(spec) is not None


def package_name_ok(name: str) -> bool:
    return PACKAGE_NAME_RE.fullmatch(name) is not None


def validate_pip_spec(raw: str) -> str:
    spec = (raw or "").strip()
    if not spec:
        raise ValueError("spec is required")
    if len(spec) > MAX_SPEC_LEN:
        raise ValueError(f"spec is too long (max {MAX_SPEC_LEN} characters)")
    if not pip_spec_ok(spec):
        raise ValueError(
            "spec must be a package name optionally followed by one version operator "
            "(examples: requests, requests==2.31.0, requests>=2.31); "
            "spaces, semicolons, URLs, local paths, -r/-e options and extras are not allowed"
        )
    return spec


def validate_package_name(raw: str) -> str:
    name = (raw or "").strip()
    if not name:
        raise ValueError("name is required")
    if len(name) > MAX_PACKAGE_NAME_LEN:
        raise ValueError(f"name is too long (max {MAX_PACKAGE_NAME_LEN} characters)")
    if not package_name_ok(name):
        raise ValueError(
            "name must start and end with a letter or digit and contain only letters, "
            "digits, dot, underscore or hyphen (no version specifiers, spaces, paths or URLs)"
        )
    return name




@dataclass(frozen=True)
class PipResult:

    ok: bool
    returncode: int
    output: str
    timed_out: bool = False
    truncated: bool = False


def build_pip_command(args: list[str]) -> list[str]:
    return [sys.executable, "-m", "pip", *args]




@dataclass(frozen=True)
class PackageTool:

    kind: str
    path: str = ""
    reason: str = ""

    @property
    def can_mutate(self) -> bool:
        return self.kind in (TOOL_UV, TOOL_PIP)


def uv_executable_name() -> str:
    return "uv.exe" if os.name == "nt" else "uv"


def uv_platform_key() -> str:
    platform = "win32" if sys.platform.startswith("win") else ("darwin" if sys.platform == "darwin" else "linux")
    raw = (platform_module.machine() or "").lower()
    if raw in ("amd64", "x86_64", "x64"):
        arch = "x64"
    elif raw in ("arm64", "aarch64"):
        arch = "arm64"
    elif raw in ("i386", "i686", "x86"):
        arch = "x86"
    else:
        arch = raw or "x64"
    return f"{platform}-{arch}"


def resources_dir() -> Path | None:
    raw = (os.environ.get(RESOURCES_DIR_ENV) or "").strip()
    if not raw:
        return None
    return Path(raw)


def uv_candidates() -> list[tuple[str, Path]]:
    exe = uv_executable_name()
    out: list[tuple[str, Path]] = []

    explicit = (os.environ.get(UV_BIN_ENV) or "").strip()
    if explicit:
        out.append((f"env {UV_BIN_ENV}", Path(explicit)))

    root = resources_dir()
    if root is not None:
        out.append((f"{RESOURCES_DIR_ENV}/uv", root / "uv" / uv_platform_key() / exe))
        out.append((f"{RESOURCES_DIR_ENV}/uv", root / "uv" / exe))
        try:
            out.extend(
                (f"{RESOURCES_DIR_ENV}/uv/*", child / exe)
                for child in sorted((root / "uv").iterdir())
                if child.is_dir()
            )
        except OSError:
            pass

    which = shutil.which("uv") or shutil.which(exe)
    if which:
        out.append(("PATH", Path(which)))

    try:
        interp = Path(sys.executable).resolve()
    except OSError:  # pragma: no cover - resolve 失败极罕见
        interp = Path(sys.executable)
    for base in list(interp.parents)[:4]:
        out.append(("runtime sibling", base / exe))
        out.append(("runtime sibling", base / "Scripts" / exe))
        out.append(("runtime sibling", base / "bin" / exe))
        out.append(("runtime sibling", base / "uv" / uv_platform_key() / exe))
        out.append(("runtime sibling", base / "uv" / exe))
    return out


def resolve_uv_bin() -> str:
    for source, candidate in uv_candidates():
        try:
            if candidate.is_file():
                return str(candidate)
        except OSError:  # pragma: no cover - 权限/路径异常按"不可用"处理
            logger.debug("uv candidate %s unreadable (%s)", candidate, source)
    return ""


def pip_module_available() -> bool:
    try:
        return importlib.util.find_spec("pip") is not None
    except (ImportError, ValueError):  # pragma: no cover - 解释器自身残缺
        return False


def resolve_package_tool() -> PackageTool:
    uv = resolve_uv_bin()
    if uv:
        return PackageTool(TOOL_UV, path=uv, reason=f"found uv at {uv}")
    missing_uv = f"uv not found (checked {UV_BIN_ENV}, {RESOURCES_DIR_ENV}, PATH, runtime dir)"
    if pip_module_available():
        return PackageTool(TOOL_PIP, reason=f"{missing_uv}; falling back to python -m pip")
    return PackageTool(
        TOOL_METADATA,
        reason=f"{missing_uv}; python -m pip is unavailable (no pip module in this interpreter)",
    )


def build_uv_command(action: str, operands: list[str], uv_bin: str) -> list[str]:
    base = [uv_bin, "pip", action, "--python", sys.executable]
    if action == "list":
        return [*base, "--format", "json"]
    return [*base, *operands]


def build_pip_action_command(action: str, operands: list[str]) -> list[str]:
    if action == "list":
        return ["list", "--format=json", "--disable-pip-version-check"]
    if action == "install":
        return ["install", "--no-input", "--disable-pip-version-check", *operands]
    if action == "uninstall":
        return ["uninstall", "--yes", "--no-input", "--disable-pip-version-check", *operands]
    return [action, *operands]


def uv_check_unsupported(result: PipResult) -> bool:
    if result.ok or result.timed_out:
        return False
    return _UV_UNSUPPORTED_RE.search(result.output or "") is not None


def list_metadata_packages() -> list[dict[str, str]]:
    from importlib import metadata as importlib_metadata

    by_name: dict[str, dict[str, str]] = {}
    try:
        distributions = list(importlib_metadata.distributions())
    except Exception as exc:  # noqa: BLE001 - 元数据目录损坏的形态无法穷举
        logger.warning("importlib.metadata unavailable: %s: %s", type(exc).__name__, exc)
        return []
    for dist in distributions:
        try:
            name = str(dist.metadata["Name"] or "").strip()
            version = str(dist.version or "").strip()
        except Exception:  # noqa: BLE001 - 单个损坏的 dist-info 不该拖垮整个列表
            continue
        if not name or not version:
            continue
        by_name.setdefault(name.lower(), {"name": name, "version": version})
    return [by_name[key] for key in sorted(by_name)][:MAX_PACKAGES]


_PIP_ENV_ALLOW = frozenset(
    {
        "PATH",
        "HOME",
        "USERPROFILE",
        "TEMP",
        "TMP",
        "SYSTEMROOT",
        "SYSTEMDRIVE",
        "WINDIR",
        "APPDATA",
        "LOCALAPPDATA",
        "PROGRAMDATA",
        "PATHEXT",
        "COMSPEC",
        "VIRTUAL_ENV",
        "SSL_CERT_FILE",
        "SSL_CERT_DIR",
        "REQUESTS_CA_BUNDLE",
        "CURL_CA_BUNDLE",
        "HTTP_PROXY",
        "HTTPS_PROXY",
        "NO_PROXY",
        "http_proxy",
        "https_proxy",
        "no_proxy",
    }
)

_URL_USERINFO_RE = re.compile(r"(?P<scheme>[A-Za-z][A-Za-z0-9+.\-]*://)[^/\s:@]+(?::[^/\s@]*)?@")


def redact_output(text: str) -> str:
    return _URL_USERINFO_RE.sub(r"\g<scheme>***@", text)


def _pip_env() -> dict[str, str]:
    env = {
        k: v
        for k, v in os.environ.items()
        if k in _PIP_ENV_ALLOW or k.startswith("PIP_") or k.startswith("UV_")
    }
    env["PIP_DISABLE_PIP_VERSION_CHECK"] = "1"
    env["PIP_NO_INPUT"] = "1"
    env["PIP_PROGRESS_BAR"] = "off"
    env["PYTHONUNBUFFERED"] = "1"
    return env


async def _run_process(
    command: list[str],
    *,
    timeout: float,
    on_line: Callable[[str], None] | None = None,
    label: str = "pip",
) -> PipResult:
    try:
        proc = await asyncio.create_subprocess_exec(
            *command,
            stdin=asyncio.subprocess.DEVNULL,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.STDOUT,
            env=_pip_env(),
        )
    except OSError as exc:
        return PipResult(ok=False, returncode=-1, output=f"failed to start {label}: {exc}")

    stdout = proc.stdout
    if stdout is None:  # pragma: no cover - 由 PIPE 保证非 None
        return PipResult(ok=False, returncode=-1, output=f"{label} stdout is unavailable")

    collected: list[str] = []
    collected_bytes = 0
    truncated = False
    timed_out = False

    async def _drain() -> None:
        nonlocal collected_bytes, truncated
        while True:
            raw = await stdout.readline()
            if not raw:
                return
            text = redact_output(raw.decode("utf-8", errors="replace"))
            if on_line is not None:
                on_line(text)
            if collected_bytes < MAX_OUTPUT_BYTES:
                collected.append(text)
                collected_bytes += len(raw)
            elif not truncated:
                truncated = True

    try:
        async with asyncio.timeout(timeout):
            await _drain()
            returncode = await proc.wait()
    except TimeoutError:
        timed_out = True
        with contextlib.suppress(ProcessLookupError):
            proc.kill()
        with contextlib.suppress(Exception):
            await proc.wait()
        returncode = -9

    output = "".join(collected)
    if truncated:
        output += "\n… (output truncated)\n"
    return PipResult(
        ok=returncode == 0 and not timed_out,
        returncode=returncode,
        output=output,
        timed_out=timed_out,
        truncated=truncated,
    )


async def _run_pip(
    args: list[str],
    *,
    timeout: float,
    on_line: Callable[[str], None] | None = None,
) -> PipResult:
    return await _run_process(
        build_pip_command(args), timeout=timeout, on_line=on_line, label="pip"
    )


async def _run_uv(
    args: list[str],
    *,
    timeout: float,
    on_line: Callable[[str], None] | None = None,
) -> PipResult:
    return await _run_process(args, timeout=timeout, on_line=on_line, label="uv")


@dataclass(frozen=True)
class ToolRun:

    tool: PackageTool
    result: PipResult | None = None
    skipped_reason: str = ""

    @property
    def ran(self) -> bool:
        return self.result is not None


async def _run_tool(
    action: str,
    operands: list[str] | None = None,
    *,
    timeout: float,
    on_line: Callable[[str], None] | None = None,
) -> ToolRun:
    tool = resolve_package_tool()
    ops = list(operands or [])
    if tool.kind == TOOL_UV:
        return ToolRun(tool, await _run_uv(
            build_uv_command(action, ops, tool.path), timeout=timeout, on_line=on_line
        ))
    if tool.kind == TOOL_PIP:
        return ToolRun(tool, await _run_pip(
            build_pip_action_command(action, ops), timeout=timeout, on_line=on_line
        ))
    reason = READ_ONLY_TOOL_HINT if action == "list" else NO_MUTATION_TOOL_MESSAGE
    return ToolRun(tool, None, skipped_reason=reason)


def tool_unavailable_exception(tool: PackageTool, action: str) -> HTTPException:
    return HTTPException(
        status_code=503,
        detail={
            "error": NO_MUTATION_TOOL_MESSAGE,
            "tool": tool.kind,
            "action": action,
            "reason": tool.reason,
            "hint": (
                "the desktop runtime venv may have been created without pip; "
                "install uv (bundled at resources/uv/<platform>/uv) or point CHIRON_UV_BIN at it"
            ),
        },
    )




def _extract_json_array(text: str) -> str | None:
    start = text.find("[")
    end = text.rfind("]")
    if start == -1 or end == -1 or end < start:
        return None
    return text[start : end + 1]


def parse_pip_list(text: str) -> list[dict[str, str]]:
    payload = _extract_json_array(text)
    if payload is None:
        raise ValueError("pip list did not return a JSON array")
    try:
        data = json.loads(payload)
    except json.JSONDecodeError as exc:
        raise ValueError(f"pip list returned invalid JSON: {exc}") from exc
    if not isinstance(data, list):
        raise ValueError("pip list returned an unexpected JSON shape")

    by_name: dict[str, dict[str, str]] = {}
    for item in data:
        if not isinstance(item, dict):
            continue
        name = str(item.get("name") or "").strip()
        version = str(item.get("version") or "").strip()
        if not name or not version:
            continue
        by_name.setdefault(name.lower(), {"name": name, "version": version})
    packages = [by_name[key] for key in sorted(by_name)]
    return packages[:MAX_PACKAGES]



_pypi_cache: dict[str, tuple[float, dict[str, Any]]] = {}


def _cache_get(key: str) -> dict[str, Any] | None:
    hit = _pypi_cache.get(key)
    if hit is None:
        return None
    stored_at, value = hit
    if time.monotonic() - stored_at > PYPI_CACHE_TTL_SECONDS:
        _pypi_cache.pop(key, None)
        return None
    return value


def _cache_put(key: str, value: dict[str, Any]) -> None:
    if len(_pypi_cache) >= PYPI_CACHE_MAX_ENTRIES:
        for old_key in list(_pypi_cache)[: PYPI_CACHE_MAX_ENTRIES // 2]:
            _pypi_cache.pop(old_key, None)
    _pypi_cache[key] = (time.monotonic(), value)


async def _fetch_pypi(url: str) -> httpx.Response:
    headers = {"Accept": "application/json"}
    try:
        async with shared_client(timeout=PYPI_TIMEOUT_SECONDS) as client:
            return await client.get(url, headers=headers)
    except httpx.InvalidURL as exc:
        logger.warning("PyPI lookup: invalid proxy configuration (%s); retrying without env proxies", exc)
        async with httpx.AsyncClient(timeout=PYPI_TIMEOUT_SECONDS, trust_env=False) as direct:
            return await direct.get(url, headers=headers)


async def _lookup_pypi(name: str) -> dict[str, Any]:
    url = PYPI_JSON_URL.format(name=quote(name, safe=""))
    resp = await _fetch_pypi(url)
    if resp.status_code == 404:
        return {"query": name, "results": [], "count": 0, "found": False}
    if resp.status_code >= 500:
        raise httpx.HTTPStatusError(f"PyPI returned {resp.status_code}", request=resp.request, response=resp)
    resp.raise_for_status()

    try:
        payload = resp.json()
    except ValueError as exc:
        raise ValueError(f"PyPI returned non-JSON payload: {exc}") from exc
    info = payload.get("info") if isinstance(payload, dict) else None
    if not isinstance(info, dict):
        return {"query": name, "results": [], "count": 0, "found": False}

    project_url = str(info.get("project_url") or "")
    home_page = str(info.get("home_page") or "")
    entry = {
        "name": str(info.get("name") or name),
        "version": str(info.get("version") or ""),
        "summary": str(info.get("summary") or ""),
        "requires_python": str(info.get("requires_python") or ""),
        "homepage": home_page or project_url,
    }
    return {"query": name, "results": [entry], "count": 1, "found": True}




@dataclass
class DepJob:

    id: str
    kind: str
    target: str
    status: str = "queued"
    message: str = ""
    progress: int = 0
    output: str = ""
    returncode: int | None = None
    restart_required: bool = False
    created_at: float = field(default_factory=time.time)
    finished_at: float | None = None

    def to_dict(self) -> dict[str, Any]:
        return {
            "id": self.id,
            "kind": self.kind,
            "target": self.target,
            "status": self.status,
            "message": self.message,
            "progress": self.progress,
            "output": self.output,
            "returncode": self.returncode,
            "restart_required": self.restart_required,
            "created_at": self.created_at,
            "finished_at": self.finished_at,
        }


_jobs: dict[str, DepJob] = {}
_running_job_id: str | None = None
_job_tasks: set[asyncio.Task[None]] = set()


def _prune_jobs(now: float | None = None) -> None:
    current = now if now is not None else time.time()
    stale = [
        job_id
        for job_id, job in _jobs.items()
        if job.finished_at is not None and current - job.finished_at > JOB_RETENTION_SECONDS
    ]
    for job_id in stale:
        _jobs.pop(job_id, None)
    if len(_jobs) > MAX_JOBS:
        finished = sorted(
            (job for job in _jobs.values() if job.finished_at is not None),
            key=lambda job: job.finished_at or 0.0,
        )
        for job in finished[: len(_jobs) - MAX_JOBS]:
            _jobs.pop(job.id, None)


def _append_job_output(job: DepJob, text: str) -> None:
    combined = job.output + text
    if len(combined) > MAX_JOB_LOG_CHARS:
        combined = combined[-MAX_JOB_LOG_CHARS:]
    job.output = combined


async def _run_install_job(
    job: DepJob,
    spec: str,
    *,
    tenant_id: int = DEFAULT_TENANT_ID,
    user_id: str = "",
) -> None:
    global _running_job_id

    job.status = "running"
    job.progress = 5
    job.message = "checking dependency conflicts"
    try:
        conflicts = await check_dependency_conflicts()
        if not conflicts.ok:
            job.status = "failed"
            job.progress = 100
            job.message = "dependency conflicts detected; run pip check and resolve them first"
            job.output = conflicts.output
            return
        if conflicts.timed_out:
            _append_job_output(job, "dependency pre-check timed out; continuing with install")
        elif conflicts.skipped and conflicts.note:
            _append_job_output(job, f"dependency pre-check skipped: {conflicts.note}")
        job.message = "creating pre-install snapshot"
        job.progress = 10
        await _snapshot_before_mutation(job, f"install:{spec}", tenant_id=tenant_id, user_id=user_id)
        job.progress = 10
        run = await _run_tool(
            "install",
            [spec],
            timeout=INSTALL_TIMEOUT_SECONDS,
            on_line=lambda line: _append_job_output(job, line),
        )
        if not run.ran:
            job.status = "failed"
            job.progress = 100
            job.message = run.skipped_reason
            return
        job.message = f"running {run.tool.kind} install"
        result = run.result
        assert result is not None
        job.returncode = result.returncode
        if result.ok:
            job.status = "succeeded"
            job.progress = 100
            job.message = "installed"
            job.restart_required = True
        else:
            job.status = "failed"
            job.progress = 100
            job.message = (
                f"{run.tool.kind} install timed out after {int(INSTALL_TIMEOUT_SECONDS)}s"
                if result.timed_out
                else f"{run.tool.kind} install exited with code {result.returncode}"
            )
        if result.output and result.output not in job.output:
            _append_job_output(job, result.output[-2000:])
        logger.info(
            "deps install job finished",
            extra={"job_id": job.id, "spec": spec, "status": job.status},
        )
    except asyncio.CancelledError:
        job.status = "failed"
        job.message = "cancelled"
        raise
    except Exception as exc:  # noqa: BLE001 - 任何异常都要落到任务结果里，而不是消失
        job.status = "failed"
        job.message = f"unexpected error: {exc}"
        logger.warning("deps install job crashed: %s", exc)
    finally:
        job.finished_at = time.time()
        _running_job_id = None



class PipListError(RuntimeError):
    pass


def data_root() -> Path:
    configured = (getattr(settings, "data_dir", "") or "").strip()
    if configured:
        return Path(configured).expanduser()
    return Path(os.getcwd()) / "data"


def snapshot_root() -> Path:
    return data_root() / SNAPSHOT_DIRNAME


def snapshot_path(snapshot_id: str) -> Path:
    sid = (snapshot_id or "").strip()
    if not SNAPSHOT_ID_RE.fullmatch(sid):
        raise ValueError("invalid snapshot id")
    root = snapshot_root().resolve()
    target = (root / f"{sid}.json").resolve()
    if not target.is_relative_to(root):
        raise ValueError("snapshot id escapes the snapshot directory")
    return target


def new_snapshot_id(now: float | None = None) -> str:
    current = time.time() if now is None else now
    stamp = time.strftime("%Y%m%dT%H%M%S", time.gmtime(current))
    millis = int(current * 1000) % 1000
    return f"{stamp}{millis:03d}Z-{uuid.uuid4().hex[:6]}"


def normalize_label(raw: str) -> str:
    text = "".join(ch for ch in (raw or "") if ch.isprintable())
    return " ".join(text.split())[:MAX_SNAPSHOT_LABEL_LEN]


def build_snapshot_doc(
    packages: list[dict[str, str]],
    *,
    trigger: str,
    label: str = "",
    now: float | None = None,
) -> dict[str, Any]:
    current = time.time() if now is None else now
    sid = new_snapshot_id(current)
    return {
        "schema": SNAPSHOT_SCHEMA_VERSION,
        "id": sid,
        "created_at": current,
        "created_at_iso": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(current)),
        "trigger": trigger,
        "label": label,
        "python": sys.version.split()[0],
        "executable": sys.executable,
        "packages": packages,
        "package_count": len(packages),
    }


def persist_snapshot_file(doc: dict[str, Any]) -> dict[str, Any]:
    sid = str(doc["id"])
    doc = {**doc, "storage": SNAPSHOT_STORAGE_FILE}
    root = snapshot_root()
    root.mkdir(parents=True, exist_ok=True)
    target = snapshot_path(sid)
    tmp = target.with_suffix(".json.tmp")
    tmp.write_text(json.dumps(doc, ensure_ascii=False, indent=2), encoding="utf-8")
    tmp.replace(target)
    prune_snapshots()
    return doc


def write_snapshot(
    packages: list[dict[str, str]],
    *,
    trigger: str,
    label: str = "",
    now: float | None = None,
) -> dict[str, Any]:
    return persist_snapshot_file(
        build_snapshot_doc(packages, trigger=trigger, label=label, now=now)
    )


def prune_snapshots(keep: int = MAX_SNAPSHOTS) -> list[str]:
    root = snapshot_root()
    if not root.is_dir():
        return []
    files = sorted(
        (path for path in root.glob("*.json") if SNAPSHOT_ID_RE.fullmatch(path.stem)),
        key=lambda path: path.stem,
        reverse=True,
    )
    removed: list[str] = []
    for stale in files[keep:]:
        try:
            stale.unlink()
        except OSError as exc:  # pragma: no cover - 权限问题只影响清理
            logger.warning("deps snapshot prune failed for %s: %s", stale.name, exc)
            continue
        removed.append(stale.stem)
    return removed


def read_snapshot(snapshot_id: str) -> dict[str, Any]:
    path = snapshot_path(snapshot_id)
    raw = path.read_text(encoding="utf-8")
    try:
        doc = json.loads(raw)
    except json.JSONDecodeError as exc:
        raise ValueError(f"snapshot {snapshot_id} is not valid JSON: {exc}") from exc
    if not isinstance(doc, dict):
        raise ValueError(f"snapshot {snapshot_id} has an unexpected shape")

    packages: list[dict[str, str]] = []
    raw_packages = doc.get("packages")
    if isinstance(raw_packages, list):
        for item in raw_packages:
            if not isinstance(item, dict):
                continue
            name = str(item.get("name") or "").strip()
            version = str(item.get("version") or "").strip()
            if name and version:
                packages.append({"name": name, "version": version})
    doc["packages"] = packages
    doc["package_count"] = len(packages)
    doc.setdefault("id", snapshot_id)
    return doc


def _as_float(value: Any) -> float:
    try:
        return float(value)
    except (TypeError, ValueError):
        return 0.0


def snapshot_meta(doc: dict[str, Any]) -> dict[str, Any]:
    return {
        "id": str(doc.get("id") or ""),
        "created_at": _as_float(doc.get("created_at")),
        "created_at_iso": str(doc.get("created_at_iso") or ""),
        "trigger": str(doc.get("trigger") or ""),
        "label": str(doc.get("label") or ""),
        "package_count": int(_as_float(doc.get("package_count"))),
        "python": str(doc.get("python") or ""),
        "storage": str(doc.get("storage") or SNAPSHOT_STORAGE_FILE),
    }


def list_snapshot_docs(limit: int = MAX_SNAPSHOTS) -> list[dict[str, Any]]:
    root = snapshot_root()
    if not root.is_dir():
        return []
    paths = sorted(
        (path for path in root.glob("*.json") if SNAPSHOT_ID_RE.fullmatch(path.stem)),
        key=lambda path: path.stem,
        reverse=True,
    )[:limit]
    docs: list[dict[str, Any]] = []
    for path in paths:
        try:
            docs.append(snapshot_meta(read_snapshot(path.stem)))
        except (OSError, ValueError) as exc:
            logger.warning("deps snapshot unreadable: %s (%s)", path.name, exc)
    return docs



_SNAPSHOT_INSERT_SQL = f"""
    INSERT INTO {DEPS_SNAPSHOT_TABLE}
            (id, tenant_id, user_id, created_at, "trigger", label, python, packages)
    VALUES ($1, $2, $3, to_timestamp($4::double precision), $5, $6, $7, $8::jsonb)
"""

_SNAPSHOT_LIST_SQL = f"""
    SELECT id,
           tenant_id,
           user_id,
           EXTRACT(EPOCH FROM created_at) AS created_at,
           "trigger",
           label,
           python,
           jsonb_array_length(packages) AS package_count
      FROM {DEPS_SNAPSHOT_TABLE}
     WHERE tenant_id = $1
     ORDER BY created_at DESC
     LIMIT $2
"""

_SNAPSHOT_SELECT_SQL = f"""
    SELECT id,
           tenant_id,
           user_id,
           EXTRACT(EPOCH FROM created_at) AS created_at,
           "trigger",
           label,
           python,
           packages
      FROM {DEPS_SNAPSHOT_TABLE}
     WHERE id = $1 AND tenant_id = $2
"""

_SNAPSHOT_PRUNE_SQL = f"""
    DELETE FROM {DEPS_SNAPSHOT_TABLE}
     WHERE tenant_id = $1
       AND id NOT IN (
           SELECT id FROM {DEPS_SNAPSHOT_TABLE}
            WHERE tenant_id = $1
            ORDER BY created_at DESC
            LIMIT $2
       )
"""


def _pg_pool() -> Any | None:
    try:
        return get_pool()
    except Exception as exc:  # noqa: BLE001 - 任何形态都只意味着"用文件"
        logger.debug("deps snapshots: database pool unavailable (%s); using files", exc)
        return None


def _row_value(row: Any, key: str, default: Any = None) -> Any:
    try:
        value = row[key]
    except (KeyError, IndexError, TypeError):
        return default
    return default if value is None else value


def _decode_packages(raw: Any) -> list[dict[str, str]]:
    data: Any = raw
    if isinstance(raw, str):
        try:
            data = json.loads(raw)
        except json.JSONDecodeError:
            return []
    if not isinstance(data, list):
        return []
    packages: list[dict[str, str]] = []
    for item in data:
        if not isinstance(item, dict):
            continue
        name = str(item.get("name") or "").strip()
        version = str(item.get("version") or "").strip()
        if name and version:
            packages.append({"name": name, "version": version})
    return packages


def _epoch_of(value: Any) -> float:
    return _as_float(value)


def _snapshot_meta_from_row(row: Any) -> dict[str, Any]:
    created = _epoch_of(_row_value(row, "created_at"))
    return {
        "id": str(_row_value(row, "id", "")),
        "created_at": created,
        "created_at_iso": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(created)) if created else "",
        "trigger": str(_row_value(row, "trigger", "")),
        "label": str(_row_value(row, "label", "")),
        "package_count": int(_epoch_of(_row_value(row, "package_count", 0))),
        "python": str(_row_value(row, "python", "")),
        "storage": SNAPSHOT_STORAGE_PG,
    }


def _snapshot_doc_from_row(row: Any) -> dict[str, Any]:
    doc = _snapshot_meta_from_row(row)
    packages = _decode_packages(_row_value(row, "packages", []))
    doc.update(
        {
            "schema": SNAPSHOT_SCHEMA_VERSION,
            "packages": packages,
            "package_count": len(packages),
            "tenant_id": int(_epoch_of(_row_value(row, "tenant_id", DEFAULT_TENANT_ID))),
            "user_id": str(_row_value(row, "user_id", "") or ""),
        }
    )
    return doc


async def list_stored_snapshots(
    limit: int = MAX_SNAPSHOTS,
    tenant_id: int | None = None,
) -> dict[str, Any]:
    tid = tenant_id or DEFAULT_TENANT_ID
    pool = _pg_pool()
    if pool is not None:
        try:
            rows = await pool.fetch(_SNAPSHOT_LIST_SQL, tid, limit)
            return {
                "snapshots": [_snapshot_meta_from_row(row) for row in rows],
                "storage": SNAPSHOT_STORAGE_PG,
                "directory": "",
            }
        except Exception as exc:  # noqa: BLE001 - 迁移未跑 / 连接失败都回退文件
            logger.warning("deps snapshots: PostgreSQL list failed (%s); falling back to files", exc)

    return {
        "snapshots": list_snapshot_docs(limit),
        "storage": SNAPSHOT_STORAGE_FILE,
        "directory": str(snapshot_root()),
    }


async def load_snapshot_doc(
    snapshot_id: str,
    tenant_id: int | None = None,
) -> dict[str, Any] | None:
    sid = (snapshot_id or "").strip()
    if not SNAPSHOT_ID_RE.fullmatch(sid):
        raise ValueError("invalid snapshot id")
    tid = tenant_id or DEFAULT_TENANT_ID

    pool = _pg_pool()
    if pool is not None:
        try:
            row = await pool.fetchrow(_SNAPSHOT_SELECT_SQL, sid, tid)
        except Exception as exc:  # noqa: BLE001
            logger.warning("deps snapshots: PostgreSQL read failed (%s); falling back to files", exc)
            row = None
        if row is not None:
            return _snapshot_doc_from_row(row)

    path = snapshot_path(sid)
    if not path.is_file():
        return None
    doc = read_snapshot(sid)
    doc["storage"] = SNAPSHOT_STORAGE_FILE
    return doc


async def save_snapshot(
    packages: list[dict[str, str]],
    *,
    trigger: str,
    label: str = "",
    tenant_id: int | None = None,
    user_id: str = "",
    now: float | None = None,
) -> dict[str, Any]:
    tid = tenant_id or DEFAULT_TENANT_ID
    doc = build_snapshot_doc(packages, trigger=trigger, label=label, now=now)
    doc.update({"tenant_id": tid, "user_id": user_id, "storage": SNAPSHOT_STORAGE_PG})

    pool = _pg_pool()
    if pool is not None:
        try:
            await pool.execute(
                _SNAPSHOT_INSERT_SQL,
                doc["id"],
                tid,
                user_id or None,
                float(doc["created_at"]),
                trigger,
                label,
                doc["python"],
                json.dumps(packages, ensure_ascii=False),
            )
            await pool.execute(_SNAPSHOT_PRUNE_SQL, tid, MAX_SNAPSHOTS)
            return doc
        except Exception as exc:  # noqa: BLE001 - 迁移未跑 / 连接失败 / 唯一冲突
            logger.warning(
                "deps snapshots: PostgreSQL write failed (%s); falling back to files", exc
            )

    return persist_snapshot_file(doc)


def compute_restore_diff(
    snapshot_packages: list[dict[str, str]],
    current_packages: list[dict[str, str]],
) -> dict[str, Any]:
    snap: dict[str, dict[str, str]] = {}
    for pkg in snapshot_packages:
        snap.setdefault(pkg["name"].lower(), pkg)
    cur: dict[str, dict[str, str]] = {}
    for pkg in current_packages:
        cur.setdefault(pkg["name"].lower(), pkg)

    missing = sorted((snap[key] for key in snap if key not in cur), key=lambda p: p["name"].lower())
    extra = sorted((cur[key] for key in cur if key not in snap), key=lambda p: p["name"].lower())
    changed = sorted(
        (
            {"name": cur[key]["name"], "from": cur[key]["version"], "to": snap[key]["version"]}
            for key in snap
            if key in cur and cur[key]["version"] != snap[key]["version"]
        ),
        key=lambda item: str(item["name"]).lower(),
    )
    install_count = len(missing) + len(changed)
    return {
        "missing": missing,
        "extra": extra,
        "changed": changed,
        "unchanged": len(snap) - len(missing) - len(changed),
        "install_count": install_count,
        "uninstall_count": len(extra),
        "total_changes": install_count + len(extra),
        "limit": MAX_RESTORE_INSTALLS,
        "exceeds_limit": install_count > MAX_RESTORE_INSTALLS,
    }


async def _current_packages() -> list[dict[str, str]]:
    run = await _run_tool("list", timeout=LIST_TIMEOUT_SECONDS)
    if not run.ran:
        return list_metadata_packages()
    result = run.result
    assert result is not None
    if not result.ok:
        reason = (
            f"{run.tool.kind} list timed out after {int(LIST_TIMEOUT_SECONDS)}s"
            if result.timed_out
            else f"{run.tool.kind} list exited with code {result.returncode}"
        )
        raise PipListError(f"{reason}: {result.output[-500:]}")
    try:
        return parse_pip_list(result.output)
    except ValueError as exc:
        raise PipListError(str(exc)) from exc


async def capture_snapshot(
    trigger: str,
    label: str = "",
    *,
    tenant_id: int | None = None,
    user_id: str = "",
) -> dict[str, Any]:
    packages = await _current_packages()
    return await save_snapshot(
        packages,
        trigger=trigger,
        label=normalize_label(label),
        tenant_id=tenant_id,
        user_id=user_id,
    )


async def _snapshot_before_mutation(
    job: DepJob,
    trigger: str,
    label: str = "",
    *,
    tenant_id: int | None = None,
    user_id: str = "",
) -> None:
    try:
        doc = await capture_snapshot(trigger, label, tenant_id=tenant_id, user_id=user_id)
        storage = doc.get("storage", SNAPSHOT_STORAGE_FILE)
        _append_job_output(job, f"snapshot created before {trigger} (storage={storage})\n")
    except (PipListError, OSError) as exc:
        _append_job_output(job, f"pre-change snapshot failed (continuing): {exc}\n")
        logger.warning("deps pre-change snapshot failed: %s", exc)


async def _run_restore_job(
    job: DepJob,
    snapshot: dict[str, Any],
    diff: dict[str, Any],
    *,
    tenant_id: int = DEFAULT_TENANT_ID,
    user_id: str = "",
) -> None:
    global _running_job_id

    job.status = "running"
    job.progress = 5
    job.message = "creating pre-restore snapshot"
    try:
        await _snapshot_before_mutation(
            job,
            f"restore:{snapshot['id']}",
            f"pre-restore {snapshot['id']}",
            tenant_id=tenant_id,
            user_id=user_id,
        )

        extras = [pkg["name"] for pkg in diff["extra"]]
        if extras:
            job.progress = 20
            job.message = f"uninstalling {len(extras)} package(s)"
            run = await _run_tool(
                "uninstall",
                extras,
                timeout=UNINSTALL_TIMEOUT_SECONDS,
                on_line=lambda line: _append_job_output(job, line),
            )
            if not run.ran:
                job.status = "failed"
                job.progress = 100
                job.message = run.skipped_reason
                return
            result = run.result
            assert result is not None
            if not result.ok:
                job.status = "failed"
                job.progress = 100
                job.message = (
                    f"{run.tool.kind} uninstall timed out after {int(UNINSTALL_TIMEOUT_SECONDS)}s"
                    if result.timed_out
                    else f"{run.tool.kind} uninstall exited with code {result.returncode}"
                )
                return

        pinned = [f"{pkg['name']}=={pkg['version']}" for pkg in diff["missing"]]
        pinned += [f"{item['name']}=={item['to']}" for item in diff["changed"]]
        if pinned:
            job.progress = 50
            job.message = f"installing {len(pinned)} package(s)"
            run = await _run_tool(
                "install",
                pinned,
                timeout=RESTORE_INSTALL_TIMEOUT_SECONDS,
                on_line=lambda line: _append_job_output(job, line),
            )
            if not run.ran:
                job.status = "failed"
                job.progress = 100
                job.message = run.skipped_reason
                return
            result = run.result
            assert result is not None
            if not result.ok:
                job.status = "failed"
                job.progress = 100
                job.message = (
                    f"{run.tool.kind} install timed out after {int(RESTORE_INSTALL_TIMEOUT_SECONDS)}s"
                    if result.timed_out
                    else f"{run.tool.kind} install exited with code {result.returncode}"
                )
                return

        job.status = "succeeded"
        job.progress = 100
        job.message = f"restored to snapshot {snapshot['id']}"
        job.restart_required = True
        logger.info("deps restore job finished", extra={"job_id": job.id, "snapshot": snapshot["id"]})
    except asyncio.CancelledError:
        job.status = "failed"
        job.message = "cancelled"
        raise
    except Exception as exc:  # noqa: BLE001 - 任何异常都要落到任务结果里
        job.status = "failed"
        job.message = f"unexpected error: {exc}"
        logger.warning("deps restore job crashed: %s", exc)
    finally:
        job.finished_at = time.time()
        _running_job_id = None




class InstallRequest(BaseModel):

    spec: str = Field(default="", description="pip requirement spec (name or name<op>version)")


class UninstallRequest(BaseModel):

    name: str = Field(default="", description="exact installed package name")


class SnapshotRequest(BaseModel):

    label: str = Field(default="", description="free-form label shown in the snapshot list")


class RestoreRequest(BaseModel):

    dry_run: bool = Field(default=False, description="compute the diff only, do not touch the environment")




@router.get("/list", dependencies=[Depends(require_internal_token)])
async def list_packages() -> dict[str, Any]:
    run = await _run_tool("list", timeout=LIST_TIMEOUT_SECONDS)
    if not run.ran:
        packages = list_metadata_packages()
        return {
            "python": sys.version.split()[0],
            "executable": sys.executable,
            "packages": packages,
            "count": len(packages),
            "tool": run.tool.kind,
            "tool_path": "",
            "degraded": True,
            "tool_reason": run.tool.reason,
            "note": READ_ONLY_TOOL_HINT,
        }

    result = run.result
    assert result is not None
    tail = redact_output(result.output[-2000:])
    if not result.ok:
        reason = (
            f"{run.tool.kind} list timed out after {int(LIST_TIMEOUT_SECONDS)}s"
            if result.timed_out
            else f"{run.tool.kind} list exited with code {result.returncode}"
        )
        raise HTTPException(
            status_code=502,
            detail={
                "error": reason,
                "output": tail,
                "stderr_tail": tail,
                "tool": run.tool.kind,
                "tool_path": run.tool.path,
                "reason": run.tool.reason,
            },
        )
    try:
        packages = parse_pip_list(result.output)
    except ValueError as exc:
        raise HTTPException(
            status_code=502,
            detail={
                "error": str(exc),
                "output": tail,
                "stderr_tail": tail,
                "tool": run.tool.kind,
            },
        ) from exc

    return {
        "python": sys.version.split()[0],
        "executable": sys.executable,
        "packages": packages,
        "count": len(packages),
        "tool": run.tool.kind,
        "tool_path": run.tool.path,
        "degraded": False,
        "tool_reason": run.tool.reason,
    }


@router.get("/search", dependencies=[Depends(require_internal_token)])
async def search_packages(
    q: str = Query(..., min_length=1, max_length=MAX_PACKAGE_NAME_LEN, description="exact PyPI project name"),
) -> dict[str, Any]:
    name = (q or "").strip()
    try:
        validate_package_name(name)
    except ValueError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc

    key = name.lower()
    cached = _cache_get(key)
    if cached is not None:
        return {**cached, "cached": True}

    try:
        result = await _lookup_pypi(name)
    except HTTPException:
        raise
    except Exception as exc:  # noqa: BLE001 - 失败形态无法穷举（DNS/代理/证书/URL 解析）
        logger.warning("PyPI lookup failed for %s: %s: %s", name, type(exc).__name__, exc)
        raise HTTPException(
            status_code=502,
            detail=f"PyPI is unreachable: {type(exc).__name__}: {exc}",
        ) from exc

    _cache_put(key, result)
    return {**result, "cached": False}


@router.post("/install", dependencies=[Depends(require_internal_token)])
async def install_package(payload: InstallRequest, request: Request) -> dict[str, Any]:
    global _running_job_id

    try:
        spec = validate_pip_spec(payload.spec)
    except ValueError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc

    tool = resolve_package_tool()
    if not tool.can_mutate:
        raise tool_unavailable_exception(tool, "install")

    if _running_job_id is not None:
        running = _jobs.get(_running_job_id)
        if running is not None and running.target == spec and running.finished_at is None:
            return {"job": running.to_dict(), "restart_required": False, "reused": True}
        raise HTTPException(
            status_code=409,
            detail={
                "error": "another dependency task is already running",
                "job_id": _running_job_id,
            },
        )

    tenant_id, user_id = resolve_identity(request)
    _prune_jobs()
    job = DepJob(id=uuid.uuid4().hex[:12], kind="install", target=spec, message="queued")
    _jobs[job.id] = job
    _running_job_id = job.id
    task = asyncio.create_task(
        _run_install_job(job, spec, tenant_id=tenant_id, user_id=user_id)
    )
    _job_tasks.add(task)
    task.add_done_callback(_job_tasks.discard)

    logger.info("deps install job queued: %s", spec, extra={"job_id": job.id})
    return {"job": job.to_dict(), "restart_required": False}


@router.post("/uninstall", dependencies=[Depends(require_internal_token)])
async def uninstall_package(payload: UninstallRequest, request: Request) -> dict[str, Any]:
    global _running_job_id

    try:
        name = validate_package_name(payload.name)
    except ValueError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc

    tool = resolve_package_tool()
    if not tool.can_mutate:
        raise tool_unavailable_exception(tool, "uninstall")

    if _running_job_id is not None:
        raise HTTPException(
            status_code=409,
            detail={
                "error": "another dependency task is already running",
                "job_id": _running_job_id,
            },
        )

    tenant_id, user_id = resolve_identity(request)
    marker = f"uninstall-{uuid.uuid4().hex[:8]}"
    _running_job_id = marker
    try:
        try:
            await capture_snapshot(f"uninstall:{name}", tenant_id=tenant_id, user_id=user_id)
        except (PipListError, OSError) as exc:
            logger.warning("deps pre-uninstall snapshot failed: %s", exc)
        run = await _run_tool(
            "uninstall", [name], timeout=UNINSTALL_TIMEOUT_SECONDS
        )
        if not run.ran:
            raise tool_unavailable_exception(run.tool, "uninstall")
        result = run.result
        assert result is not None
    finally:
        if _running_job_id == marker:
            _running_job_id = None

    if not result.ok:
        reason = (
            f"{run.tool.kind} uninstall timed out after {int(UNINSTALL_TIMEOUT_SECONDS)}s"
            if result.timed_out
            else f"{run.tool.kind} uninstall exited with code {result.returncode}"
        )
        tail = redact_output(result.output[-2000:])
        raise HTTPException(
            status_code=502,
            detail={"error": reason, "output": tail, "stderr_tail": tail, "tool": run.tool.kind},
        )
    return {
        "ok": True,
        "name": name,
        "output": result.output[-2000:],
        "tool": run.tool.kind,
        "restart_required": True,
    }


@router.get("/jobs", dependencies=[Depends(require_internal_token)])
async def list_jobs(active: int = 0) -> dict[str, Any]:
    _prune_jobs()
    jobs = list(_jobs.values())
    if active:
        jobs = [job for job in jobs if job.finished_at is None]
    jobs.sort(key=lambda job: job.created_at, reverse=True)
    return {
        "jobs": [job.to_dict() for job in jobs[:MAX_JOBS]],
        "active": _running_job_id or "",
    }


@router.get("/jobs/{job_id}", dependencies=[Depends(require_internal_token)])
async def get_job(job_id: str) -> dict[str, Any]:
    _prune_jobs()
    job = _jobs.get(job_id)
    if job is None:
        raise HTTPException(status_code=404, detail=f"job {job_id} not found")
    return job.to_dict()




@router.get("/snapshots", dependencies=[Depends(require_internal_token)])
async def list_snapshots(request: Request) -> dict[str, Any]:
    tenant_id, _ = resolve_identity(request)
    listed = await list_stored_snapshots(MAX_SNAPSHOTS, tenant_id)
    snapshots = listed["snapshots"]
    return {
        "snapshots": snapshots,
        "count": len(snapshots),
        "retention": MAX_SNAPSHOTS,
        "storage": listed["storage"],
        "directory": listed["directory"],
    }


@router.post("/snapshots", dependencies=[Depends(require_internal_token)])
async def create_snapshot(
    request: Request,
    payload: SnapshotRequest | None = None,
) -> dict[str, Any]:
    label = normalize_label(payload.label if payload is not None else "")
    tenant_id, user_id = resolve_identity(request)
    try:
        doc = await capture_snapshot("manual", label, tenant_id=tenant_id, user_id=user_id)
    except PipListError as exc:
        raise HTTPException(
            status_code=502,
            detail={"error": f"cannot snapshot: {exc}"},
        ) from exc
    except OSError as exc:
        raise HTTPException(status_code=500, detail=f"cannot write snapshot: {exc}") from exc
    return {"snapshot": snapshot_meta(doc), "storage": doc.get("storage", SNAPSHOT_STORAGE_FILE)}


@router.post("/snapshots/{snapshot_id}/restore", dependencies=[Depends(require_internal_token)])
async def restore_snapshot(
    snapshot_id: str,
    request: Request,
    payload: RestoreRequest | None = None,
) -> dict[str, Any]:
    global _running_job_id

    dry_run = bool(payload.dry_run) if payload is not None else False
    tenant_id, user_id = resolve_identity(request)

    try:
        snapshot_path(snapshot_id)
    except ValueError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc

    try:
        snapshot = await load_snapshot_doc(snapshot_id, tenant_id)
    except (OSError, ValueError) as exc:
        raise HTTPException(status_code=502, detail=f"snapshot is unreadable: {exc}") from exc
    if snapshot is None:
        raise HTTPException(status_code=404, detail=f"snapshot {snapshot_id} not found")

    for pkg in snapshot["packages"]:
        try:
            validate_package_name(pkg["name"])
            validate_pip_spec(f"{pkg['name']}=={pkg['version']}")
        except ValueError as exc:
            raise HTTPException(
                status_code=400,
                detail=f"snapshot contains an invalid package entry: {exc}",
            ) from exc

    try:
        current = await _current_packages()
    except PipListError as exc:
        raise HTTPException(
            status_code=502,
            detail={"error": f"cannot read installed packages: {exc}"},
        ) from exc

    diff = compute_restore_diff(snapshot["packages"], current)
    meta = snapshot_meta(snapshot)

    if dry_run:
        return {
            "dry_run": True,
            "snapshot": meta,
            "diff": diff,
            "job": None,
            "restart_required": False,
        }

    if diff["install_count"] > MAX_RESTORE_INSTALLS:
        raise HTTPException(
            status_code=400,
            detail={
                "error": (
                    f"restore would install {diff['install_count']} packages "
                    f"(max {MAX_RESTORE_INSTALLS} per run); split the snapshot or rebuild manually"
                ),
                "diff": diff,
            },
        )

    if diff["total_changes"] == 0:
        return {
            "dry_run": False,
            "snapshot": meta,
            "diff": diff,
            "job": None,
            "noop": True,
            "restart_required": False,
        }

    if _running_job_id is not None:
        raise HTTPException(
            status_code=409,
            detail={
                "error": "another dependency task is already running",
                "job_id": _running_job_id,
            },
        )

    marker = f"restore-{uuid.uuid4().hex[:8]}"
    _running_job_id = marker
    try:
        conflicts = await check_dependency_conflicts()
        if not conflicts.ok:
            raise conflict_http_exception(conflicts)

        _prune_jobs()
        job = DepJob(id=uuid.uuid4().hex[:12], kind="restore", target=snapshot_id, message="queued")
        _jobs[job.id] = job
        _running_job_id = job.id
        task = asyncio.create_task(
            _run_restore_job(job, snapshot, diff, tenant_id=tenant_id, user_id=user_id)
        )
        _job_tasks.add(task)
        task.add_done_callback(_job_tasks.discard)
    except BaseException:
        if _running_job_id == marker:
            _running_job_id = None
        raise

    logger.info("deps restore job queued: %s", snapshot_id, extra={"job_id": job.id})
    return {
        "dry_run": False,
        "snapshot": meta,
        "diff": diff,
        "job": job.to_dict(),
        "restart_required": False,
    }
