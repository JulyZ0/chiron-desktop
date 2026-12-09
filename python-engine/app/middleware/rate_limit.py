from __future__ import annotations

import logging
from typing import Any

from starlette.middleware.base import BaseHTTPMiddleware, RequestResponseEndpoint
from starlette.requests import Request
from starlette.responses import JSONResponse, Response

from app.gateway.ratelimit import TenantRateLimiter
from app.observability.logging import tenant_id_var

logger = logging.getLogger(__name__)


class RateLimitMiddleware(BaseHTTPMiddleware):

    def __init__(self, app: Any, limiter: TenantRateLimiter) -> None:
        super().__init__(app)
        self._limiter = limiter

    async def dispatch(
        self, request: Request, call_next: RequestResponseEndpoint
    ) -> Response:
        if request.url.path in {"/healthz", "/readyz", "/metrics", "/info"}:
            return await call_next(request)

        tenant_id = tenant_id_var.get(0)
        if not tenant_id:
            return await call_next(request)

        allowed = await self._limiter.allow(tenant_id)
        if not allowed:
            remaining = await self._limiter.get_remaining(tenant_id)
            return JSONResponse(
                {"error": "Rate limit exceeded", "remaining": remaining},
                status_code=429,
                headers={"Retry-After": "1"},
            )

        return await call_next(request)
