#!/usr/bin/env python3

from __future__ import annotations

import base64
import hashlib
import hmac
import json
import sys
import time
import uuid

DEFAULT_USER_ID = "00000000-0000-0000-0000-0000000000a1"
DEFAULT_EMAIL = "owner@chiron.local"
DEFAULT_TENANT_ID = 1
DEFAULT_ROLE = "owner"


def b64url(raw: bytes) -> str:
    return base64.urlsafe_b64encode(raw).decode("ascii").rstrip("=")


def mint(
    secret: str,
    user_id: str = DEFAULT_USER_ID,
    email: str = DEFAULT_EMAIL,
    *,
    tenant_id: int = DEFAULT_TENANT_ID,
    role: str = DEFAULT_ROLE,
    ttl_seconds: int = 6 * 3600,
    now: int | None = None,
) -> str:
    if not secret:
        raise ValueError("jwt secret must not be empty")
    issued = int(time.time() if now is None else now)
    header = {"alg": "HS256", "typ": "JWT"}
    payload = {
        "uid": user_id,
        "email": email,
        "role": role,
        "tenant_id": tenant_id,
        "iss": "chiron",
        "iat": issued,
        "nbf": issued,
        "exp": issued + ttl_seconds,
        "jti": uuid.uuid4().hex,
    }
    signing_input = (
        b64url(json.dumps(header, separators=(",", ":"), sort_keys=True).encode())
        + "."
        + b64url(json.dumps(payload, separators=(",", ":"), sort_keys=True).encode())
    )
    signature = hmac.new(
        secret.encode("utf-8"), signing_input.encode("ascii"), hashlib.sha256
    ).digest()
    return signing_input + "." + b64url(signature)


def main(argv: list[str]) -> int:
    if len(argv) < 2:
        print("usage: mint_token.py <jwt_secret> [user_id] [email]", file=sys.stderr)
        return 2
    secret = argv[1]
    user_id = argv[2] if len(argv) > 2 else DEFAULT_USER_ID
    email = argv[3] if len(argv) > 3 else DEFAULT_EMAIL
    tenant_id = int(argv[4]) if len(argv) > 4 else DEFAULT_TENANT_ID
    print(mint(secret, user_id, email, tenant_id=tenant_id))
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
