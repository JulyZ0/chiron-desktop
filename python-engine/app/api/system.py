from __future__ import annotations

import logging
from typing import Any

from fastapi import APIRouter, HTTPException
from pydantic import BaseModel

logger = logging.getLogger(__name__)

router = APIRouter(prefix="/v1/system", tags=["system"])

VALID_LEVELS = {"DEBUG", "INFO", "WARNING", "ERROR", "CRITICAL"}


@router.get("/browser-status")
async def browser_status() -> dict[str, Any]:
    from app.tools.browser import browser_runtime_status

    return browser_runtime_status()


class LogLevelUpdate(BaseModel):
    level: str


@router.post("/log-level")
async def update_log_level(update: LogLevelUpdate) -> dict[str, Any]:
    level = update.level.upper()
    if level not in VALID_LEVELS:
        raise HTTPException(
            status_code=400,
            detail=f"Invalid log level. Must be one of: {', '.join(sorted(VALID_LEVELS))}"
        )

    logging.getLogger().setLevel(getattr(logging, level))
    logging.getLogger("app").setLevel(getattr(logging, level))

    logger.info(f"Log level updated to {level}")

    return {
        "message": f"Log level updated to {level}",
        "level": level
    }


@router.get("/log-level")
async def get_current_log_level() -> dict[str, Any]:
    root_level = logging.getLevelName(logging.getLogger().getEffectiveLevel())
    app_level = logging.getLevelName(logging.getLogger("app").getEffectiveLevel())

    return {
        "root_level": root_level,
        "app_level": app_level
    }


@router.get("/egress-capability")
async def egress_capability() -> dict[str, Any]:
    from app.isolation import egress_capability as _capability

    return _capability()


@router.post("/price-sync")
async def trigger_price_sync() -> dict[str, Any]:
    from app.pricing.sync import sync_enabled, sync_once

    if not sync_enabled():
        return {"ok": False, "reason": "price sync disabled (MODEL_PRICE_SYNC=off)", "written": 0}

    written, disagreements = await sync_once()
    return {
        "ok": True,
        "written": written,
        "disagreements": len(disagreements),
        "detail": disagreements[:5],
    }
