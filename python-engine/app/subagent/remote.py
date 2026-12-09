from __future__ import annotations

import json
import logging
import random
from dataclasses import dataclass, field
from typing import Any

logger = logging.getLogger(__name__)

DEFAULT_REMOTE_TIMEOUT = 300.0

REMOTE_RUN_PATH = "/v1/internal/subagent/run"


@dataclass
class RemoteResult:
    ok: bool
    payload: dict[str, Any] = field(default_factory=dict)
    error: str = ""
    engine: str = ""


async def list_remote_engines(*, exclude: str = "") -> list[dict[str, str]]:
    try:
        from app.redis_client import get_redis
        from app.redis_keys import rkey

        redis = await get_redis()
        if redis is None:
            return []

        prefix = rkey("engine:instance:")
        found: list[dict[str, str]] = []
        cursor = 0
        while True:
            cursor, keys = await redis.scan(cursor=cursor, match=f"{prefix}*", count=100)
            for key in keys or []:
                name = key.decode() if isinstance(key, (bytes, bytearray)) else str(key)
                instance_id = name[len(prefix) :] if name.startswith(prefix) else name
                if not instance_id or instance_id == exclude:
                    continue
                raw = await redis.get(key)
                if not raw:
                    continue
                try:
                    data = json.loads(raw.decode() if isinstance(raw, (bytes, bytearray)) else raw)
                except (TypeError, ValueError):
                    continue
                url = str((data or {}).get("url") or "")
                if url:
                    found.append({"instance_id": instance_id, "url": url})
            if cursor == 0:
                break
        return found
    except Exception as exc:  # noqa: BLE001 — 发现失败按"没有远端"处理（调用方会回退本实例）
        logger.warning("remote engine discovery failed: %s", exc)
        return []


async def resolve_engine(ref: str) -> dict[str, str] | None:
    exclude = ""
    try:
        from app.subagent.affinity import cached_instance_id

        exclude = cached_instance_id() or ""
    except Exception:  # noqa: BLE001
        exclude = ""

    engines = await list_remote_engines(exclude=exclude)
    if not engines:
        return None
    wanted = (ref or "auto").strip()
    if wanted in ("", "auto"):
        return random.choice(engines)
    for engine in engines:
        if engine["instance_id"] == wanted:
            return engine
    logger.info("remote engine %r not found among %d live instance(s)", wanted, len(engines))
    return None


async def run_remote(
    *,
    engine: dict[str, str],
    task: str,
    tenant_id: int,
    user_id: str,
    session_id: str = "",
    mode: str = "normal",
    max_turns: int = 5,
    allow_write: bool = False,
    depth: int = 0,
    unattended: bool = False,
    timeout: float = DEFAULT_REMOTE_TIMEOUT,
) -> RemoteResult:
    instance_id = str(engine.get("instance_id") or "")
    base_url = str(engine.get("url") or "").rstrip("/")
    if not base_url:
        return RemoteResult(ok=False, error="remote engine has no url", engine=instance_id)

    try:
        from app.config import settings
    except Exception:  # noqa: BLE001
        return RemoteResult(ok=False, error="settings unavailable", engine=instance_id)

    if not settings.internal_token:
        return RemoteResult(ok=False, error="internal token not configured", engine=instance_id)

    body = {
        "task": task,
        "tenant_id": tenant_id,
        "user_id": user_id,
        "session_id": session_id,
        "mode": mode,
        "max_turns": int(max_turns or 0),
        "allow_write": bool(allow_write),
        "depth": int(depth or 0),
        "unattended": bool(unattended),
    }
    try:
        from app.http_client import shared_client

        async with shared_client(timeout=timeout) as client:
            response = await client.post(
                f"{base_url}{REMOTE_RUN_PATH}",
                json=body,
                headers={"X-Internal-Token": settings.internal_token},
            )
            response.raise_for_status()
            data = response.json()
    except Exception as exc:  # noqa: BLE001 — 远端故障是"可回退"的情形，不是异常
        return RemoteResult(
            ok=False, error=f"remote engine call failed: {str(exc)[:160]}", engine=instance_id
        )

    payload = data.get("data", data) if isinstance(data, dict) else None
    if not isinstance(payload, dict):
        return RemoteResult(ok=False, error="remote engine returned a bad payload", engine=instance_id)
    return RemoteResult(ok=True, payload=payload, engine=instance_id)


def _wrap_if_needed(text: str, *, run_id: str, profile: str, status: str) -> str:
    if "<subagent-result" in text:
        return text
    from app.agent.subagent_runner import _wrap_result

    return _wrap_result(run_id, profile, status, text, False)


class RemoteSubagentTarget:

    prefix = "remote"

    def __init__(self, ref: str) -> None:
        self.ref = ref.strip() or "auto"

    @property
    def name(self) -> str:
        return f"{self.prefix}:{self.ref}"

    @property
    def description(self) -> str:
        return "Run the sub-agent on another engine instance (remote delegation)"

    async def run(self, task: str, ctx: Any) -> Any:
        from app.config import settings
        from app.subagent.registry_targets import failed_result, result_from_payload
        from app.tools.context import get_tool_context

        if not getattr(settings, "remote_subagent_enabled", False):
            return failed_result(
                "remote subagents are disabled (set REMOTE_SUBAGENT_ENABLED=true to enable)"
            )

        engine = await resolve_engine(self.ref)
        if engine is None:
            return await self._fallback(task, ctx, reason="no live remote engine")

        result = await run_remote(
            engine=engine,
            task=task,
            tenant_id=ctx.tenant_id,
            user_id=ctx.user_id,
            session_id=ctx.session_id,
            mode=ctx.mode,
            depth=ctx.depth,
            unattended=bool(get_tool_context("unattended", False)),
        )
        if not result.ok:
            return await self._fallback(task, ctx, reason=result.error)

        payload = dict(result.payload)
        payload["output"] = _wrap_if_needed(
            str(payload.get("output") or ""),
            run_id=str(payload.get("result_ref") or ""),
            profile=self.name,
            status=str(payload.get("status") or "completed"),
        )
        payload.setdefault("profile", self.name)
        return result_from_payload(payload)

    async def _fallback(self, task: str, ctx: Any, *, reason: str) -> Any:
        from app.subagent.registry_targets import failed_result

        if ctx.run_child is None:
            return failed_result(f"remote delegation unavailable ({reason}) and no local fallback")
        logger.info("remote delegation falling back to local child: %s", reason)
        return await ctx.run_child(task)
