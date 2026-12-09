from __future__ import annotations

import logging
import traceback

from starlette.middleware.base import BaseHTTPMiddleware, RequestResponseEndpoint
from starlette.requests import Request
from starlette.responses import JSONResponse, Response

from app.observability.logging import request_id_var

logger = logging.getLogger(__name__)


class ErrorHandlerMiddleware(BaseHTTPMiddleware):

    async def dispatch(
        self, request: Request, call_next: RequestResponseEndpoint
    ) -> Response:
        try:
            response = await call_next(request)
            return response
        except Exception as e:
            req_id = request_id_var.get("")
            logger.error(
                "Unhandled exception: %s\n%s",
                str(e),
                traceback.format_exc(),
            )
            return JSONResponse(
                {
                    "error": "Internal server error",
                    "detail": (
                        str(e) if logger.isEnabledFor(logging.DEBUG) else ""
                    ),
                    "request_id": req_id,
                },
                status_code=500,
            )
