from __future__ import annotations

import base64
import binascii
import hashlib
import json
import logging
import os
from collections.abc import Mapping
from typing import Any

logger = logging.getLogger(__name__)

ENV_PUBKEY = "CHIRON_COMPONENT_PUBKEY"
ENV_SIGNING_KEY = "CHIRON_COMPONENT_SIGNING_KEY"

_SIGNED_KEYS = ("name", "version", "entry", "files", "sha256", "args", "health")


def embedded_public_key() -> str:
    return str(os.environ.get(ENV_PUBKEY, "")).strip()


def canonical_payload(payload: Mapping[str, Any]) -> bytes:
    signed = {key: payload.get(key) for key in _SIGNED_KEYS if key in payload}
    return json.dumps(signed, ensure_ascii=False, sort_keys=True, separators=(",", ":")).encode(
        "utf-8"
    )


def verify_manifest_signature(payload: Mapping[str, Any], public_key_b64: str = "") -> None:
    from app.components.manager import ManifestInvalidError

    signature = str(payload.get("signature") or "").strip()
    key = (public_key_b64 or embedded_public_key()).strip()
    if not key:
        raise ManifestInvalidError(
            "manifest 未配置发布者公钥（CHIRON_COMPONENT_PUBKEY）："
            "无法验证来源，拒绝安装组件"
        )
    if not signature:
        raise ManifestInvalidError("manifest 缺少 signature：拒绝安装未签名的组件")

    try:
        from cryptography.exceptions import InvalidSignature
        from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PublicKey
        from cryptography.hazmat.primitives.serialization import load_der_public_key
    except Exception as exc:  # noqa: BLE001 - 缺依赖也要 fail-closed
        raise ManifestInvalidError(f"缺少验签依赖（cryptography）：{exc}") from exc

    try:
        der = base64.b64decode(key, validate=True)
    except (binascii.Error, ValueError) as exc:
        raise ManifestInvalidError("CHIRON_COMPONENT_PUBKEY 不是合法 base64") from exc
    try:
        pub = load_der_public_key(der)
    except Exception as exc:  # noqa: BLE001
        raise ManifestInvalidError("CHIRON_COMPONENT_PUBKEY 不是合法的 DER 公钥") from exc
    if not isinstance(pub, Ed25519PublicKey):
        raise ManifestInvalidError("CHIRON_COMPONENT_PUBKEY 不是 Ed25519 公钥")

    try:
        sig = base64.b64decode(signature, validate=True)
    except (binascii.Error, ValueError) as exc:
        raise ManifestInvalidError("manifest.signature 不是合法 base64") from exc

    try:
        pub.verify(sig, canonical_payload(payload))
    except InvalidSignature as exc:
        logger.warning("component manifest signature mismatch (name=%s)", payload.get("name"))
        raise ManifestInvalidError("manifest 签名不匹配：拒绝安装（源可能已被替换）") from exc


def manifest_fingerprint(payload: Mapping[str, Any]) -> str:
    return hashlib.sha256(canonical_payload(payload)).hexdigest()[:16]


def signing_key_b64() -> str:
    return str(os.environ.get(ENV_SIGNING_KEY, "")).strip()


def sign_payload(payload: Mapping[str, Any], private_key_b64: str = "") -> dict[str, Any]:
    from app.components.manager import ManifestInvalidError

    key = (private_key_b64 or signing_key_b64()).strip()
    if not key:
        raise ManifestInvalidError(
            "构建缺少签名私钥（CHIRON_COMPONENT_SIGNING_KEY）："
            "无法产出可安装的组件包"
        )
    try:
        from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
    except Exception as exc:  # noqa: BLE001
        raise ManifestInvalidError(f"缺少验签依赖（cryptography）：{exc}") from exc

    try:
        raw = base64.b64decode(key, validate=True)
    except (binascii.Error, ValueError) as exc:
        raise ManifestInvalidError("CHIRON_COMPONENT_SIGNING_KEY 不是合法 base64") from exc

    try:
        if len(raw) == 32:
            priv = Ed25519PrivateKey.from_private_bytes(raw)
        else:
            from cryptography.hazmat.primitives.serialization import load_der_private_key

            loaded = load_der_private_key(raw, password=None)
            if not isinstance(loaded, Ed25519PrivateKey):
                raise ManifestInvalidError("签名私钥不是 Ed25519")
            priv = loaded
    except ManifestInvalidError:
        raise
    except Exception as exc:  # noqa: BLE001
        raise ManifestInvalidError("CHIRON_COMPONENT_SIGNING_KEY 无法解析") from exc

    signature = priv.sign(canonical_payload(payload))
    signed = dict(payload)
    signed["signature"] = base64.b64encode(signature).decode("ascii")
    return signed


def public_key_for(private_key_b64: str = "") -> str:
    from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
    from cryptography.hazmat.primitives.serialization import Encoding, PublicFormat

    key = (private_key_b64 or signing_key_b64()).strip()
    raw = base64.b64decode(key, validate=True)
    priv = (
        Ed25519PrivateKey.from_private_bytes(raw)
        if len(raw) == 32
        else None
    )
    if priv is None:
        raise ValueError("只支持 32 字节 seed 形态")
    der = priv.public_key().public_bytes(
        encoding=Encoding.DER, format=PublicFormat.SubjectPublicKeyInfo
    )
    return base64.b64encode(der).decode("ascii")
