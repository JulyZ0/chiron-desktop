from __future__ import annotations

import asyncio
import logging
import os
import urllib.parse
import urllib.request
from collections.abc import Awaitable, Callable
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Protocol

from app.tools.lsp.client import JsonRpcClient, LspTimeoutError
from app.tools.lsp.config import LspServerConfig

logger = logging.getLogger(__name__)

INITIALIZE_TIMEOUT = 30.0

DEFAULT_DIAGNOSTICS_WAIT = 5.0

STDERR_TAIL_LINES = 20


class LspStartError(RuntimeError):
    pass


class LspSessionClosedError(RuntimeError):
    pass


class LspDocumentError(RuntimeError):
    pass


class LspProcess(Protocol):

    @property
    def returncode(self) -> int | None: ...

    @property
    def pid(self) -> int: ...

    def terminate(self) -> None: ...

    def kill(self) -> None: ...

    async def wait(self) -> int | None: ...


@dataclass
class SpawnedTransport:

    proc: LspProcess
    client: JsonRpcClient
    stderr: asyncio.StreamReader | None = None
    job: Any = None


SpawnFn = Callable[[LspServerConfig, Path], Awaitable[SpawnedTransport]]


@dataclass
class _DocumentState:
    uri: str
    version: int
    text: str


@dataclass
class _DiagnosticsState:
    seq: int
    items: list[dict[str, Any]] = field(default_factory=list)


@dataclass(frozen=True)
class DiagnosticsResult:

    items: list[dict[str, Any]]
    source: str
    stale: bool = False


def path_to_uri(path: Path) -> str:
    return Path(path).resolve().as_uri()


def uri_to_path(uri: str) -> Path | None:
    if not isinstance(uri, str) or not uri.startswith("file:"):
        return None
    parsed = urllib.parse.urlsplit(uri)
    if parsed.scheme != "file":
        return None
    raw = urllib.request.url2pathname(urllib.parse.unquote(parsed.path))
    if not raw:
        return None
    return Path(raw)


def session_key(root: Path | str, language: str) -> tuple[str, str]:
    return (str(Path(root).resolve()), language)


class LspSession:

    def __init__(
        self,
        *,
        root: Path,
        language: str,
        config: LspServerConfig,
        spawn: SpawnFn | None = None,
    ) -> None:
        self.root = Path(root).resolve()
        self.language = language
        self.key = session_key(self.root, language)
        self._config = config
        self._spawn: SpawnFn = spawn or _spawn_in_sandbox
        self._transport: SpawnedTransport | None = None
        self._serial = asyncio.Lock()
        self._documents: dict[str, _DocumentState] = {}
        self._diagnostics: dict[str, _DiagnosticsState] = {}
        self._diagnostics_seq = 0
        self._diagnostics_changed = asyncio.Event()
        self._capabilities: dict[str, Any] = {}
        self._stderr_tail: list[str] = []
        self._stderr_task: asyncio.Task[None] | None = None


    @property
    def alive(self) -> bool:
        transport = self._transport
        return transport is not None and transport.proc.returncode is None

    @property
    def pid(self) -> int | None:
        transport = self._transport
        return None if transport is None else transport.proc.pid

    @property
    def capabilities(self) -> dict[str, Any]:
        return dict(self._capabilities)

    @property
    def stderr_tail(self) -> str:
        return "\n".join(self._stderr_tail)

    async def start(self) -> None:
        if self._transport is not None:
            return
        try:
            transport = await self._spawn(self._config, self.root)
        except LspStartError:
            raise
        except Exception as exc:  # noqa: BLE001 - 归一到可读错误，附语言与命令
            raise LspStartError(
                f"语言服务器启动失败（language={self.language}, "
                f"command={self._config.command[0]!r}）：{exc}"
            ) from exc
        self._transport = transport
        if transport.stderr is not None:
            self._stderr_task = asyncio.create_task(
                self._drain_stderr(transport.stderr), name=f"lsp-stderr:{self.language}"
            )
        self.install_notification_handlers()
        try:
            result = await self._request_locked(
                "initialize", self._initialize_params(), timeout=INITIALIZE_TIMEOUT
            )
            if isinstance(result, dict) and isinstance(result.get("capabilities"), dict):
                self._capabilities = dict(result["capabilities"])
            await transport.client.notify("initialized", {})
        except Exception as exc:  # noqa: BLE001 - 握手失败一律清理 + 可读错误
            tail = self.stderr_tail
            await self._terminate(reason="初始化失败")
            detail = f"；stderr: {tail}" if tail else ""
            raise LspStartError(
                f"语言服务器初始化失败（language={self.language}, "
                f"command={self._config.command[0]!r}）：{exc}{detail}"
            ) from exc

    def _initialize_params(self) -> dict[str, Any]:
        root_uri = path_to_uri(self.root)
        return {
            "processId": os.getpid(),
            "clientInfo": {"name": "chiron-lsp"},
            "rootUri": root_uri,
            "rootPath": str(self.root),
            "workspaceFolders": [{"uri": root_uri, "name": self.root.name}],
            "capabilities": {
                "textDocument": {
                    "definition": {"linkSupport": True},
                    "publishDiagnostics": {"relatedInformation": False, "versionSupport": False},
                    "synchronization": {"didSave": False, "willSave": False},
                },
                "workspace": {"configuration": True, "workspaceFolders": True},
            },
        }

    async def aclose(self, *, reason: str = "会话关闭") -> None:
        await self._terminate(reason=reason)

    async def _terminate(self, *, reason: str) -> None:
        transport, self._transport = self._transport, None
        if transport is None:
            return
        await transport.client.aclose(reason=reason)
        await _stop_process(transport.proc, grace=self._config.kill_grace, reason=reason)
        if self._stderr_task is not None:
            self._stderr_task.cancel()
            await asyncio.gather(self._stderr_task, return_exceptions=True)
            self._stderr_task = None
        if transport.job is not None:
            try:
                transport.job.close()
            except Exception as exc:  # noqa: BLE001 - 关句柄失败不该影响清理结果
                logger.warning("关闭语言服务器 Job 句柄失败：%s", exc)

    async def _drain_stderr(self, stream: asyncio.StreamReader) -> None:
        try:
            while True:
                raw = await stream.readline()
                if not raw:
                    return
                line = raw.decode("utf-8", errors="replace").rstrip()
                if not line:
                    continue
                self._stderr_tail.append(line)
                del self._stderr_tail[:-STDERR_TAIL_LINES]
                logger.debug("lsp[%s] stderr: %s", self.language, line)
        except asyncio.CancelledError:
            raise
        except (ConnectionError, OSError):
            return


    async def request(
        self,
        method: str,
        params: dict[str, Any] | None = None,
        *,
        timeout: float | None = None,
    ) -> Any:
        async with self._serial:
            return await self._request_locked(method, params, timeout=timeout)

    async def notify(self, method: str, params: dict[str, Any] | None = None) -> None:
        async with self._serial:
            await self._notify_locked(method, params)

    async def _request_locked(
        self,
        method: str,
        params: dict[str, Any] | None = None,
        *,
        timeout: float | None = None,
    ) -> Any:
        transport = self._transport
        if transport is None:
            raise LspSessionClosedError(
                f"语言服务器会话不可用（language={self.language}, root={self.root}）"
            )
        limit = self._config.request_timeout if timeout is None else timeout
        try:
            return await transport.client.request(
                method,
                params,
                timeout=limit,
            )
        except TimeoutError as exc:
            await self._terminate(reason=f"{method} 超时")
            raise LspTimeoutError(
                f"语言服务器 {method} 超时（>{limit:g}s，language={self.language}）；"
                "已终止该语言服务器进程，下次查询会重新启动"
            ) from exc

    async def _notify_locked(self, method: str, params: dict[str, Any] | None = None) -> None:
        transport = self._transport
        if transport is None:
            raise LspSessionClosedError(
                f"语言服务器会话不可用（language={self.language}, root={self.root}）"
            )
        await transport.client.notify(method, params)


    async def definition(
        self,
        path: Path,
        line: int,
        character: int,
        *,
        timeout: float | None = None,
    ) -> list[dict[str, Any]]:
        async with self._serial:
            uri = await self._open_document_locked(path)
            result = await self._request_locked(
                "textDocument/definition",
                {
                    "textDocument": {"uri": uri},
                    "position": {"line": line, "character": character},
                },
                timeout=timeout,
            )
            return normalize_locations(result)

    async def diagnostics(
        self,
        path: Path,
        *,
        wait: float | None = None,
    ) -> DiagnosticsResult:
        async with self._serial:
            before = self._diagnostics_seq
            uri = await self._open_document_locked(path, refresh=True)
            if self._capabilities.get("diagnosticProvider"):
                raw = await self._request_locked(
                    "textDocument/diagnostic",
                    {"textDocument": {"uri": uri}},
                )
                return DiagnosticsResult(items=_pull_items(raw), source="pull")
            return await self._wait_diagnostics_locked(uri, before, wait)

    async def _wait_diagnostics_locked(
        self, uri: str, before: int, wait: float | None
    ) -> DiagnosticsResult:
        limit = DEFAULT_DIAGNOSTICS_WAIT if wait is None else wait
        loop = asyncio.get_running_loop()
        deadline = loop.time() + max(0.0, limit)
        while True:
            state = self._diagnostics.get(uri)
            if state is not None and state.seq > before:
                return DiagnosticsResult(items=list(state.items), source="push")
            remaining = deadline - loop.time()
            if remaining <= 0:
                cached = state.items if state is not None else []
                return DiagnosticsResult(items=list(cached), source="push", stale=True)
            self._diagnostics_changed.clear()
            try:
                await asyncio.wait_for(self._diagnostics_changed.wait(), timeout=remaining)
            except TimeoutError:
                continue

    async def _open_document_locked(self, path: Path, *, refresh: bool = False) -> str:
        uri = path_to_uri(path)
        try:
            text = await asyncio.to_thread(Path(path).read_text, encoding="utf-8", errors="replace")
        except OSError as exc:
            raise LspDocumentError(f"读取文件失败（{path}）：{exc}") from exc
        existing = self._documents.get(uri)
        if existing is None:
            state = _DocumentState(uri=uri, version=1, text=text)
            self._documents[uri] = state
            await self._notify_locked(
                "textDocument/didOpen",
                {
                    "textDocument": {
                        "uri": uri,
                        "languageId": self.language,
                        "version": state.version,
                        "text": text,
                    }
                },
            )
            return uri
        if existing.text == text and not refresh:
            return uri
        existing.version += 1
        existing.text = text
        await self._notify_locked(
            "textDocument/didChange",
            {
                "textDocument": {"uri": uri, "version": existing.version},
                "contentChanges": [{"text": text}],
            },
        )
        return uri


    def _on_publish_diagnostics(self, params: dict[str, Any]) -> None:
        uri = params.get("uri")
        if not isinstance(uri, str):
            return
        items = params.get("diagnostics")
        self._diagnostics_seq += 1
        self._diagnostics[uri] = _DiagnosticsState(
            seq=self._diagnostics_seq,
            items=[item for item in items if isinstance(item, dict)]
            if isinstance(items, list)
            else [],
        )
        self._diagnostics_changed.set()

    def install_notification_handlers(self) -> None:
        transport = self._transport
        if transport is None:
            return
        transport.client.on_notification(
            "textDocument/publishDiagnostics", self._on_publish_diagnostics
        )




def normalize_locations(result: Any) -> list[dict[str, Any]]:
    if result is None:
        return []
    entries = result if isinstance(result, list) else [result]
    locations: list[dict[str, Any]] = []
    for entry in entries:
        if not isinstance(entry, dict):
            continue
        uri = entry.get("uri") or entry.get("targetUri")
        if not isinstance(uri, str):
            continue
        range_ = _first_dict(entry, "range", "targetSelectionRange", "targetRange")
        if range_ is None:
            continue
        start: dict[str, Any] = _first_dict(range_, "start") or {}
        end: dict[str, Any] = _first_dict(range_, "end") or start
        locations.append(
            {
                "uri": uri,
                "start_line": _int_or_zero(start.get("line")),
                "start_character": _int_or_zero(start.get("character")),
                "end_line": _int_or_zero(end.get("line")),
                "end_character": _int_or_zero(end.get("character")),
            }
        )
    return locations


def _first_dict(source: dict[str, Any], *keys: str) -> dict[str, Any] | None:
    for key in keys:
        value = source.get(key)
        if isinstance(value, dict):
            return value
    return None


def _pull_items(raw: Any) -> list[dict[str, Any]]:
    if not isinstance(raw, dict):
        return []
    items = raw.get("items")
    if not isinstance(items, list):
        return []
    return [item for item in items if isinstance(item, dict)]


def _int_or_zero(value: Any) -> int:
    return value if isinstance(value, int) and not isinstance(value, bool) else 0




async def _spawn_in_sandbox(config: LspServerConfig, root: Path) -> SpawnedTransport:
    from app.isolation import SHELL_LIMITS, attach_job, child_launch_argv, resolve_level
    from app.tools.sandbox import sandboxed_env

    argv = list(config.command)
    try:
        exec_argv = child_launch_argv(resolve_level(), argv)
    except Exception as exc:  # noqa: BLE001 - 见 docstring：fail-closed
        raise LspStartError(
            f"语言服务器启动失败（language={config.language}）：无法按当前隔离档位包装命令：{exc}"
        ) from exc
    env = sandboxed_env()
    env.update(dict(config.extra_env))
    try:
        proc = await asyncio.create_subprocess_exec(
            *exec_argv,
            cwd=str(root),
            env=env,
            stdin=asyncio.subprocess.PIPE,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
        )
    except (OSError, ValueError) as exc:
        raise LspStartError(
            f"语言服务器启动失败（language={config.language}, "
            f"command={config.command[0]!r}）：{exc}"
        ) from exc
    job = attach_job(proc, SHELL_LIMITS, label=f"lsp:{config.language}")
    stdout = proc.stdout
    stdin = proc.stdin
    if stdout is None or stdin is None:  # pragma: no cover - PIPE 一定给流
        proc.kill()
        raise LspStartError(
            f"语言服务器启动失败（language={config.language}）：子进程没有 stdio 管道"
        )
    client = JsonRpcClient(stdout, stdin, request_timeout=config.request_timeout)
    try:
        client.start()
    except Exception as exc:  # noqa: BLE001 - 建客户端失败也不能留下一个没人管的进程
        proc.kill()
        raise LspStartError(
            f"语言服务器启动失败（language={config.language}）：无法建立 JSON-RPC 通道：{exc}"
        ) from exc
    return SpawnedTransport(proc=proc, client=client, stderr=proc.stderr, job=job)


async def _stop_process(proc: LspProcess, *, grace: float, reason: str) -> None:
    if proc.returncode is not None:
        return
    try:
        proc.terminate()
    except (ProcessLookupError, OSError):
        return
    try:
        await asyncio.wait_for(proc.wait(), timeout=grace)
        return
    except TimeoutError:
        logger.warning("语言服务器未在 %gs 内退出（%s），改为强杀", grace, reason)
    except (ProcessLookupError, OSError):
        return
    try:
        proc.kill()
    except (ProcessLookupError, OSError):
        return
    try:
        await asyncio.wait_for(proc.wait(), timeout=grace)
    except (TimeoutError, ProcessLookupError, OSError):
        logger.warning("强杀语言服务器后仍未确认退出（%s）", reason)




class LspSessionManager:

    def __init__(self, *, spawn: SpawnFn | None = None) -> None:
        self._spawn = spawn
        self._routes: dict[tuple[str, str], LspSession] = {}
        self._locks: dict[tuple[str, str], asyncio.Lock] = {}

    def session_for(self, root: Path | str, language: str) -> LspSession | None:
        return self._routes.get(session_key(root, language))

    def keys(self) -> list[tuple[str, str]]:
        return list(self._routes.keys())

    async def acquire(
        self,
        root: Path | str,
        language: str,
        *,
        config: LspServerConfig | None = None,
    ) -> LspSession:
        key = session_key(root, language)
        lock = self._locks.setdefault(key, asyncio.Lock())
        async with lock:
            existing = self._routes.get(key)
            if existing is not None and existing.alive:
                return existing
            if existing is not None:
                self._routes.pop(key, None)
                await existing.aclose(reason="会话已失效")
            if config is None:
                from app.tools.lsp.config import load_server_config

                config = load_server_config(language)
            session = LspSession(
                root=Path(root),
                language=language,
                config=config,
                spawn=self._spawn,
            )
            await session.start()
            self._routes[key] = session
            return session

    async def unload(self, key: tuple[str, str]) -> bool:
        session = self._routes.pop(key, None)
        if session is None:
            return False
        await session.aclose(reason="会话被卸载")
        return True

    async def unload_all(self) -> int:
        keys = list(self._routes.keys())
        for key in keys:
            await self.unload(key)
        return len(keys)


manager = LspSessionManager()
