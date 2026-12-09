from __future__ import annotations

import asyncio
import hmac
import os
import sys
from pathlib import Path
from typing import Any

_ENGINE_DIR = Path(__file__).resolve().parent.parent / "python-engine"
if _ENGINE_DIR.is_dir() and str(_ENGINE_DIR) not in sys.path:
    sys.path.insert(0, str(_ENGINE_DIR))

from app.tools.sandbox import run_in_sandbox  # noqa: E402
from fastapi import FastAPI, Header, HTTPException  # noqa: E402
from pydantic import BaseModel, Field  # noqa: E402

TOKEN_ENV = "INTERNAL_TOKEN"

DEFAULT_TIMEOUT_SECONDS = 120

MAX_INFLIGHT = max(1, int(os.getenv("SANDBOX_MAX_INFLIGHT", "8") or 8))

QUEUE_TIMEOUT_SECONDS = float(os.getenv("SANDBOX_QUEUE_TIMEOUT_SECONDS", "30") or 30)

_stats: dict[str, int] = {
    "inflight": 0,
    "queued": 0,
    "executed_total": 0,
    "rejected_total": 0,
}

_semaphore = asyncio.Semaphore(MAX_INFLIGHT)

app = FastAPI(title="chiron-sandbox", docs_url=None, redoc_url=None, openapi_url=None)


class RunRequest(BaseModel):
    command: str
    tenant_id: str = ""
    user_id: str = ""
    session_id: str = ""
    timeout_seconds: int = Field(default=DEFAULT_TIMEOUT_SECONDS, ge=1)


def require_token(provided: str) -> None:
    expected = (os.getenv(TOKEN_ENV) or "").strip()
    if not expected:
        raise HTTPException(status_code=503, detail=f"{TOKEN_ENV} is not configured")
    if not provided or not hmac.compare_digest(provided, expected):
        raise HTTPException(status_code=401, detail="invalid internal token")


def to_client_shape(result: dict[str, Any]) -> dict[str, Any]:
    if "exit_code" in result:
        return {
            "stdout": result.get("stdout", ""),
            "stderr": result.get("stderr", ""),
            "exit_code": result.get("exit_code"),
            "truncated": bool(result.get("truncated")),
        }
    reason = str(result.get("error") or result.get("reason") or "execution failed")
    if result.get("error") == "timeout":
        reason = f"timed out after {result.get('timeout')}s"
    return {"stdout": "", "stderr": reason, "exit_code": -1, "truncated": False}


@app.get("/v1/internal/exec/health")
async def health(x_internal_token: str = Header(default="")) -> dict[str, Any]:
    require_token(x_internal_token)
    return {"status": "ok", "service": "chiron-sandbox"}


@app.get("/v1/internal/exec/stats")
async def stats(x_internal_token: str = Header(default="")) -> dict[str, Any]:
    require_token(x_internal_token)
    return {
        "max_inflight": MAX_INFLIGHT,
        "queue_timeout_seconds": QUEUE_TIMEOUT_SECONDS,
        **_stats,
    }


@app.post("/v1/internal/exec/run")
async def run(
    req: RunRequest, x_internal_token: str = Header(default="")
) -> dict[str, Any]:
    require_token(x_internal_token)

    _stats["queued"] += 1
    try:
        await asyncio.wait_for(_semaphore.acquire(), timeout=QUEUE_TIMEOUT_SECONDS)
    except TimeoutError:
        _stats["queued"] -= 1
        _stats["rejected_total"] += 1
        return {
            "stdout": "",
            "stderr": (
                f"queue timeout after {QUEUE_TIMEOUT_SECONDS:g}s "
                f"(max_inflight={MAX_INFLIGHT}) — 沙箱执行容量已满，请扩容或降低并发"
            ),
            "exit_code": -1,
            "truncated": False,
        }
    _stats["queued"] -= 1
    _stats["inflight"] += 1
    try:
        if req.tenant_id or req.user_id or req.session_id:
            from app.tools.context import set_tool_context

            set_tool_context(
                tenant_id=req.tenant_id, user_id=req.user_id, session_id=req.session_id
            )

        timeout = min(int(req.timeout_seconds or DEFAULT_TIMEOUT_SECONDS), DEFAULT_TIMEOUT_SECONDS)
        result = await run_in_sandbox(req.command, timeout=timeout)
        _stats["executed_total"] += 1
        return to_client_shape(result)
    finally:
        _stats["inflight"] -= 1
        _semaphore.release()
