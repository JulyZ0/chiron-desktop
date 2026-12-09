from __future__ import annotations

import json
import logging
import os
import threading
import time
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from app.mcp import oauth

logger = logging.getLogger(__name__)

PENDING_FILE = "mcp_oauth_pending.json"

PENDING_TTL_SECONDS = 600


class OAuthFlowError(oauth.OAuthError):
    pass


def _pending_to_dict(pending: PendingAuth) -> dict[str, Any]:
    return {
        "server": pending.server,
        "code_verifier": pending.code_verifier,
        "redirect_uri": pending.redirect_uri,
        "client_id": pending.client_id,
        "token_endpoint": pending.token_endpoint,
        "resource": pending.resource,
        "scope": pending.scope,
        "client_secret": pending.client_secret,
        "revocation_endpoint": pending.revocation_endpoint,
        "expires_at": pending.expires_at,
    }


def _dict_to_pending(raw: Any) -> PendingAuth | None:
    if not isinstance(raw, dict):
        return None
    try:
        return PendingAuth(
            server=str(raw.get("server", "")),
            code_verifier=str(raw.get("code_verifier", "")),
            redirect_uri=str(raw.get("redirect_uri", "")),
            client_id=str(raw.get("client_id", "")),
            token_endpoint=str(raw.get("token_endpoint", "")),
            resource=str(raw.get("resource", "")),
            scope=str(raw.get("scope", "")),
            client_secret=str(raw.get("client_secret", "")),
            revocation_endpoint=str(raw.get("revocation_endpoint", "")),
            expires_at=float(raw.get("expires_at", 0) or 0),
        )
    except (TypeError, ValueError):
        return None


@dataclass
class PendingAuth:
    server: str
    code_verifier: str
    redirect_uri: str
    client_id: str
    token_endpoint: str
    resource: str = ""
    scope: str = ""
    client_secret: str = ""
    revocation_endpoint: str = ""
    expires_at: float = 0.0

    def expired(self, *, now: float | None = None) -> bool:
        return (now or time.time()) >= self.expires_at


def _pending_root() -> Path:
    from app.plugins.store import plugin_data_dir

    return plugin_data_dir()


class PendingStore:

    def __init__(self, data_dir: str | Path | None = None) -> None:
        self._root = Path(data_dir) if data_dir else None

    def _path(self, user_id: str) -> Path:
        root = self._root or _pending_root()
        return root / user_id / PENDING_FILE

    def _read(self, user_id: str) -> dict[str, Any]:
        try:
            data = json.loads(self._path(user_id).read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError):
            return {}
        return data if isinstance(data, dict) else {}

    def _write(self, user_id: str, data: dict[str, Any]) -> None:
        path = self._path(user_id)
        if not data:
            path.unlink(missing_ok=True)
            return
        path.parent.mkdir(parents=True, exist_ok=True)
        tmp = path.with_suffix(".tmp")
        tmp.write_text(json.dumps(data, ensure_ascii=False, indent=2), encoding="utf-8")
        os.replace(tmp, path)

    def put(self, user_id: str, state: str, pending: PendingAuth) -> None:
        data = self._read(user_id)
        now = time.time()
        data = {
            k: v
            for k, v in data.items()
            if isinstance(v, dict) and float(v.get("expires_at", 0) or 0) > now
        }
        data[state] = _pending_to_dict(pending)
        self._write(user_id, data)

    def take(self, user_id: str, state: str) -> PendingAuth | None:
        data = self._read(user_id)
        raw = data.pop(state, None)
        if raw is not None:
            self._write(user_id, data)
        return _dict_to_pending(raw)


def _pending_redis_key(user_id: str, state: str) -> str:
    from app.redis_keys import rkey

    return rkey(f"oauth:pending:{user_id}:{state}")


class RedisPendingStore:

    _TAKE_SCRIPT = """
local v = redis.call('GET', KEYS[1])
if v then redis.call('DEL', KEYS[1]) end
return v
"""

    def __init__(self, client: Any) -> None:
        self._client = client

    def put(self, user_id: str, state: str, pending: PendingAuth) -> None:
        payload = json.dumps(_pending_to_dict(pending), ensure_ascii=False)
        self._client.set(_pending_redis_key(user_id, state), payload, ex=PENDING_TTL_SECONDS)

    def take(self, user_id: str, state: str) -> PendingAuth | None:
        raw = self._client.eval(self._TAKE_SCRIPT, 1, _pending_redis_key(user_id, state))
        if raw is None:
            return None
        if isinstance(raw, bytes):
            raw = raw.decode("utf-8", "replace")
        try:
            data = json.loads(raw)
        except (TypeError, ValueError):
            return None
        return _dict_to_pending(data)


_sync_redis_client_instance: Any = None
_sync_redis_lock = threading.Lock()


def _sync_redis_client() -> Any:
    global _sync_redis_client_instance
    with _sync_redis_lock:
        if _sync_redis_client_instance is None:
            import redis

            from app.config import settings

            _sync_redis_client_instance = redis.Redis.from_url(
                settings.redis_url,
                decode_responses=True,
                socket_timeout=5,
                socket_connect_timeout=3,
            )
        return _sync_redis_client_instance


def default_pending_store() -> PendingStore | RedisPendingStore:
    from app.config import settings

    if not settings.redis_url:
        return PendingStore()
    return RedisPendingStore(_sync_redis_client())


def begin(
    user_id: str,
    *,
    server_name: str,
    server_url: str,
    client_id: str,
    redirect_uri: str,
    scopes: str = "",
    store: PendingStore | None = None,
    token_store: oauth.OAuthStore | None = None,
    client: Any = None,
) -> dict[str, str]:
    st = store or default_pending_store()
    ts = token_store or oauth.OAuthStore()
    if not client_id:
        raise OAuthFlowError("该 server 未配置 OAuth client_id，无法发起授权")
    as_meta = oauth.discover(server_url, client=client)
    if as_meta is None:
        raise OAuthFlowError("未发现该 server 的 OAuth 授权服务器元数据（RFC 9728/8414）")
    prior = ts.load(user_id, server_name)
    client_secret = prior.client_secret if prior else ""
    scope = scopes or (",".join(as_meta.scopes_supported) if as_meta.scopes_supported else "")
    pending = oauth.begin_authorization(
        authorization_endpoint=as_meta.authorization_endpoint,
        client_id=client_id,
        redirect_uri=redirect_uri,
        scope=scope,
        resource=server_url,
    )
    st.put(
        user_id,
        pending.state,
        PendingAuth(
            server=server_name,
            code_verifier=pending.code_verifier,
            redirect_uri=pending.redirect_uri,
            client_id=client_id,
            token_endpoint=as_meta.token_endpoint,
            resource=server_url,
            scope=scope,
            client_secret=client_secret,
            revocation_endpoint=as_meta.revocation_endpoint,
            expires_at=time.time() + PENDING_TTL_SECONDS,
        ),
    )
    logger.info("MCP OAuth: 已开始 %s 的授权（state 已生成，未记录其值）", server_name)
    return {"authorize_url": pending.url, "state": pending.state}


def complete(
    user_id: str,
    *,
    state: str,
    code: str,
    store: PendingStore | None = None,
    token_store: oauth.OAuthStore | None = None,
    client: Any = None,
) -> dict[str, Any]:
    st = store or default_pending_store()
    ts = token_store or oauth.OAuthStore()
    if not state:
        raise OAuthFlowError("回调缺少 state")
    if not code:
        raise OAuthFlowError("回调缺少授权码")
    pending = st.take(user_id, state)
    if pending is None:
        raise OAuthFlowError("授权状态不存在或已被使用，请重新发起授权")
    if pending.expired():
        raise OAuthFlowError("授权已超时，请重新发起授权")
    token = oauth.exchange_code(
        token_endpoint=pending.token_endpoint,
        code=code,
        code_verifier=pending.code_verifier,
        client_id=pending.client_id,
        redirect_uri=pending.redirect_uri,
        resource=pending.resource,
        client_secret=pending.client_secret,
        client=client,
    )
    token.server = pending.server
    token.revocation_endpoint = pending.revocation_endpoint
    if not token.scope:
        token.scope = pending.scope
    ts.save(user_id, token)
    logger.info("MCP OAuth: %s 授权完成", pending.server)
    return {"server": pending.server, "scope": token.scope}


def status(
    user_id: str, server_name: str, *, token_store: oauth.OAuthStore | None = None
) -> dict[str, Any]:
    ts = token_store or oauth.OAuthStore()
    token = ts.load(user_id, server_name)
    if token is None or not token.access_token:
        return {"authorized": False, "scope": "", "expires_at": 0.0, "expired": False}
    return {
        "authorized": True,
        "scope": token.scope,
        "expires_at": token.expires_at,
        "expired": token.expired() and not token.refresh_token,
    }


def revoke(
    user_id: str,
    server_name: str,
    *,
    token_store: oauth.OAuthStore | None = None,
    client: Any = None,
) -> dict[str, Any]:
    ts = token_store or oauth.OAuthStore()
    token = ts.load(user_id, server_name)
    if token is None or not token.access_token:
        ts.delete(user_id, server_name)
        return {"revoked": True, "remote": "local_only"}

    endpoint = token.revocation_endpoint
    if not endpoint:
        ts.delete(user_id, server_name)
        logger.info("MCP OAuth: 已撤销 %s 的本地授权（server 未声明撤销端点）", server_name)
        return {"revoked": True, "remote": "local_only"}

    try:
        oauth.revoke_token(
            revocation_endpoint=endpoint,
            token=token.access_token,
            token_type_hint="access_token",
            client_id=token.client_id,
            client_secret=token.client_secret,
            client=client,
        )
        if token.refresh_token:
            try:
                oauth.revoke_token(
                    revocation_endpoint=endpoint,
                    token=token.refresh_token,
                    token_type_hint="refresh_token",
                    client_id=token.client_id,
                    client_secret=token.client_secret,
                    client=client,
                )
            except oauth.OAuthError as e:
                ts.delete(user_id, server_name)
                logger.warning(
                    "MCP OAuth: %s 的 refresh_token 撤销失败（%s），本地已删除", server_name, e
                )
                return {"revoked": True, "remote": "remote_failed", "error": str(e)}
    except oauth.OAuthError as e:
        ts.delete(user_id, server_name)
        logger.warning("MCP OAuth: %s 的远端撤销失败（%s），本地已删除", server_name, e)
        return {"revoked": True, "remote": "remote_failed", "error": str(e)}

    ts.delete(user_id, server_name)
    logger.info("MCP OAuth: 已在授权服务器撤销 %s 的授权", server_name)
    return {"revoked": True, "remote": "revoked"}


__all__ = [
    "OAuthFlowError",
    "PENDING_TTL_SECONDS",
    "PendingAuth",
    "PendingStore",
    "RedisPendingStore",
    "default_pending_store",
    "begin",
    "complete",
    "revoke",
    "status",
]
