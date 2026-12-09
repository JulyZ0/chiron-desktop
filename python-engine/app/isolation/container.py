from __future__ import annotations

import asyncio
import logging
import os
import uuid
from dataclasses import dataclass
from typing import Any

import httpx

from app.isolation import kiri

logger = logging.getLogger(__name__)

DEFAULT_IMAGE = "python:3.12-slim"

DEFAULT_MEMORY_MB = 512
DEFAULT_PIDS = 256
DEFAULT_TMPFS_MB = 64

_IMAGE_ENV = "SANDBOX_CONTAINER_IMAGE"
_USER_ENV = "SANDBOX_CONTAINER_USER"
_MEMORY_ENV = "SANDBOX_CONTAINER_MEMORY_MB"
_PIDS_ENV = "SANDBOX_CONTAINER_PIDS"

_KILL_GRACE = 5.0


@dataclass(frozen=True)
class ContainerLimits:
    memory_mb: int = DEFAULT_MEMORY_MB
    pids: int = DEFAULT_PIDS
    tmpfs_mb: int = DEFAULT_TMPFS_MB


def _env_int(name: str, default: int) -> int:
    raw = (os.getenv(name) or "").strip()
    try:
        value = int(raw) if raw else default
    except ValueError:
        return default
    return value if value > 0 else default


def image_name() -> str:
    return (os.getenv(_IMAGE_ENV) or "").strip() or DEFAULT_IMAGE


def container_user() -> str:
    explicit = (os.getenv(_USER_ENV) or "").strip()
    if explicit:
        return explicit
    getuid = getattr(os, "getuid", None)
    getgid = getattr(os, "getgid", None)
    if getuid is not None and getgid is not None:
        return f"{getuid()}:{getgid()}"
    return ""


def limits() -> ContainerLimits:
    return ContainerLimits(
        memory_mb=_env_int(_MEMORY_ENV, DEFAULT_MEMORY_MB),
        pids=_env_int(_PIDS_ENV, DEFAULT_PIDS),
    )


def build_create_body(
    *,
    argv: list[str],
    workspace: str,
    workdir: str,
    image: str = "",
    user: str = "",
    box: ContainerLimits | None = None,
    labels: dict[str, str] | None = None,
) -> dict[str, Any]:
    box = box or limits()
    root = os.path.abspath(workspace)
    cwd = os.path.abspath(workdir or root)
    body: dict[str, Any] = {
        "Image": image or image_name(),
        "Cmd": list(argv),
        "WorkingDir": cwd,
        "Env": [
            "HOME=/tmp",
            "LANG=C.UTF-8",
            "PYTHONDONTWRITEBYTECODE=1",
            "CHIRON_SANDBOX=container",
        ],
        "Labels": {
            "chiron.sandbox": "container",
            "chiron.runtime": f"kiri-{kiri.KIRI_VERSION}",
            **(labels or {}),
        },
        "NetworkDisabled": True,
        "AttachStdout": False,
        "AttachStderr": False,
        "Tty": False,
        "OpenStdin": False,
        "HostConfig": {
            "Binds": [f"{root}:{root}:rw"],
            "NetworkMode": "none",
            "ReadonlyRootfs": True,
            "Tmpfs": {"/tmp": f"rw,noexec,nosuid,size={box.tmpfs_mb}m"},
            "CapDrop": ["ALL"],
            "SecurityOpt": ["no-new-privileges"],
            "PidsLimit": box.pids,
            "Memory": box.memory_mb * 1024 * 1024,
            "Init": True,
            "IpcMode": "private",
            "AutoRemove": False,
            "Ulimits": [{"Name": "nofile", "Soft": 1024, "Hard": 1024}],
        },
    }
    user = user or container_user()
    if user:
        body["User"] = user
    return body


def demux_logs(raw: bytes) -> tuple[str, str]:
    stdout: list[bytes] = []
    stderr: list[bytes] = []
    index = 0
    framed = False
    while index + 8 <= len(raw):
        stream = raw[index]
        size = int.from_bytes(raw[index + 4 : index + 8], "big")
        if stream not in (1, 2) or index + 8 + size > len(raw):
            break
        framed = True
        payload = raw[index + 8 : index + 8 + size]
        (stdout if stream == 1 else stderr).append(payload)
        index += 8 + size
    if not framed:
        return raw.decode("utf-8", errors="replace"), ""
    return (
        b"".join(stdout).decode("utf-8", errors="replace"),
        b"".join(stderr).decode("utf-8", errors="replace"),
    )


def _labels() -> dict[str, str]:
    out: dict[str, str] = {"chiron.run": uuid.uuid4().hex[:12]}
    try:
        from app.tools.context import get_session_id, get_tenant_id

        tenant = str(get_tenant_id() or "").strip()
        session = str(get_session_id() or "").strip()
        if tenant:
            out["chiron.tenant"] = tenant[:64]
        if session:
            out["chiron.session"] = session[:64]
    except Exception:  # noqa: BLE001 — 标签是观测增强
        pass
    return out


class _Engine:

    def __init__(self, socket: str) -> None:
        self.socket = socket
        self._client: httpx.AsyncClient | None = None

    async def __aenter__(self) -> _Engine:
        self._client = httpx.AsyncClient(
            transport=httpx.AsyncHTTPTransport(uds=self.socket),
            base_url="http://engine",
            timeout=httpx.Timeout(30.0),
        )
        return self

    async def __aexit__(self, *exc: object) -> None:
        if self._client is not None:
            await self._client.aclose()
            self._client = None

    @property
    def client(self) -> httpx.AsyncClient:
        assert self._client is not None, "engine client used outside context manager"
        return self._client

    async def create(self, body: dict[str, Any]) -> str:
        name = f"chiron-sbx-{uuid.uuid4().hex[:10]}"
        resp = await self.client.post("/containers/create", params={"name": name}, json=body)
        if resp.status_code == 404:
            detail = _json_error(resp)
            raise RuntimeError(
                f"镜像不可用（{body.get('Image')}）：{detail or 'engine 返回 404'}；"
                f"请在部署机上预先拉取，或用 {_IMAGE_ENV} 指定镜像"
            )
        if resp.status_code >= 400:
            raise RuntimeError(f"创建容器失败（{resp.status_code}）：{_json_error(resp)}")
        container_id = str((resp.json() or {}).get("Id") or "")
        if not container_id:
            raise RuntimeError("创建容器失败：响应缺少 Id")
        return container_id

    async def start(self, container_id: str) -> None:
        resp = await self.client.post(f"/containers/{container_id}/start")
        if resp.status_code not in (204, 304):
            raise RuntimeError(f"启动容器失败（{resp.status_code}）：{_json_error(resp)}")

    async def wait(self, container_id: str) -> int:
        resp = await self.client.post(
            f"/containers/{container_id}/wait", params={"condition": "not-running"}
        )
        if resp.status_code >= 400:
            raise RuntimeError(f"等待容器失败（{resp.status_code}）：{_json_error(resp)}")
        payload = resp.json() or {}
        try:
            return int(payload.get("StatusCode", 0))
        except (TypeError, ValueError):
            return 0

    async def logs(self, container_id: str) -> tuple[str, str]:
        resp = await self.client.get(
            f"/containers/{container_id}/logs",
            params={"stdout": "true", "stderr": "true", "tail": "all"},
        )
        if resp.status_code >= 400:
            return "", f"读取容器日志失败（{resp.status_code}）：{_json_error(resp)}"
        return demux_logs(resp.content)

    async def kill(self, container_id: str) -> None:
        try:
            await self.client.post(f"/containers/{container_id}/kill", params={"signal": "SIGKILL"})
        except Exception as exc:  # noqa: BLE001 — kill 失败只影响收尾
            logger.warning("container kill failed (%s): %s", container_id[:12], exc)

    async def remove(self, container_id: str) -> None:
        try:
            await self.client.delete(
                f"/containers/{container_id}", params={"force": "true", "v": "true"}
            )
        except Exception as exc:  # noqa: BLE001 — 删除失败留待运维清理
            logger.warning("container remove failed (%s): %s", container_id[:12], exc)


def _json_error(resp: httpx.Response) -> str:
    try:
        payload = resp.json()
        if isinstance(payload, dict):
            return str(payload.get("message") or payload.get("error") or "")
    except Exception:  # noqa: BLE001
        pass
    return (resp.text or "").strip()[:300]


def _truncate(text: str) -> tuple[str, bool]:
    from app.tools.sandbox import truncate_execute_output

    return truncate_execute_output(text)


async def exec_in_container(
    argv: list[str],
    *,
    workspace: str,
    workdir: str = "",
    timeout: int = 120,
) -> dict[str, Any]:
    live = await asyncio.to_thread(kiri.probe, force=True)
    if live is None:
        return {"error": kiri.failure_message()}
    sock = str(live.get("socket") or kiri.socket_path())
    if not sock:
        return {"error": kiri.failure_message()}

    body = build_create_body(
        argv=argv,
        workspace=workspace,
        workdir=workdir or workspace,
        labels=_labels(),
    )
    try:
        async with _Engine(sock) as engine:
            container_id = await engine.create(body)
            try:
                await engine.start(container_id)
                timed_out = False
                try:
                    exit_code = await asyncio.wait_for(engine.wait(container_id), timeout=timeout)
                except TimeoutError:
                    timed_out = True
                    exit_code = -1
                    await engine.kill(container_id)
                    try:
                        await asyncio.wait_for(engine.wait(container_id), timeout=_KILL_GRACE)
                    except Exception:  # noqa: BLE001 — 已 kill，等不到也无妨
                        pass
                stdout, stderr = await engine.logs(container_id)
            finally:
                await engine.remove(container_id)
    except RuntimeError as exc:
        return {"error": str(exc)}
    except Exception as exc:  # noqa: BLE001 — 引擎/网络异常同样拒跑（不回退）
        logger.warning("container exec failed: %s: %s", type(exc).__name__, exc)
        return {"error": f"容器执行失败：{type(exc).__name__}: {exc}"}

    if timed_out:
        return {"error": "timeout", "timeout": timeout, "container_id": container_id}

    stdout_text, out_cut = _truncate(stdout)
    stderr_text, err_cut = _truncate(stderr)
    return {
        "stdout": stdout_text,
        "stderr": stderr_text,
        "exit_code": exit_code,
        "truncated": bool(out_cut or err_cut),
        "container_id": container_id,
    }


__all__ = [
    "DEFAULT_IMAGE",
    "ContainerLimits",
    "build_create_body",
    "container_user",
    "demux_logs",
    "exec_in_container",
    "image_name",
    "limits",
]
