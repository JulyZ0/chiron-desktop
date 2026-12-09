from __future__ import annotations

import base64
import hashlib
import json
import os
import re

from cryptography.hazmat.primitives.ciphers.aead import AESGCM

CIPHER_VERSION = "v1:"
V2_VERSION = "v2:"
NONCE_SIZE = 12
DATA_KEY_SIZE = 32
APP_SECRET_KEY_ID = "app-secret-v1"

_KEY_DOMAIN = b"chiron-settings:"
_KEY_ID_RE = re.compile(r"^[A-Za-z0-9._-]{1,64}$")


class SecretCryptoError(Exception):
    pass


def encryption_available(app_secret: str) -> bool:
    return bool(app_secret)


def derive_key(app_secret: str) -> bytes:
    if not app_secret:
        raise SecretCryptoError("APP_SECRET is not configured")
    return hashlib.sha256(_KEY_DOMAIN + app_secret.encode("utf-8")).digest()


def encrypt_secret(plaintext: str, app_secret: str) -> str:
    key = derive_key(app_secret)
    nonce = os.urandom(NONCE_SIZE)
    sealed = AESGCM(key).encrypt(nonce, plaintext.encode("utf-8"), None)
    return CIPHER_VERSION + base64.b64encode(nonce + sealed).decode("ascii")


def decrypt_secret(ciphertext: str, app_secret: str) -> str:
    if isinstance(ciphertext, str) and ciphertext.startswith(V2_VERSION):
        return decrypt_envelope(ciphertext, app_secret)
    return decrypt_v1(ciphertext, app_secret)


def decrypt_v1(ciphertext: str, app_secret: str) -> str:
    key = derive_key(app_secret)
    if not isinstance(ciphertext, str) or not ciphertext.startswith(CIPHER_VERSION):
        raise SecretCryptoError("unsupported ciphertext version")
    try:
        raw = base64.b64decode(ciphertext[len(CIPHER_VERSION):], validate=True)
    except Exception as exc:  # noqa: BLE001 — 统一收敛为一种可预期的失败
        raise SecretCryptoError("invalid ciphertext encoding") from exc
    if len(raw) <= NONCE_SIZE:
        raise SecretCryptoError("invalid ciphertext")
    nonce, sealed = raw[:NONCE_SIZE], raw[NONCE_SIZE:]
    try:
        plain = AESGCM(key).decrypt(nonce, sealed, None)
    except Exception as exc:  # noqa: BLE001
        raise SecretCryptoError("decryption failed") from exc
    return plain.decode("utf-8")


def _kek_material(app_secret: str) -> dict[str, bytes]:
    out: dict[str, bytes] = {}
    raw = os.getenv("KMS_KEK_KEYS") or ""
    if not raw:
        path = os.getenv("KMS_KEK_KEYS_FILE") or ""
        if path:
            try:
                raw = open(path, encoding="utf-8").read()  # noqa: SIM115 - 一次性读取
            except OSError:
                raw = ""
    if raw.strip():
        try:
            decoded = json.loads(raw)
        except ValueError as exc:
            raise SecretCryptoError("invalid KMS_KEK_KEYS json") from exc
        if not isinstance(decoded, dict):
            raise SecretCryptoError("invalid KMS_KEK_KEYS json")
        for key_id, b64 in decoded.items():
            if not _KEY_ID_RE.match(str(key_id)):
                raise SecretCryptoError("invalid KMS key id")
            try:
                material = base64.b64decode(str(b64), validate=True)
            except Exception as exc:  # noqa: BLE001
                raise SecretCryptoError("invalid KMS key material") from exc
            if len(material) != DATA_KEY_SIZE:
                raise SecretCryptoError("invalid KMS key size")
            out[str(key_id)] = material
    if app_secret:
        out.setdefault(APP_SECRET_KEY_ID, derive_key(app_secret))
    return out


def decrypt_envelope(ciphertext: str, app_secret: str) -> str:
    if not isinstance(ciphertext, str) or not ciphertext.startswith(V2_VERSION):
        raise SecretCryptoError("unsupported ciphertext version")
    parts = ciphertext[len(V2_VERSION):].split(":")
    if len(parts) != 3:
        raise SecretCryptoError("invalid envelope format")
    key_id, wrapped_b64, body_b64 = parts
    if not _KEY_ID_RE.match(key_id):
        raise SecretCryptoError("invalid key id")
    keks = _kek_material(app_secret)
    kek = keks.get(key_id)
    if kek is None:
        raise SecretCryptoError("unknown key id")
    try:
        wrapped = base64.b64decode(wrapped_b64, validate=True)
        body = base64.b64decode(body_b64, validate=True)
    except Exception as exc:  # noqa: BLE001
        raise SecretCryptoError("invalid ciphertext encoding") from exc
    if len(wrapped) <= NONCE_SIZE or len(body) <= NONCE_SIZE:
        raise SecretCryptoError("invalid ciphertext")
    try:
        dek = AESGCM(kek).decrypt(wrapped[:NONCE_SIZE], wrapped[NONCE_SIZE:], None)
    except Exception as exc:  # noqa: BLE001
        raise SecretCryptoError("key unwrap failed") from exc
    if len(dek) != DATA_KEY_SIZE:
        raise SecretCryptoError("invalid data key")
    try:
        plain = AESGCM(dek).decrypt(body[:NONCE_SIZE], body[NONCE_SIZE:], None)
    except Exception as exc:  # noqa: BLE001
        raise SecretCryptoError("decryption failed") from exc
    return plain.decode("utf-8")


def key_fingerprint(plaintext: str) -> str:
    return hashlib.sha256(plaintext.encode("utf-8")).hexdigest()[:16]
