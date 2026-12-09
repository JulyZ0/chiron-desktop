from __future__ import annotations

import asyncio
import contextlib
import json
import logging
import os
import shlex
import sys
import time
from dataclasses import dataclass
from pathlib import Path
from typing import Any
from urllib.parse import urlparse

from app.config import settings
from app.tools.sandbox import _normalize_exe, _rlimit_kwargs, sandboxed_env, truncate_execute_output

logger = logging.getLogger(__name__)

_HOOK_MAX_MEMORY_MB = 128
_HOOK_MAX_CPU_SECONDS = 5.0

_MAX_OUTPUT_BYTES = 262_144

_RUNNER_PATH = Path(__file__).resolve().parents[2] / "plugin_runner.py"

BLOCK_EXIT_CODE = 2

COMMAND_BLOCKED_PREFIX = "command blocked"

WEBHOOK_BLOCKED_PREFIX = "webhook blocked"

_MAX_WEBHOOK_BYTES = 64 << 10


@dataclass(frozen=True)
class HookOutcome:

    success: bool
    output: Any
    error: str | None
    exit_code: int | None
    duration_ms: int
    timed_out: bool
    truncated: bool = False


def _elapsed_ms(started: float) -> int:
    return int((time.time() - started) * 1000)


async def _terminate(proc: asyncio.subprocess.Process | None) -> None:
    if proc is None:
        return
    with contextlib.suppress(ProcessLookupError):
        proc.kill()
    with contextlib.suppress(Exception):
        await proc.wait()


async def run_hook(
    *, name: str, code: str, context: dict[str, Any], timeout: float
) -> HookOutcome:
    payload = {
        "plugin_name": name,
        "code": code,
        "input": context,
        "max_memory_mb": _HOOK_MAX_MEMORY_MB,
        "max_cpu_seconds": _HOOK_MAX_CPU_SECONDS,
    }
    started = time.time()
    proc: asyncio.subprocess.Process | None = None
    _job: Any = None
    try:
        proc = await asyncio.create_subprocess_exec(
            sys.executable,
            str(_RUNNER_PATH),
            stdin=asyncio.subprocess.PIPE,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
            cwd=str(_RUNNER_PATH.parent),
            env=sandboxed_env(),
        )
        from app.isolation import attach_job

        _job = attach_job(proc, label="hook:python")
        stdout, stderr = await asyncio.wait_for(
            proc.communicate(json.dumps(payload, ensure_ascii=False).encode("utf-8")),
            timeout=timeout,
        )
    except TimeoutError:
        await _terminate(proc)
        return HookOutcome(
            success=False,
            output=None,
            error=f"hook timed out after {timeout}s",
            exit_code=None,
            duration_ms=_elapsed_ms(started),
            timed_out=True,
        )
    except OSError as exc:
        return HookOutcome(
            success=False,
            output=None,
            error=f"failed to start hook sandbox: {exc}",
            exit_code=None,
            duration_ms=_elapsed_ms(started),
            timed_out=False,
        )

    exit_code = proc.returncode
    if len(stdout) > _MAX_OUTPUT_BYTES:
        return HookOutcome(
            success=False,
            output=None,
            error=f"hook output exceeds limit ({len(stdout)} > {_MAX_OUTPUT_BYTES} bytes)",
            exit_code=exit_code,
            duration_ms=_elapsed_ms(started),
            timed_out=False,
        )

    try:
        parsed = json.loads(stdout.decode("utf-8", errors="replace"))
    except json.JSONDecodeError:
        tail = stderr.decode("utf-8", errors="replace")[-1000:] if stderr else "no stderr"
        return HookOutcome(
            success=False,
            output=None,
            error=f"hook sandbox crashed (exit={exit_code}): {tail}",
            exit_code=exit_code,
            duration_ms=_elapsed_ms(started),
            timed_out=False,
        )

    return HookOutcome(
        success=bool(parsed.get("success")),
        output=parsed.get("output"),
        error=parsed.get("error"),
        exit_code=exit_code,
        duration_ms=_elapsed_ms(started),
        timed_out=False,
    )



_ALLOWLIST_SEP = ","


def _strip_wrapping_quotes(token: str) -> str:
    if len(token) >= 2 and token[0] == token[-1] and token[0] in ("'", '"'):
        return token[1:-1]
    return token


def split_command(command: str) -> tuple[list[str], str | None]:
    text = (command or "").strip()
    if not text:
        return [], "empty command"
    posix = os.name != "nt"
    try:
        parts = shlex.split(text, posix=posix)
    except ValueError as exc:
        return [], f"invalid command syntax: {exc}"
    if not posix:
        parts = [_strip_wrapping_quotes(item) for item in parts]
    if not parts or not parts[0]:
        return [], "empty command"
    return parts, None


def _csv_entries(raw: str | None) -> list[str]:
    return [item.strip() for item in (raw or "").split(_ALLOWLIST_SEP) if item.strip()]


def _allowlist_entries() -> list[str]:
    return _csv_entries(getattr(settings, "hooks_command_allowlist", ""))


def _exe_identity(token: str) -> str:
    if os.path.isabs(token):
        try:
            return os.path.normcase(str(Path(token).resolve()))
        except OSError:  # pragma: no cover — 解析失败只可能是路径畸形
            return ""
    return _normalize_exe(token)


def command_policy_error(command: str) -> str | None:
    if not getattr(settings, "hooks_allow_commands", False):
        return "command hooks are disabled (hooks_allow_commands=false)"
    argv, reason = split_command(command)
    if reason:
        return reason
    allowed = {identity for identity in (_exe_identity(item) for item in _allowlist_entries()) if identity}
    if not allowed:
        return "no hook command allowlist configured (hooks_command_allowlist is empty)"
    if _exe_identity(argv[0]) not in allowed:
        return f"executable not in hooks_command_allowlist: {argv[0]}"
    return None


def _command_cwd() -> str:
    config_path = str(getattr(settings, "hooks_config_path", "") or "")
    if config_path:
        parent = Path(config_path).expanduser().parent
        if parent.is_dir():
            return str(parent)
    return os.getcwd()


def _stderr_tail(text: str) -> str:
    return (text or "").strip()[-1000:]


async def run_command_hook(
    *, name: str, command: str, context: dict[str, Any], timeout: float
) -> HookOutcome:
    policy = command_policy_error(command)
    if policy:
        return HookOutcome(
            success=False,
            output=None,
            error=f"{COMMAND_BLOCKED_PREFIX}: {policy}",
            exit_code=None,
            duration_ms=0,
            timed_out=False,
        )
    argv, reason = split_command(command)
    if reason:  # pragma: no cover — `command_policy_error` 已判过同一条
        return HookOutcome(
            success=False,
            output=None,
            error=f"{COMMAND_BLOCKED_PREFIX}: {reason}",
            exit_code=None,
            duration_ms=0,
            timed_out=False,
        )

    started = time.time()
    proc: asyncio.subprocess.Process | None = None
    _job: Any = None
    try:
        proc = await asyncio.create_subprocess_exec(
            *argv,
            stdin=asyncio.subprocess.PIPE,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
            cwd=_command_cwd(),
            env=sandboxed_env(),
            **_rlimit_kwargs(),
        )
        from app.isolation import attach_job

        _job = attach_job(proc, label="hook:command")
        stdout, stderr = await asyncio.wait_for(
            proc.communicate(json.dumps(context, ensure_ascii=False).encode("utf-8")),
            timeout=timeout,
        )
    except TimeoutError:
        await _terminate(proc)
        return HookOutcome(
            success=False,
            output=None,
            error=f"hook command timed out after {timeout}s",
            exit_code=None,
            duration_ms=_elapsed_ms(started),
            timed_out=True,
        )
    except OSError as exc:
        return HookOutcome(
            success=False,
            output=None,
            error=f"failed to start hook command: {exc}",
            exit_code=None,
            duration_ms=_elapsed_ms(started),
            timed_out=False,
        )

    exit_code = proc.returncode
    stdout_text, stdout_truncated = truncate_execute_output(stdout.decode("utf-8", errors="replace"))
    stderr_text, stderr_truncated = truncate_execute_output(stderr.decode("utf-8", errors="replace"))
    truncated = stdout_truncated or stderr_truncated

    if exit_code == BLOCK_EXIT_CODE:
        return HookOutcome(
            success=True,
            output={"decision": "deny", "reason": _stderr_tail(stderr_text) or "blocked by hook command"},
            error=None,
            exit_code=exit_code,
            duration_ms=_elapsed_ms(started),
            timed_out=False,
            truncated=truncated,
        )
    if exit_code != 0:
        tail = _stderr_tail(stderr_text) or "no stderr"
        return HookOutcome(
            success=False,
            output=None,
            error=f"hook command exited {exit_code}: {tail}",
            exit_code=exit_code,
            duration_ms=_elapsed_ms(started),
            timed_out=False,
            truncated=truncated,
        )

    output: Any = None
    text = stdout_text.strip()
    if text:
        try:
            parsed = json.loads(text)
        except json.JSONDecodeError:
            logger.warning("hook command %r exited 0 but stdout is not JSON: %s", name, text[:200])
        else:
            output = parsed
    return HookOutcome(
        success=True,
        output=output,
        error=None,
        exit_code=exit_code,
        duration_ms=_elapsed_ms(started),
        timed_out=False,
        truncated=truncated,
    )




def webhook_target_error(url: str) -> str | None:
    if not getattr(settings, "hooks_allow_webhooks", False):
        return "webhook hooks are disabled (hooks_allow_webhooks=false)"
    host = (urlparse(url or "").hostname or "").lower()
    if not host:
        return f"invalid webhook url: {url!r}"
    allowed = {item.lower() for item in _csv_entries(getattr(settings, "hooks_webhook_allowlist", ""))}
    if not allowed:
        return "no hook webhook allowlist configured (hooks_webhook_allowlist is empty)"
    if host not in allowed:
        return f"host not in hooks_webhook_allowlist: {host}"
    return None


def webhook_payload(context: dict[str, Any]) -> dict[str, Any]:
    from app.audit_log import utc_timestamp

    payload: dict[str, Any] = {
        "event": str(context.get("event", "")),
        "ts": utc_timestamp(),
    }
    if context.get("tool_name"):
        payload["tool_name"] = str(context["tool_name"])
    if "ok" in context:
        payload["ok"] = bool(context["ok"])
    return payload


async def run_webhook_hook(
    *, name: str, url: str, context: dict[str, Any], timeout: float
) -> HookOutcome:
    policy = webhook_target_error(url)
    if policy:
        return HookOutcome(
            success=False,
            output=None,
            error=f"{WEBHOOK_BLOCKED_PREFIX}: {policy}",
            exit_code=None,
            duration_ms=0,
            timed_out=False,
        )

    from app.tools.ssrf import assert_safe_url

    try:
        assert_safe_url(url)
    except ValueError as exc:
        return HookOutcome(
            success=False,
            output=None,
            error=f"{WEBHOOK_BLOCKED_PREFIX}: SSRF check failed: {exc}",
            exit_code=None,
            duration_ms=0,
            timed_out=False,
        )

    import httpx

    from app.http_client import shared_client

    started = time.time()
    try:
        async with shared_client(timeout=timeout, follow_redirects=False) as client:
            async with client.stream("POST", url, json=webhook_payload(context)) as resp:
                status = resp.status_code
                total = 0
                chunks: list[bytes] = []
                async for chunk in resp.aiter_bytes():
                    total += len(chunk)
                    if total > _MAX_WEBHOOK_BYTES:
                        return HookOutcome(
                            success=False,
                            output=None,
                            error=f"hook webhook response exceeds {_MAX_WEBHOOK_BYTES} bytes",
                            exit_code=status,
                            duration_ms=_elapsed_ms(started),
                            timed_out=False,
                        )
                    chunks.append(chunk)
                body = b"".join(chunks)
    except httpx.TimeoutException:
        return HookOutcome(
            success=False,
            output=None,
            error=f"hook webhook timed out after {timeout}s",
            exit_code=None,
            duration_ms=_elapsed_ms(started),
            timed_out=True,
        )
    except Exception as exc:  # noqa: BLE001 — 出站失败一律非阻断，但必留审计
        return HookOutcome(
            success=False,
            output=None,
            error=f"hook webhook transport error: {exc}",
            exit_code=None,
            duration_ms=_elapsed_ms(started),
            timed_out=False,
        )

    text = body.decode("utf-8", errors="replace").strip()
    if not 200 <= status < 300:
        tail = text[-1000:] or "no body"
        return HookOutcome(
            success=False,
            output=None,
            error=f"hook webhook returned {status}: {tail}",
            exit_code=status,
            duration_ms=_elapsed_ms(started),
            timed_out=False,
        )

    output: Any = None
    if text:
        try:
            output = json.loads(text)
        except json.JSONDecodeError:
            logger.warning(
                "hook webhook %r returned 2xx but its body is not JSON: %s", name, text[:200]
            )
    return HookOutcome(
        success=True,
        output=output,
        error=None,
        exit_code=status,
        duration_ms=_elapsed_ms(started),
        timed_out=False,
    )
