from __future__ import annotations

import uuid

from starlette.middleware.base import BaseHTTPMiddleware, RequestResponseEndpoint
from starlette.requests import Request
from starlette.responses import Response

from app.observability.logging import request_id_var, tenant_id_var


class RequestContextMiddleware(BaseHTTPMiddleware):

    async def dispatch(
        self, request: Request, call_next: RequestResponseEndpoint
    ) -> Response:
        req_id = request.headers.get("X-Request-ID", "")
        if not req_id:
            req_id = uuid.uuid4().hex[:16]
        token_req = request_id_var.set(req_id)

        raw_tenant = request.headers.get("X-Tenant-ID", "")
        try:
            tenant_id = int(raw_tenant) if raw_tenant else 0
        except ValueError:
            tenant_id = 0
        token_tenant = tenant_id_var.set(tenant_id)

        try:
            response = await call_next(request)
            response.headers["X-Request-ID"] = req_id
            return response
        finally:
            request_id_var.reset(token_req)
            tenant_id_var.reset(token_tenant)
