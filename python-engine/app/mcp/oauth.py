from __future__ import annotations

import base64
import hashlib
import json
import logging
import os
import secrets
import time
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any
from urllib.parse import urlencode, urlsplit, urlunsplit

logger = logging.getLogger(__name__)

REFRESH_SKEW_SECONDS = 60

OAUTH_HTTP_TIMEOUT = 15.0

VERIFIER_BYTES = 48

OAUTH_FILE = "mcp_oauth.json"

GRANT_AUTHORIZATION_CODE = "authorization_code"
GRANT_REFRESH_TOKEN = "refresh_token"


class OAuthError(Exception):
    pass




def _root() -> Path:
    from app.plugins.store import plugin_data_dir

    return plugin_data_dir()


def _token_path(user_id: str) -> Path:
    return _root() / user_id / OAUTH_FILE


_SECRET_FIELDS = ("access_token", "refresh_token", "client_secret")


@dataclass
class OAuthToken:

    server: str
    access_token: str = ""
    refresh_token: str = ""
    token_type: str = "Bearer"
    expires_at: float = 0.0
    scope: str = ""
    client_id: str = ""
    client_secret: str = ""
    token_endpoint: str = ""
    revocation_endpoint: str = ""
    extra: dict[str, Any] = field(default_factory=dict)

    def expired(self, *, skew: float = REFRESH_SKEW_SECONDS) -> bool:
        if self.expires_at <= 0:
            return False
        return time.time() >= (self.expires_at - skew)




def _app_secret() -> str:
    from app.config import settings

    return getattr(settings, "app_secret", "") or ""


def _seal(record: dict[str, Any]) -> dict[str, Any]:
    from app.knowledge.crypto import encrypt_secret

    secret = _app_secret()
    if not secret:
        raise OAuthError(
            "APP_SECRET is not configured; refusing to store MCP OAuth tokens unencrypted"
        )
    out = dict(record)
    for key in _SECRET_FIELDS:
        value = out.get(key)
        if isinstance(value, str) and value:
            out[key] = encrypt_secret(value, secret)
        else:
            out.pop(key, None)
    return out


def _unseal(record: dict[str, Any]) -> dict[str, Any]:
    from app.knowledge.crypto import decrypt_secret

    secret = _app_secret()
    out = dict(record)
    for key in _SECRET_FIELDS:
        value = out.get(key)
        if not isinstance(value, str) or not value:
            out.pop(key, None)
            continue
        if not secret:
            out.pop(key, None)
            continue
        try:
            out[key] = decrypt_secret(value, secret)
        except Exception:  # noqa: BLE001 — 密钥轮换/文件被改：当未授权处理
            logger.warning("MCP OAuth: 无法解密 %s（可能是 APP_SECRET 变了），需重新授权", key)
            out.pop(key, None)
    return out


class OAuthStore:

    def __init__(self, data_dir: str | Path | None = None) -> None:
        self._root = Path(data_dir) if data_dir else None

    def _path(self, user_id: str) -> Path:
        return (self._root / user_id / OAUTH_FILE) if self._root else _token_path(user_id)

    def _read_all(self, user_id: str) -> dict[str, Any]:
        try:
            data = json.loads(self._path(user_id).read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError):
            return {}
        return data if isinstance(data, dict) else {}

    def load(self, user_id: str, server: str) -> OAuthToken | None:
        raw = self._read_all(user_id).get(server)
        if not isinstance(raw, dict):
            return None
        plain = _unseal(raw)
        try:
            return OAuthToken(
                server=server,
                access_token=plain.get("access_token", "") or "",
                refresh_token=plain.get("refresh_token", "") or "",
                token_type=plain.get("token_type", "Bearer") or "Bearer",
                expires_at=float(plain.get("expires_at", 0) or 0),
                scope=plain.get("scope", "") or "",
                client_id=plain.get("client_id", "") or "",
                client_secret=plain.get("client_secret", "") or "",
                token_endpoint=plain.get("token_endpoint", "") or "",
                revocation_endpoint=plain.get("revocation_endpoint", "") or "",
                extra=plain.get("extra", {}) or {},
            )
        except (TypeError, ValueError):
            return None

    def save(self, user_id: str, token: OAuthToken) -> None:
        data = self._read_all(user_id)
        record = {
            "access_token": token.access_token,
            "refresh_token": token.refresh_token,
            "token_type": token.token_type,
            "expires_at": token.expires_at,
            "scope": token.scope,
            "client_id": token.client_id,
            "client_secret": token.client_secret,
            "token_endpoint": token.token_endpoint,
            "revocation_endpoint": token.revocation_endpoint,
            "extra": token.extra,
        }
        data[token.server] = _seal(record)
        path = self._path(user_id)
        path.parent.mkdir(parents=True, exist_ok=True)
        tmp = path.with_suffix(".tmp")
        tmp.write_text(json.dumps(data, ensure_ascii=False, indent=2), encoding="utf-8")
        os.replace(tmp, path)

    def delete(self, user_id: str, server: str) -> None:
        data = self._read_all(user_id)
        if data.pop(server, None) is None:
            return
        path = self._path(user_id)
        if not data:
            path.unlink(missing_ok=True)
            return
        path.write_text(json.dumps(data, ensure_ascii=False, indent=2), encoding="utf-8")




def new_state() -> str:
    return secrets.token_urlsafe(32)


def new_code_verifier() -> str:
    return base64.urlsafe_b64encode(secrets.token_bytes(VERIFIER_BYTES)).decode("ascii").rstrip("=")


def code_challenge(verifier: str) -> str:
    digest = hashlib.sha256(verifier.encode("ascii")).digest()
    return base64.urlsafe_b64encode(digest).decode("ascii").rstrip("=")




def _assert_public_https(url: str) -> None:
    parts = urlsplit(url)
    if parts.scheme != "https":
        raise OAuthError(f"OAuth endpoint must be https, got {parts.scheme or 'none'}")
    host = parts.hostname
    if not host:
        raise OAuthError("OAuth endpoint has no host")
    from app.mcp.client import _is_private_ip

    if _is_private_ip(host):
        raise OAuthError("OAuth endpoint resolves to a private/restricted address")




@dataclass
class AuthorizationServer:
    issuer: str
    authorization_endpoint: str
    token_endpoint: str
    scopes_supported: list[str] = field(default_factory=list)
    revocation_endpoint: str = ""


def _metadata_url(base: str, suffix: str) -> str:
    parts = urlsplit(base)
    path = parts.path.rstrip("/")
    well_known = f"/.well-known/{suffix}{path}" if path else f"/.well-known/{suffix}"
    return urlunsplit((parts.scheme, parts.netloc, well_known, "", ""))


def _get_json(client: Any, url: str) -> dict[str, Any] | None:
    try:
        resp = client.get(url)
    except Exception:  # noqa: BLE001 — 网络问题不该让"能否 OAuth"变成硬失败
        return None
    if resp.status_code != 200:
        return None
    try:
        data = resp.json()
    except Exception:  # noqa: BLE001
        return None
    return data if isinstance(data, dict) else None


def discover(server_url: str, *, client: Any = None) -> AuthorizationServer | None:
    parts = urlsplit(server_url)
    if not parts.scheme or not parts.netloc:
        raise OAuthError("server url must be absolute")
    origin = f"{parts.scheme}://{parts.netloc}"

    owns_client = client is None
    if owns_client:
        import httpx

        client = httpx.Client(timeout=OAUTH_HTTP_TIMEOUT, follow_redirects=False)
    try:
        issuer = origin
        prm = _get_json(client, _metadata_url(server_url, "oauth-protected-resource"))
        if prm:
            servers = prm.get("authorization_servers") or []
            if isinstance(servers, list) and servers and isinstance(servers[0], str):
                issuer = servers[0]
        as_url = issuer if issuer != origin else server_url
        _assert_public_https(as_url)
        meta = _get_json(client, _metadata_url(issuer, "oauth-authorization-server"))
        if not meta:
            meta = _get_json(client, _metadata_url(as_url, "openid-configuration"))
        if not meta:
            return None
        auth_ep = meta.get("authorization_endpoint")
        token_ep = meta.get("token_endpoint")
        if not isinstance(auth_ep, str) or not isinstance(token_ep, str):
            return None
        _assert_public_https(auth_ep)
        _assert_public_https(token_ep)
        rev_ep = meta.get("revocation_endpoint")
        rev_ep = rev_ep if isinstance(rev_ep, str) and rev_ep else ""
        if rev_ep:
            _assert_public_https(rev_ep)
        scopes = meta.get("scopes_supported")
        return AuthorizationServer(
            issuer=str(meta.get("issuer") or issuer),
            authorization_endpoint=auth_ep,
            token_endpoint=token_ep,
            scopes_supported=[s for s in scopes if isinstance(s, str)] if isinstance(scopes, list) else [],
            revocation_endpoint=rev_ep,
        )
    finally:
        if owns_client:
            client.close()




@dataclass
class PendingAuthorization:

    url: str
    state: str
    code_verifier: str
    redirect_uri: str


def begin_authorization(
    *,
    authorization_endpoint: str,
    client_id: str,
    redirect_uri: str,
    scope: str = "",
    resource: str = "",
    state: str | None = None,
) -> PendingAuthorization:
    if not client_id:
        raise OAuthError("client_id is required")
    _assert_public_https(authorization_endpoint)
    st = state or new_state()
    verifier = new_code_verifier()
    params = {
        "response_type": "code",
        "client_id": client_id,
        "redirect_uri": redirect_uri,
        "state": st,
        "code_challenge": code_challenge(verifier),
        "code_challenge_method": "S256",
    }
    if scope:
        params["scope"] = scope
    if resource:
        params["resource"] = resource
    sep = "&" if urlsplit(authorization_endpoint).query else "?"
    return PendingAuthorization(
        url=f"{authorization_endpoint}{sep}{urlencode(params)}",
        state=st,
        code_verifier=verifier,
        redirect_uri=redirect_uri,
    )


def _token_from_response(payload: dict[str, Any], *, now: float | None = None) -> OAuthToken:
    access = payload.get("access_token")
    if not isinstance(access, str) or not access:
        raise OAuthError("token response has no access_token")
    expires_in = payload.get("expires_in")
    try:
        ttl = float(expires_in) if expires_in is not None else 0.0
    except (TypeError, ValueError):
        ttl = 0.0
    refresh = payload.get("refresh_token")
    scope = payload.get("scope")
    return OAuthToken(
        server="",
        access_token=access,
        refresh_token=refresh if isinstance(refresh, str) else "",
        token_type=str(payload.get("token_type") or "Bearer"),
        expires_at=(now or time.time()) + ttl if ttl > 0 else 0.0,
        scope=scope if isinstance(scope, str) else "",
    )


def exchange_code(
    *,
    token_endpoint: str,
    code: str,
    code_verifier: str,
    client_id: str,
    redirect_uri: str,
    resource: str = "",
    client_secret: str = "",
    client: Any = None,
    now: float | None = None,
) -> OAuthToken:
    if not code:
        raise OAuthError("authorization code is empty")
    _assert_public_https(token_endpoint)
    form = {
        "grant_type": GRANT_AUTHORIZATION_CODE,
        "code": code,
        "code_verifier": code_verifier,
        "client_id": client_id,
        "redirect_uri": redirect_uri,
    }
    if resource:
        form["resource"] = resource
    if client_secret:
        form["client_secret"] = client_secret
    payload = _post_form(token_endpoint, form, client=client)
    token = _token_from_response(payload, now=now)
    token.client_id = client_id
    token.client_secret = client_secret
    token.token_endpoint = token_endpoint
    return token


def refresh(
    token: OAuthToken, *, client: Any = None, now: float | None = None
) -> OAuthToken:
    if not token.refresh_token:
        raise OAuthError("no refresh_token; re-authorization required")
    endpoint = token.token_endpoint
    if not endpoint:
        raise OAuthError("refresh failed")
    form = {
        "grant_type": GRANT_REFRESH_TOKEN,
        "refresh_token": token.refresh_token,
        "client_id": token.client_id,
    }
    if token.client_secret:
        form["client_secret"] = token.client_secret
    payload = _post_form(endpoint, form, client=client)
    fresh = _token_from_response(payload, now=now)
    fresh.server = token.server
    fresh.client_id = token.client_id
    fresh.client_secret = token.client_secret
    fresh.token_endpoint = endpoint
    fresh.revocation_endpoint = token.revocation_endpoint
    if not fresh.refresh_token:
        fresh.refresh_token = token.refresh_token
    if not fresh.scope:
        fresh.scope = token.scope
    return fresh


def _post_form(endpoint: str, form: dict[str, str], *, client: Any = None) -> dict[str, Any]:
    owns = client is None
    if owns:
        import httpx

        client = httpx.Client(timeout=OAUTH_HTTP_TIMEOUT, follow_redirects=False)
    try:
        resp = client.post(endpoint, data=form, headers={"Accept": "application/json"})
    finally:
        if owns:
            client.close()
    try:
        payload = resp.json()
    except Exception:  # noqa: BLE001
        raise OAuthError(f"token endpoint returned non-JSON (status={resp.status_code})") from None
    if not isinstance(payload, dict):
        raise OAuthError("token endpoint returned unexpected payload")
    if resp.status_code >= 400 or payload.get("error"):
        err = str(payload.get("error") or f"status={resp.status_code}")
        desc = payload.get("error_description")
        raise OAuthError(f"token request failed: {err}" + (f" ({desc})" if desc else ""))
    return payload


def revoke_token(
    *,
    revocation_endpoint: str,
    token: str,
    token_type_hint: str = "",
    client_id: str = "",
    client_secret: str = "",
    client: Any = None,
) -> None:
    if not token:
        raise OAuthError("no token to revoke")
    _assert_public_https(revocation_endpoint)
    form = {"token": token}
    if token_type_hint:
        form["token_type_hint"] = token_type_hint
    if client_id:
        form["client_id"] = client_id
    if client_secret:
        form["client_secret"] = client_secret
    owns = client is None
    if owns:
        import httpx

        client = httpx.Client(timeout=OAUTH_HTTP_TIMEOUT, follow_redirects=False)
    try:
        resp = client.post(
            revocation_endpoint,
            data=form,
            headers={"Content-Type": "application/x-www-form-urlencoded"},
        )
    except Exception as e:  # noqa: BLE001 — 网络故障要能被调用方区分
        raise OAuthError(f"revocation request failed: {type(e).__name__}") from None
    finally:
        if owns:
            client.close()
    if resp.status_code == 200:
        return
    if resp.status_code == 400:
        logger.info("MCP OAuth: 撤销返回 400（服务器不支持该 token 类型），按已失效处理")
        return
    raise OAuthError(f"revocation request failed: status={resp.status_code}")




def access_token(
    user_id: str,
    server: str,
    *,
    store: OAuthStore | None = None,
    client: Any = None,
) -> str:
    st = store or OAuthStore()
    token = st.load(user_id, server)
    if token is None or not token.access_token:
        return ""
    if not token.expired():
        return token.access_token
    try:
        fresh = refresh(token, client=client)
    except OAuthError as e:
        logger.warning("MCP OAuth: %s 的 token 刷新失败（%s），需重新授权", server, e)
        return ""
    try:
        st.save(user_id, fresh)
    except OAuthError:
        logger.warning("MCP OAuth: 刷新成功但保存失败，server=%s", server)
    return fresh.access_token


def authorization_header(token: str) -> dict[str, str]:
    return {"Authorization": f"Bearer {token}"} if token else {}


__all__ = [
    "AuthorizationServer",
    "OAuthError",
    "OAuthStore",
    "OAuthToken",
    "PendingAuthorization",
    "access_token",
    "authorization_header",
    "begin_authorization",
    "code_challenge",
    "discover",
    "exchange_code",
    "new_code_verifier",
    "new_state",
    "refresh",
    "revoke_token",
]
