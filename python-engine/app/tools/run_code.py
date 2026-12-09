from __future__ import annotations

import asyncio
import concurrent.futures
import json
import logging
import subprocess
import sys
import threading
import time
import types
from typing import Any, cast

from app.tools.code_guard import (
    check_static as _check_static,
)
from app.tools.code_guard import (
    safe_builtins as _safe_builtins,
)
from app.tools.nested_scope import authorize_nested_call, scoped_tool_names
from app.tools.registry import registry

__all__ = [
    "run_code",
    "sdk_usage_text",
    "_check_static",
    "_render_result",
    "_safe_builtins",
]

logger = logging.getLogger(__name__)

DEFAULT_TIMEOUT_SECONDS = 60
MAX_LOG_CHARS = 20_000


class ToolCallError(Exception):

    def __init__(self, tool_name: str, message: str):
        self.tool_name = tool_name
        self.message = message
        super().__init__(f"ToolCallError({tool_name}): {message}")


async def _dispatch(name: str, args: dict[str, Any]) -> Any:
    denial = authorize_nested_call(name, args)
    if denial:
        raise ToolCallError(name, denial)
    result = await registry.execute(name, args)
    if isinstance(result, dict) and result.get("error"):
        raise ToolCallError(name, str(result["error"]))
    return result


def _build_sdk() -> types.SimpleNamespace:
    ns = types.SimpleNamespace()

    async def _make_tool(name: str, *args: Any, **kwargs: Any) -> Any:
        if len(args) == 1 and isinstance(args[0], dict) and not kwargs:
            params: dict[str, Any] = args[0]
        else:
            params = kwargs
        return await _dispatch(name, params)

    for tool_name in sorted(scoped_tool_names()):
        setattr(ns, tool_name, _make_tool.__get__(tool_name, None))
    return ns


def sdk_usage_text() -> str:
    names = ", ".join(sorted(scoped_tool_names()))
    return (
        "In the run_code program, a `tools` namespace is available: "
        "each scoped tool is an async callable, e.g. "
        "`result = await tools.read_file(path='src/main.py')` or "
        "`result = await tools.grep_files(pattern='import', path='src')`. "
        "Tool failures raise ToolCallError(name, message). "
        "Return a JSON-serializable value from the program; captured stdout "
        "appears in logs. Only explicitly scoped capabilities are injected — "
        "calls to anything else are refused (and audited). Available tools: " + names
    )


def _render_result(value: Any) -> Any:
    if value is None or isinstance(value, (str, int, float, bool)):
        return value
    try:
        return json.loads(
            json.dumps(
                value, ensure_ascii=False, default=str, check_circular=True, indent=None
            )
        )
    except (ValueError, RecursionError, OverflowError):
        return str(value)




def _resolve_worker_cmd() -> list[str] | None:
    cmd = [sys.executable, "-m", "app.tools._sandbox_worker"]
    try:
        from app.isolation import child_applicable_level, resolve_level

        level = child_applicable_level(resolve_level().effective)
        cmd.append(f"--isolation-level={level.value}")
    except Exception as e:  # noqa: BLE001 — 解析失败不阻塞执行，但要留痕
        logger.warning("resolve isolation level failed, worker runs unhardened: %s", e)
    return cmd


class _RestrictedStdout:

    def __init__(self, session: Any) -> None:
        self._session = session
        self._buf = ""

    def readline(self) -> str:
        while True:
            nl = self._buf.find("\n")
            if nl >= 0:
                line, self._buf = self._buf[: nl + 1], self._buf[nl + 1 :]
                return line
            chunk = self._session.take_stream("out")
            if chunk:
                self._buf += chunk
                continue
            if self._session.returncode is not None:
                time.sleep(0.05)
                tail = self._session.take_stream("out")
                if tail:
                    self._buf += tail
                    continue
                if self._buf:
                    line, self._buf = self._buf, ""
                    return line
                return ""
            time.sleep(0.01)


class _RestrictedStderr:

    def __init__(self, session: Any) -> None:
        self._session = session
        self._buf = ""

    def __iter__(self) -> Any:
        while True:
            nl = self._buf.find("\n")
            if nl >= 0:
                line, self._buf = self._buf[: nl + 1], self._buf[nl + 1 :]
                yield line
                continue
            chunk = self._session.take_stream("err")
            if chunk:
                self._buf += chunk
                continue
            if self._session.returncode is not None:
                time.sleep(0.05)
                tail = self._session.take_stream("err")
                if tail:
                    self._buf += tail
                    continue
                if self._buf:
                    yield self._buf
                    self._buf = ""
                return
            time.sleep(0.01)


def _run_subprocess_sync(
    code: str,
    tool_names: list[str],
    timeout: int,
    loop: asyncio.AbstractEventLoop,
    context_snapshot: dict[str, Any] | None,
) -> dict[str, Any] | None:
    cmd = _resolve_worker_cmd()
    if cmd is None:
        return None

    try:
        from app.tools.sandbox import sandboxed_env

        proc = subprocess.Popen(
            cmd,
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            encoding="utf-8",
            errors="replace",
            bufsize=1,
            env=sandboxed_env(),
        )
        assert proc.stdin is not None and proc.stdout is not None
    except (OSError, FileNotFoundError) as e:
        logger.warning("subprocess start failed, will fallback to in-process: %s", e)
        return None
    except Exception as e:  # noqa: BLE001 — 任何启动异常都降级
        logger.warning("subprocess start unexpected error, will fallback: %s", e)
        return None

    assert proc.stdin is not None

    _job = None
    try:
        from app.isolation import resolve_level, wrap_async_process

        _job = wrap_async_process(proc, resolve_level())
    except Exception as e:  # noqa: BLE001
        logger.warning("job object attach failed (resource limits disabled): %s", e)

    deadline = time.time() + timeout

    stderr_buffer: list[str] = []
    stderr_lock = threading.Lock()

    def _drain_stderr() -> None:
        try:
            if proc.stderr:
                for line in proc.stderr:
                    with stderr_lock:
                        stderr_buffer.append(line)
        except Exception:
            pass

    stderr_thread = threading.Thread(target=_drain_stderr, daemon=True, name="stderr_drain")
    stderr_thread.start()

    try:
        init_msg = (
            json.dumps(
                {
                    "type": "init",
                    "code": code,
                    "tools": tool_names,
                },
                ensure_ascii=False,
            )
            + "\n"
        )
        try:
            proc.stdin.write(init_msg)
            proc.stdin.flush()
        except (BrokenPipeError, OSError) as e:
            _kill_proc_sync(proc)
            stderr_thread.join(timeout=1.0)
            with stderr_lock:
                stderr = "".join(stderr_buffer)[:500]
            return {
                "isError": True,
                "message": f"subprocess stdin write failed: {e}; stderr: {stderr}",
                "logs": "",
            }

        while True:
            line = _readline_with_deadline(proc, deadline)
            if line is None:
                _kill_proc_sync(proc)
                stderr_thread.join(timeout=1.0)
                return {
                    "isError": True,
                    "message": f"subprocess timed out after {timeout}s",
                    "logs": "",
                }
            if line == "":
                stderr_thread.join(timeout=1.0)
                with stderr_lock:
                    stderr = "".join(stderr_buffer)[:500]
                return {
                    "isError": True,
                    "message": f"subprocess exited unexpectedly: {stderr}",
                    "logs": "",
                }

            try:
                msg = json.loads(line)
            except json.JSONDecodeError as e:
                logger.warning(
                    "invalid IPC line from subprocess: %s (line=%r)", e, line[:200]
                )
                continue

            mtype = msg.get("type")
            if mtype == "tool_call":
                call_id = msg.get("call_id")
                name = msg.get("name", "")
                args = msg.get("args", {}) or {}

                future = asyncio.run_coroutine_threadsafe(
                    _safe_tool_call(
                        name,
                        args,
                        context_snapshot,
                        str(call_id or ""),
                        frozenset(tool_names),
                    ),
                    loop,
                )
                try:
                    result_obj = future.result(timeout=max(1, deadline - time.time()))
                except Exception as e:  # noqa: BLE001 — 工具调用失败
                    if time.time() >= deadline:
                        _kill_proc_sync(proc)
                        return {
                            "isError": True,
                            "message": f"tool call timed out (exceeded overall {timeout}s deadline)",
                            "logs": "",
                        }
                    resp: dict[str, Any] = {
                        "type": "tool_error",
                        "call_id": call_id,
                        "error": f"{type(e).__name__}: {e}",
                    }
                else:
                    if isinstance(result_obj, dict) and result_obj.get("error"):
                        resp = {
                            "type": "tool_error",
                            "call_id": call_id,
                            "error": str(result_obj["error"]),
                        }
                    else:
                        resp = {
                            "type": "tool_result",
                            "call_id": call_id,
                            "result": _render_result(result_obj),
                        }

                try:
                    proc.stdin.write(
                        json.dumps(resp, ensure_ascii=False, default=str) + "\n"
                    )
                    proc.stdin.flush()
                except (BrokenPipeError, OSError):
                    return {
                        "isError": True,
                        "message": "subprocess died during tool call",
                        "logs": "",
                    }
            elif mtype == "done":
                _wait_proc_sync(proc)
                return {
                    "logs": str(msg.get("logs", ""))[-MAX_LOG_CHARS:],
                    "result": _render_result(msg.get("result")),
                }
            elif mtype == "error":
                _wait_proc_sync(proc)
                return {
                    "isError": True,
                    "message": str(msg.get("message", "unknown subprocess error")),
                    "logs": str(msg.get("logs", ""))[-MAX_LOG_CHARS:],
                }
            else:
                logger.warning("unknown IPC message type: %s", mtype)
    except Exception as e:  # noqa: BLE001 — 主循环意外异常
        _kill_proc_sync(proc)
        stderr_thread.join(timeout=1.0)
        return {
            "isError": True,
            "message": f"orchestrator error: {type(e).__name__}: {e}",
            "logs": "",
        }


async def _record_nested_span(
    name: str,
    call_id: str,
    parent_call_id: str,
    span_id: str,
    parent_span_id: str,
    started: float,
    *,
    success: bool,
) -> None:
    from app.tools.context import get_tenant_id_int, get_tool_context

    trace_id = str(get_tool_context("trace_id", "") or "")
    if not trace_id or not span_id:
        return
    try:
        from app.trace import record_span

        await record_span(
            trace_id=trace_id,
            span_name=f"tool:{name}",
            duration_ms=int((time.monotonic() - started) * 1000),
            metadata={
                "tool_name": name,
                "success": success,
                "tool_call_id": call_id,
                "parent_tool_call_id": parent_call_id,
                "nested": True,
                "via": "run_code",
            },
            tenant_id=get_tenant_id_int(),
            span_id=span_id,
            parent_span_id=parent_span_id,
            kind="tool",
        )
    except Exception as e:  # noqa: BLE001 — 记账失败不影响工具结果
        logger.warning("nested tool span skipped (%s/%s): %s", name, call_id, e)


async def _safe_tool_call(
    name: str,
    args: dict[str, Any],
    context_snapshot: dict[str, Any] | None,
    call_id: str = "",
    allowed: frozenset[str] | None = None,
) -> Any:
    if context_snapshot is not None:
        from app.tools.context import restore_context

        restore_context(context_snapshot)

    from app.tools.context import get_tool_call_id, get_tool_span_id, tool_call_scope

    parent_call_id = get_tool_call_id()
    parent_span_id = get_tool_span_id()
    span_id = f"{parent_span_id}:call:{call_id}" if parent_span_id and call_id else ""

    started = time.monotonic()

    denial = authorize_nested_call(name, args, allowed=allowed)
    if denial:
        from app.tools.exec_audit import OUTCOME_BLOCKED, record_execution

        record_execution(
            tool=f"run_code:nested:{name}",
            command=json.dumps(
                {"call_id": call_id, "args": args}, ensure_ascii=False, default=str
            ),
            outcome=OUTCOME_BLOCKED,
            reason=denial,
            duration_ms=int((time.monotonic() - started) * 1000),
        )
        await _record_nested_span(
            name, call_id, parent_call_id, span_id, parent_span_id, started, success=False
        )
        return {
            "error": denial,
            "denied": True,
            "code": "nested_call_denied",
        }

    try:
        with tool_call_scope(call_id, span_id=span_id):
            result = await registry.execute(name, args)
    except BaseException:
        await _record_nested_span(
            name, call_id, parent_call_id, span_id, parent_span_id, started, success=False
        )
        raise
    await _record_nested_span(
        name,
        call_id,
        parent_call_id,
        span_id,
        parent_span_id,
        started,
        success=not (isinstance(result, dict) and result.get("error")),
    )
    return result


async def _run_in_subprocess(
    code: str, tool_names: list[str], timeout: int
) -> dict[str, Any] | None:
    from app.tools.context import get_all

    loop = asyncio.get_event_loop()
    context_snapshot = get_all()
    return await loop.run_in_executor(
        None,
        _run_subprocess_sync,
        code,
        tool_names,
        timeout,
        loop,
        context_snapshot,
    )


def _kill_proc_sync(proc: subprocess.Popen[str]) -> None:
    try:
        proc.kill()
    except (ProcessLookupError, OSError):
        pass


_READER_POOL: concurrent.futures.ThreadPoolExecutor | None = None


def _get_reader_pool() -> concurrent.futures.ThreadPoolExecutor:
    global _READER_POOL
    if _READER_POOL is None:
        _READER_POOL = concurrent.futures.ThreadPoolExecutor(
            max_workers=4,
            thread_name_prefix="subproc_reader",
        )
    return _READER_POOL


def _readline_with_deadline(
    proc: subprocess.Popen[str], deadline: float
) -> str | None:
    pool = _get_reader_pool()
    stdout = proc.stdout
    if stdout is None:  # pragma: no cover - 调用方都传 PIPE
        return None
    fut = pool.submit(stdout.readline)
    remaining = deadline - time.time()
    if remaining <= 0:
        return None
    try:
        return cast("str | None", fut.result(timeout=max(0.001, remaining)))
    except concurrent.futures.TimeoutError:
        _kill_proc_sync(proc)
        try:
            fut.result(timeout=2.0)
        except (concurrent.futures.TimeoutError, Exception):
            pass
        return None
    except Exception:
        return ""


def _wait_proc_sync(proc: subprocess.Popen[str], timeout: float = 2.0) -> None:
    try:
        proc.wait(timeout=timeout)
    except subprocess.TimeoutExpired:
        _kill_proc_sync(proc)




async def run_code(
    code: str, description: str = "", timeout: int = DEFAULT_TIMEOUT_SECONDS
) -> dict[str, Any]:
    if not code.strip():
        return {"error": "code is required"}
    timeout = max(1, min(timeout, 300))

    tool_names = sorted(scoped_tool_names())

    import time

    from app.tools.exec_audit import OUTCOME_ERROR, OUTCOME_OK, record_execution

    started = time.monotonic()
    result = await _run_in_subprocess(code, tool_names, timeout)

    if result is None:
        outcome = OUTCOME_ERROR
        reason: str | None = "sandbox subprocess unavailable"
    elif result.get("isError"):
        outcome = OUTCOME_ERROR
        reason = str(result.get("message", ""))[:200] or None
    else:
        outcome = OUTCOME_OK
        reason = None
    record_execution(
        tool="run_code",
        command=code,
        outcome=outcome,
        reason=reason,
        duration_ms=int((time.monotonic() - started) * 1000),
    )

    if result is not None:
        return result
    return {
        "isError": True,
        "message": "run_code sandbox subprocess unavailable; refusing to run in host process",
        "logs": "",
    }


registry.register(
    name="run_code",
    description=(
        "Write a Python async program that composes multiple tool calls into one step. "
        "The program body runs as `async def _main()`, with an injected `tools` namespace: "
        "`await tools.<name>(**args)` calls a **scoped** tool and returns its JSON result; "
        "tool failures raise ToolCallError. Calls outside the scope are refused and audited. "
        "Capture stdout goes to logs; `return` a "
        "JSON-serializable value as the result. Use this to batch several file/shell/search "
        "operations into a single round trip.\n\n" + sdk_usage_text()
    ),
    parameters={
        "type": "object",
        "properties": {
            "code": {
                "type": "string",
                "description": "Body of `async def _main():` — Python code using the tools namespace",
            },
            "description": {
                "type": "string",
                "description": "Short summary of what the program does",
            },
            "timeout": {
                "type": "integer",
                "description": "Timeout in seconds (default 60, max 300)",
                "default": 60,
            },
        },
        "required": ["code"],
    },
    handler=run_code,
)
