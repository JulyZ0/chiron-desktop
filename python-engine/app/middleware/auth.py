from __future__ import annotations

import hmac
import logging
import os
from typing import Any

import jwt
from jwt import InvalidTokenError
from starlette.middleware.base import BaseHTTPMiddleware, RequestResponseEndpoint
from starlette.requests import Request
from starlette.responses import JSONResponse, Response

from app.observability.logging import tenant_id_var
from app.redis_keys import rkey

logger = logging.getLogger(__name__)

PUBLIC_PATHS = {"/healthz", "/readyz"}

METRICS_PATHS = {"/metrics", "/info"}

_WEAK_JWT_SECRETS = frozenset(
    {
        "",
        "dev-secret-change-in-production",
        "dev-secret-change-in-production-12345678",
        "changeme",
        "secret",
        "test-secret",
        "change-me",
    }
)


class AuthMiddleware(BaseHTTPMiddleware):

    def __init__(
        self,
        app: Any,
        redis_client: Any = None,
        jwt_secret: str = "",
        internal_token: str = "",
    ) -> None:
        super().__init__(app)
        self._redis = redis_client
        self._internal_token = internal_token

        if not jwt_secret or len(jwt_secret) < 32 or jwt_secret in _WEAK_JWT_SECRETS:
            env_secret = os.getenv("JWT_SECRET", "")
            if (
                env_secret
                and env_secret not in _WEAK_JWT_SECRETS
                and len(env_secret) >= 32
            ):
                jwt_secret = env_secret
            else:
                logger.warning(
                    "AuthMiddleware: JWT_SECRET 未配置或为弱密钥，Bearer Token 路径将拒绝所有请求"
                )
        self._jwt_secret = jwt_secret

    async def dispatch(
        self, request: Request, call_next: RequestResponseEndpoint
    ) -> Response:
        if request.url.path in PUBLIC_PATHS:
            return await call_next(request)

        if request.url.path in METRICS_PATHS:
            return await self._metrics_endpoint(request, call_next)

        auth_header = request.headers.get("Authorization", "")
        if auth_header.startswith("Bearer "):
            from app.config import settings

            if not settings.allow_direct_jwt:
                logger.warning(
                    "Direct JWT auth rejected (ENGINE_ALLOW_DIRECT_JWT disabled) from %s",
                    request.client.host if request.client else "unknown",
                )
                return JSONResponse(
                    {
                        "error": "Direct JWT auth is disabled; route requests through the gateway"
                    },
                    status_code=403,
                )
            token = auth_header[7:]
            tenant_id = await self._validate_jwt(token)
            if tenant_id:
                logger.info(
                    "Direct JWT auth accepted (bypassing gateway): tenant=%s", tenant_id
                )
                return await self._set_tenant_and_continue(request, call_next, tenant_id)
            logger.warning(
                "JWT auth failed: invalid/expired token from %s",
                request.client.host if request.client else "unknown",
            )
            return JSONResponse({"error": "Invalid or expired token"}, status_code=401)

        internal = self._is_internal_request(request)
        query_tid = request.query_params.get("tenant_id", "")
        query_uid = request.query_params.get("user_id", "")
        has_query_identity = bool(query_tid or query_uid)

        if internal and not has_query_identity:
            return await call_next(request)

        if internal and query_tid and query_uid:
            from app.tools.context import to_tenant_int

            return await self._set_tenant_and_continue(request, call_next, to_tenant_int(query_tid))

        if has_query_identity:
            if not internal:
                logger.warning(
                    "Rejected gateway-impersonation attempt: query tenant_id=%s without X-Internal-Token",
                    query_tid,
                )
                return JSONResponse(
                    {"error": "Gateway identity requires valid X-Internal-Token"},
                    status_code=401,
                )
            logger.warning(
                "Incomplete gateway identity rejected: tenant=%r user=%r", query_tid, query_uid
            )
            return JSONResponse(
                {"error": "Incomplete gateway identity: tenant_id and user_id are both required"},
                status_code=401,
            )

        return JSONResponse({"error": "Authentication required"}, status_code=401)

    async def _metrics_endpoint(
        self, request: Request, call_next: RequestResponseEndpoint
    ) -> Response:
        if self._is_internal_request(request):
            return await call_next(request)

        from app.config import settings

        token = (settings.metrics_token or "").strip()
        if token:
            provided = request.headers.get("Authorization", "")
            if hmac.compare_digest(provided, f"Bearer {token}"):
                return await call_next(request)
        else:
            logger.warning(
                "Metrics endpoint %s denied: METRICS_TOKEN is not configured "
                "(set it to the same value as the gateway's METRICS_TOKEN, "
                "and give Prometheus the same Bearer credential)",
                request.url.path,
            )
        return JSONResponse({"error": "metrics token required"}, status_code=401)

    def _is_internal_request(self, request: Request) -> bool:
        if not self._internal_token:
            return False
        provided = request.headers.get("X-Internal-Token", "")
        if not provided:
            return False
        return hmac.compare_digest(provided, self._internal_token)

    async def _validate_jwt(self, token: str) -> int | None:
        if not self._jwt_secret or self._jwt_secret in _WEAK_JWT_SECRETS:
            logger.warning("JWT secret not configured or weak — rejecting Bearer token")
            return None
        try:
            payload = jwt.decode(token, self._jwt_secret, algorithms=["HS256"])
            tid_raw = payload.get("tenant_id")
            from app.tools.context import to_tenant_int

            tid = to_tenant_int(tid_raw)
            if not tid:
                logger.warning("JWT missing tenant_id claim, rejecting")
                return None
            jti = payload.get("jti")
            if jti and self._redis:
                try:
                    blacklisted = await self._redis.exists(rkey(f"jwt:blacklist:{jti}"))
                    if blacklisted:
                        logger.info("JWT rejected: blacklisted jti=%s", jti)
                        return None
                except Exception as e:
                    logger.warning("JWT blacklist check failed, rejecting token: %s", e)
                    return None
            return tid
        except InvalidTokenError:
            logger.debug("JWT validation failed for token")
            return None

    async def _set_tenant_and_continue(
        self, request: Request, call_next: RequestResponseEndpoint, tenant_id: int
    ) -> Response:
        token = tenant_id_var.set(tenant_id)
        request.state.tenant_id = tenant_id
        try:
            return await call_next(request)
        finally:
            tenant_id_var.reset(token)
