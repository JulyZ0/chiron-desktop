from __future__ import annotations

import asyncio
import contextlib
import io
import json
import logging
import os
import sys
from typing import Any

from app.tools.code_guard import check_static as _check_static
from app.tools.code_guard import safe_builtins as _safe_builtins

from app.tools.sandbox import apply_resource_limits as _apply_rlimit

logger = logging.getLogger(__name__)

MAX_LOG_CHARS = 20_000


class ToolCallError(Exception):

    def __init__(self, tool_name: str, message: str):
        self.tool_name = tool_name
        self.message = message
        super().__init__(f"ToolCallError({tool_name}): {message}")


class ToolProxy:

    def __init__(self, names: list[str]):
        self._names = set(names)
        self._call_id = 0
        self._lock = asyncio.Lock()

    async def _call(self, name: str, args: dict[str, Any]) -> Any:
        if name not in self._names:
            raise ToolCallError(name, f"tool '{name}' not registered for this run")

        async with self._lock:
            self._call_id += 1
            call_id = self._call_id

        _write_msg(
            {
                "type": "tool_call",
                "call_id": call_id,
                "name": name,
                "args": args,
            }
        )

        loop = asyncio.get_event_loop()
        try:
            line = await asyncio.wait_for(
                loop.run_in_executor(None, _read_msg),
                timeout=30.0,
            )
        except TimeoutError:
            raise ToolCallError(
                name, "parent process did not respond within 30s (timeout)"
            ) from None
        if not line:
            raise ToolCallError(name, "parent closed stdin (worker killed?)")

        try:
            msg = json.loads(line)
        except json.JSONDecodeError as e:
            raise ToolCallError(name, f"invalid IPC response: {e}") from e

        mtype = msg.get("type")
        if mtype == "tool_error":
            raise ToolCallError(name, str(msg.get("error", "unknown tool error")))
        if mtype != "tool_result":
            raise ToolCallError(name, f"unexpected IPC message type: {mtype}")
        return msg.get("result")

    def __getattr__(self, name: str) -> Any:
        if name.startswith("_"):
            raise AttributeError(name)

        async def _wrapped(*args: Any, **kwargs: Any) -> Any:
            if len(args) == 1 and isinstance(args[0], dict) and not kwargs:
                params: dict[str, Any] = args[0]
            else:
                params = kwargs
            return await self._call(name, params)

        return _wrapped


def _write_msg(msg: dict[str, Any]) -> None:
    data = (json.dumps(msg, ensure_ascii=False, default=str) + "\n").encode("utf-8")
    written = 0
    while written < len(data):
        n = os.write(1, data[written:])
        if n <= 0:
            break
        written += n


def _read_msg() -> str:
    return sys.stdin.readline()


def _run_program(code: str, tool_names: list[str]) -> int:
    denied = _check_static(code)
    if denied:
        _write_msg(
            {
                "type": "error",
                "message": f"blocked by static guard: {denied}",
                "logs": "",
            }
        )
        return 1

    log_buf = io.StringIO()
    proxy = ToolProxy(tool_names)

    ns: dict[str, Any] = {
        "tools": proxy,
        "ToolCallError": ToolCallError,
        "__builtins__": _safe_builtins(),
    }

    body = "\n".join(
        "    " + line if line.strip() else line for line in code.splitlines()
    )
    src = f"async def _main():\n{body}\n"

    try:
        exec(
            compile(src, "<sandbox>", "exec"), ns
        )  # noqa: S102 — 沙箱语义由部署策略约束
        main_fn = ns["_main"]

        async def _run() -> Any:
            with contextlib.redirect_stdout(log_buf):
                result = await main_fn()
            return result

        result = asyncio.run(_run())
        _write_msg(
            {
                "type": "done",
                "result": result,
                "logs": log_buf.getvalue()[-MAX_LOG_CHARS:],
            }
        )
        return 0
    except ToolCallError as e:
        _write_msg(
            {
                "type": "error",
                "message": f"tool call failed: {e.tool_name} — {e.message}",
                "logs": log_buf.getvalue()[-MAX_LOG_CHARS:],
            }
        )
        return 1
    except SyntaxError as e:
        _write_msg(
            {
                "type": "error",
                "message": f"syntax error: {e}",
                "logs": "",
            }
        )
        return 1
    except Exception as e:  # noqa: BLE001 — 模型程序异常按结构化错误返回
        _write_msg(
            {
                "type": "error",
                "message": f"{type(e).__name__}: {e}",
                "logs": log_buf.getvalue()[-MAX_LOG_CHARS:],
            }
        )
        return 1


def _parse_isolation_level(argv: list[str]) -> str:
    for arg in argv:
        if arg.startswith("--isolation-level="):
            return arg.split("=", 1)[1]
    return ""


def main() -> int:
    from app.isolation import apply_in_child, parse_level

    try:
        _level = parse_level(_parse_isolation_level(sys.argv))
    except ValueError as e:
        sys.stderr.write(f"[isolation] FATAL: {e}\n")
        return 2
    apply_in_child(_level)

    _apply_rlimit()

    init_line = sys.stdin.readline()
    if not init_line:
        _write_msg({"type": "error", "message": "no init message", "logs": ""})
        return 1

    try:
        init = json.loads(init_line)
    except json.JSONDecodeError as e:
        _write_msg({"type": "error", "message": f"invalid init: {e}", "logs": ""})
        return 1

    if init.get("type") != "init":
        _write_msg(
            {
                "type": "error",
                "message": f"expected init, got {init.get('type')}",
                "logs": "",
            }
        )
        return 1

    code = init.get("code", "")
    tool_names = init.get("tools", [])
    if not isinstance(tool_names, list):
        tool_names = []

    return _run_program(code, tool_names)


if __name__ == "__main__":
    sys.exit(main())
