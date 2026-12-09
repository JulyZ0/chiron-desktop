from __future__ import annotations

import contextlib
import json
import logging
import time
from dataclasses import dataclass
from typing import Any, cast

try:
    import resource
except ImportError:
    resource = cast(Any, None)

from fastapi import APIRouter, HTTPException, Request

from app.api.internal_auth import verify_gateway_key
from app.config import settings
from app.tools.sandbox import sandboxed_env

logger = logging.getLogger(__name__)

router = APIRouter(tags=["plugins"])


_POOL_DISABLED_REASON = "plugin pool not enabled on this instance (mcp_pool_enabled=false or not started)"


def _verify_gateway_key(request: Request) -> None:
    if not settings.llm_gateway_key:
        raise HTTPException(status_code=503, detail="LLM_GATEWAY_KEY not configured")
    provided = request.headers.get("X-API-Key", "")
    if provided != settings.llm_gateway_key:
        raise HTTPException(status_code=401, detail="invalid gateway key")


@router.get("/v1/plugins/status")
async def plugin_status(request: Request) -> dict[str, Any]:
    _verify_gateway_key(request)
    from app.main import get_plugin_pool

    pool = get_plugin_pool()
    if pool is None:
        return {"ok": False, "enabled": False, "reason": _POOL_DISABLED_REASON}
    return {"ok": True, **pool.status()}


@router.post("/v1/plugins/reload")
async def plugin_reload(request: Request) -> dict[str, Any]:
    _verify_gateway_key(request)
    from app.main import get_plugin_pool

    pool = get_plugin_pool()
    if pool is None:
        return {"ok": False, "enabled": False, "reason": _POOL_DISABLED_REASON}
    await pool.reconcile()
    return {"ok": True, **pool.status()}


@router.get("/v1/plugins/builtin")
async def builtin_plugin_list(request: Request) -> dict[str, Any]:
    verify_gateway_key(request)
    from app.plugins.builtin import available_builtin_plugins, builtin_plugins

    available = {p.name for p in available_builtin_plugins()}
    items = []
    for plugin in builtin_plugins():
        items.append(
            {
                "name": plugin.name,
                "command": plugin.command,
                "args": list(plugin.args),
                "description": plugin.description,
                "version": plugin.version,
                "read_only": plugin.read_only,
                "available": plugin.name in available,
                "install_hint": plugin.install_hint,
            }
        )
    return {"plugins": items}


@router.get("/v1/plugins/zcode")
async def zcode_plugin_packages(request: Request) -> dict[str, Any]:
    verify_gateway_key(request)
    from app.plugins.zcode_packages import package_descriptors

    return {"packages": package_descriptors()}


@router.get("/v1/commands")
async def zcode_plugin_commands(request: Request) -> dict[str, Any]:
    verify_gateway_key(request)
    from app.plugins.zcode_commands import command_descriptors

    return {"commands": command_descriptors()}


@dataclass
class PluginSandboxConfig:

    max_cpu_seconds: float = 10.0
    max_memory_mb: int = 256
    timeout_seconds: int = 30
    max_output_bytes: int = 1_048_576
    audit_log_enabled: bool = True


SANDBOX_CONFIG = PluginSandboxConfig()


async def run_plugin_in_sandbox(
    plugin_name: str,
    user_id: str,
    plugin_code: str,
    input_data: dict[str, Any],
) -> dict[str, Any]:
    import asyncio
    import sys as _sys
    from pathlib import Path as _Path

    runner_path = _Path(__file__).resolve().parents[2] / "plugin_runner.py"
    payload = {
        "plugin_name": plugin_name,
        "code": plugin_code,
        "input": input_data,
        "max_memory_mb": SANDBOX_CONFIG.max_memory_mb,
        "max_cpu_seconds": SANDBOX_CONFIG.max_cpu_seconds,
    }

    started = time.time()
    proc: asyncio.subprocess.Process | None = None
    _job: Any = None
    try:
        proc = await asyncio.create_subprocess_exec(
            _sys.executable,
            str(runner_path),
            stdin=asyncio.subprocess.PIPE,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
            cwd=str(runner_path.parent),
            env=sandboxed_env(),
        )
        from app.isolation import attach_job

        _job = attach_job(proc, label=f"plugin:{plugin_name}")
        payload_bytes = json.dumps(payload, ensure_ascii=False).encode("utf-8")
        stdout, stderr = await asyncio.wait_for(
            proc.communicate(payload_bytes),
            timeout=SANDBOX_CONFIG.timeout_seconds,
        )
    except TimeoutError:
        if proc is not None:
            proc.kill()
            with contextlib.suppress(ProcessLookupError):
                await proc.wait()
        result = {
            "success": False,
            "error": f"Plugin execution timed out after {SANDBOX_CONFIG.timeout_seconds}s",
        }
        _audit(plugin_name, user_id, input_data, result, started)
        return result
    except OSError as e:
        result = {"success": False, "error": f"failed to start plugin sandbox: {e}"}
        _audit(plugin_name, user_id, input_data, result, started)
        return result

    if len(stdout) > SANDBOX_CONFIG.max_output_bytes:
        result = {
            "success": False,
            "error": (
                f"plugin output exceeds limit "
                f"({len(stdout)} > {SANDBOX_CONFIG.max_output_bytes} bytes)"
            ),
        }
        _audit(plugin_name, user_id, input_data, result, started)
        return result

    try:
        result = json.loads(stdout.decode("utf-8", errors="replace"))
    except json.JSONDecodeError:
        err_text = stderr.decode("utf-8", errors="replace")[-2000:] if stderr else ""
        result = {
            "success": False,
            "error": f"plugin sandbox crashed (exit={proc.returncode}): {err_text or 'no stderr'}",
        }

    _audit(plugin_name, user_id, input_data, result, started)
    return result


def _audit(
    plugin_name: str, user_id: str, input_data: dict[str, Any], result: dict[str, Any], started: float
) -> None:
    if not SANDBOX_CONFIG.audit_log_enabled:
        return
    from app.plugins.audit import record_plugin

    record_plugin(
        plugin=plugin_name,
        action="execute",
        user_id=user_id,
        duration_ms=int((time.time() - started) * 1000),
        success=bool(result.get("success")),
        error=result.get("error"),
        input_keys=(
            sorted(input_data.keys()) if isinstance(input_data, dict) else [str(type(input_data))]
        ),
    )
