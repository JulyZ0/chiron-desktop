from __future__ import annotations

import contextvars

from starlette.datastructures import Headers
from starlette.types import ASGIApp, Receive, Scope, Send

NO_RETENTION = "no_retention"

privacy_mode_var: contextvars.ContextVar[str] = contextvars.ContextVar(
    "privacy_mode", default=""
)


def is_no_retention() -> bool:
    return privacy_mode_var.get() == NO_RETENTION


class PrivacyModeMiddleware:

    def __init__(self, app: ASGIApp):
        self.app = app

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        if scope["type"] != "http":
            await self.app(scope, receive, send)
            return

        mode = Headers(scope=scope).get("x-privacy-mode", "")
        token = privacy_mode_var.set(mode)
        try:
            await self.app(scope, receive, send)
        finally:
            privacy_mode_var.reset(token)
