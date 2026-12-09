from __future__ import annotations

import logging
import os
from pathlib import Path

logger = logging.getLogger(__name__)


def _degraded_mode() -> bool:
    raw = (os.getenv("DEGRADED_MODE") or "").strip().lower()
    if raw:
        return raw in ("1", "true", "yes", "on")
    try:
        from app.config import settings

        return bool(getattr(settings, "degraded_mode", False))
    except Exception:  # noqa: BLE001 — 诊断/门禁用途，读不到即视为生产口径
        return False


def verify_sandbox_root() -> None:
    from app.envmode import env_name as _current_env_name
    from app.envmode import is_production
    from app.tools.sandbox import SANDBOX_ROOT_ENV, sandbox_root

    env_name = _current_env_name()
    is_prod = is_production()
    allow_local = (os.getenv("CHIRON_ALLOW_LOCAL_SANDBOX") or "").strip().lower() in (
        "1",
        "true",
        "yes",
        "on",
    )
    raw = (os.getenv(SANDBOX_ROOT_ENV) or "").strip()
    resolved = sandbox_root()

    if raw:
        logger.info("%s=%s (resolved: %s)", SANDBOX_ROOT_ENV, raw, resolved)
        if not allow_local and _is_inside_cwd(resolved):
            logger.warning(
                "%s resolves inside the process working directory (%s). Multi-replica "
                "deployments need a shared volume (NFS/PVC) — otherwise every replica "
                "keeps its own copy of user workspaces.",
                resolved,
                Path.cwd(),
            )
    else:
        logger.warning(
            "%s is not set — agent file/shell/git tools will use the process-local default "
            "(%s). Multi-replica deployments MUST set %s to a shared volume, otherwise "
            "a user's files written on one replica are invisible on another.",
            SANDBOX_ROOT_ENV,
            resolved,
            SANDBOX_ROOT_ENV,
        )

    if is_prod and not raw and not allow_local:
        logger.error(
            "Refusing to start: production detected (env_name=%s) but %s is not set "
            "(agent sandbox would fall back to the process-local path %s). "
            "Reason: %s/{tenant}/{user}/workspace is where all agent file, shell and git "
            "tools operate; with a per-replica path, a task handled by a different replica "
            "cannot see files written by another (intermittent 'amnesia' in file workflows). "
            "Fix: point %s at a shared volume, e.g. %s=/shared/chiron-sandbox; "
            "for single-node development only, bypass with CHIRON_ALLOW_LOCAL_SANDBOX=true.",
            env_name,
            SANDBOX_ROOT_ENV,
            resolved,
            SANDBOX_ROOT_ENV,
            SANDBOX_ROOT_ENV,
            SANDBOX_ROOT_ENV,
        )
        raise RuntimeError(
            f"{SANDBOX_ROOT_ENV} must point to a shared volume when env={env_name} "
            "(set CHIRON_ALLOW_LOCAL_SANDBOX=true for single-node development)"
        )


def verify_sandbox_backend() -> None:
    allowed = ("service", "local")
    raw = (os.getenv("SANDBOX_BACKEND") or "").strip()
    backend = raw.lower() or "service"

    if backend not in allowed:
        logger.error(
            "Refusing to start: SANDBOX_BACKEND=%r is not a valid value. "
            "Reason: only an exact 'service' activates the isolated sandbox service; any "
            "other value silently falls back to in-process execution, where the static "
            "guards are a speed bump rather than a boundary. "
            "Fix: SANDBOX_BACKEND=service (plus SANDBOX_SERVICE_URL), or explicitly "
            "SANDBOX_BACKEND=local to opt out.",
            raw,
        )
        raise RuntimeError(
            f"SANDBOX_BACKEND={raw!r} is invalid; allowed values are {allowed} "
            "(empty means 'service')"
        )

    if backend == "local":
        logger.warning(
            "SANDBOX_BACKEND=local — command/code execution runs inside the engine "
            "process (the in-process sandbox is not a security boundary). "
            "Use SANDBOX_BACKEND=service for isolated execution."
        )
        return

    url = (os.getenv("SANDBOX_SERVICE_URL") or "").strip()
    if not url:
        if _degraded_mode():
            logger.warning(
                "SANDBOX_BACKEND=service but SANDBOX_SERVICE_URL is not set — degraded "
                "mode (DEGRADED_MODE=true) ⇒ command/code execution runs IN-PROCESS "
                "(the in-process sandbox is not a security boundary; single-node dev only)"
            )
            return
        logger.error(
            "Refusing to start: SANDBOX_BACKEND=service but SANDBOX_SERVICE_URL is not set. "
            "Reason: without the URL the execution branch is skipped silently and every "
            "command runs in-process instead of in the isolated sandbox container. "
            "Fix: set SANDBOX_SERVICE_URL (e.g. http://sandbox-lb:8001), or explicitly opt "
            "out with SANDBOX_BACKEND=local."
        )
        raise RuntimeError(
            "SANDBOX_BACKEND=service requires SANDBOX_SERVICE_URL "
            "(or set SANDBOX_BACKEND=local to opt out of isolation)"
        )

    logger.info("Sandbox backend: service at %s (isolated execution)", url)


def verify_isolation_level() -> None:
    from app.isolation import configured_level, downgrade_allowed, resolve_level

    try:
        requested = configured_level()
    except (ValueError, RuntimeError) as exc:
        logger.error("Refusing to start: %s", exc)
        raise RuntimeError(str(exc)) from exc

    decision = resolve_level(requested)

    if decision.below_floor:
        msg = (
            f"隔离档位低于硬底线：请求 {decision.requested.value}，"
            f"实际 {decision.effective.value}（{'；'.join(decision.reasons) or '原因未知'}）"
        )
        logger.error(
            "Refusing to start: %s. 这一档不受 SANDBOX_ISOLATION_ALLOW_DOWNGRADE 影响 —— "
            "该开关只放宽到稍弱的隔离，不放行没有隔离。修好机制后重试。",
            msg,
        )
        raise RuntimeError(msg) from None

    if decision.degraded:
        msg = (
            f"隔离档位降级：请求 {decision.requested.value}，实际 {decision.effective.value}"
            f"（{'；'.join(decision.reasons) or '原因未知'}）"
        )
        if not downgrade_allowed():
            logger.error(
                "Refusing to start: %s. 修好机制，或显式设 "
                "SANDBOX_ISOLATION_ALLOW_DOWNGRADE=true 表示接受降级。",
                msg,
            )
            raise RuntimeError(msg)
        logger.warning("%s —— 已由 SANDBOX_ISOLATION_ALLOW_DOWNGRADE 显式允许", msg)
        return

    logger.info("执行隔离: %s（Windows 原生机制）", decision.describe())


def verify_media_store() -> None:
    backend = (os.getenv("MEDIA_STORE_BACKEND") or "local").strip().lower()

    if backend == "s3":
        missing = [
            key for key in ("S3_BUCKET", "S3_ENDPOINT_URL") if not (os.getenv(key) or "").strip()
        ]
        if missing:
            logger.error(
                "Refusing to start: MEDIA_STORE_BACKEND=s3 but %s missing. "
                "Reason: media writes would fall back to a process-local path, so files "
                "produced on one replica return 404 when served from another. "
                "Fix: set %s (plus S3_ACCESS_KEY/S3_SECRET_KEY when the bucket requires them).",
                ", ".join(missing),
                ", ".join(missing),
            )
            raise RuntimeError(
                "MEDIA_STORE_BACKEND=s3 requires S3_BUCKET and S3_ENDPOINT_URL"
            )
        logger.info(
            "Media store backend: s3 (bucket=%s, prefix=%s)",
            os.getenv("S3_BUCKET"),
            os.getenv("S3_PREFIX", "media/"),
        )
        return

    logger.warning(
        "Media store backend: local (path=%s). Multi-replica deployments should set "
        "MEDIA_STORE_BACKEND=s3 with S3_* so generated media is visible to every replica.",
        os.getenv("MEDIA_STORE_PATH", os.path.join(".", "data", "media")),
    )


def _is_inside_cwd(path: Path) -> bool:
    try:
        return path.resolve().is_relative_to(Path.cwd().resolve())
    except Exception:  # noqa: BLE001 - 诊断用途，失败即视为无告警
        return False
