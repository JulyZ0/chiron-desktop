from __future__ import annotations

import hmac

from fastapi import HTTPException, Request

from app.config import settings


def verify_gateway_key(request: Request) -> None:
    internal = settings.internal_token
    provided_internal = request.headers.get("X-Internal-Token", "")
    if internal and provided_internal and hmac.compare_digest(provided_internal, internal):
        return

    gateway_key = settings.llm_gateway_key
    provided_key = request.headers.get("X-API-Key", "")
    if gateway_key and provided_key and hmac.compare_digest(provided_key, gateway_key):
        return

    if not internal and not gateway_key:
        raise HTTPException(
            status_code=503,
            detail="neither INTERNAL_TOKEN nor LLM_GATEWAY_KEY configured",
        )
    raise HTTPException(status_code=401, detail="invalid gateway credentials")


_verify_gateway_key = verify_gateway_key
