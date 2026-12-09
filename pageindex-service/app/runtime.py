from __future__ import annotations

import base64
import hashlib
import os
from pathlib import Path
from typing import Any



def rkey(name: str) -> str:
    prefix = os.getenv("REDIS_KEY_PREFIX") or ""
    return f"{prefix}{name}"




class BlobMissingError(RuntimeError):
    pass


class BlobReader:

    def __init__(self, cfg: Any) -> None:
        self._cfg = cfg
        self._client: Any = None

    def _s3(self) -> Any:
        if self._client is None:
            import boto3
            from botocore.config import Config as BotoConfig

            endpoint = self._cfg.s3_endpoint_url
            if not endpoint and self._cfg.s3_endpoint_host:
                scheme = "https" if self._cfg.s3_use_ssl else "http"
                endpoint = f"{scheme}://{self._cfg.s3_endpoint_host}"
            self._client = boto3.client(
                "s3",
                endpoint_url=endpoint or None,
                aws_access_key_id=self._cfg.s3_access_key or None,
                aws_secret_access_key=self._cfg.s3_secret_key or None,
                config=BotoConfig(
                    retries={"max_attempts": 3, "mode": "standard"},
                    signature_version="s3v4",
                ),
            )
        return self._client

    def get(self, storage_key: str) -> bytes:
        if not storage_key:
            raise BlobMissingError("storage_key 为空")
        if self._cfg.blob_backend == "s3":
            if not self._cfg.s3_bucket:
                raise BlobMissingError("KNOWLEDGE_S3_BUCKET/S3_BUCKET 未配置")
            obj = f"{self._cfg.s3_prefix.rstrip('/')}/{storage_key.lstrip('/')}"
            resp = self._s3().get_object(Bucket=self._cfg.s3_bucket, Key=obj)
            return resp["Body"].read()
        root = Path(self._cfg.blob_local_path).expanduser().resolve()
        path = (root / storage_key).resolve()
        if root not in path.parents:
            raise BlobMissingError(f"非法 storage_key: {storage_key!r}")
        return path.read_bytes()



_CIPHER_VERSION = "v1:"
_NONCE_SIZE = 12
_KEY_DOMAIN = b"chiron-settings:"


class SecretDecryptError(RuntimeError):
    pass


def decrypt_secret(ciphertext: str, app_secret: str) -> str:
    if not app_secret:
        raise SecretDecryptError("APP_SECRET 未配置，无法解密用户凭据")
    if not isinstance(ciphertext, str) or not ciphertext.startswith(_CIPHER_VERSION):
        raise SecretDecryptError("不支持的密文版本")
    from cryptography.hazmat.primitives.ciphers.aead import AESGCM

    try:
        raw = base64.b64decode(ciphertext[len(_CIPHER_VERSION):], validate=True)
    except Exception as exc:  # noqa: BLE001
        raise SecretDecryptError("密文编码非法") from exc
    if len(raw) <= _NONCE_SIZE:
        raise SecretDecryptError("密文长度非法")
    key = hashlib.sha256(_KEY_DOMAIN + app_secret.encode("utf-8")).digest()
    nonce, sealed = raw[:_NONCE_SIZE], raw[_NONCE_SIZE:]
    try:
        return AESGCM(key).decrypt(nonce, sealed, None).decode("utf-8")
    except Exception as exc:  # noqa: BLE001
        raise SecretDecryptError("解密失败（APP_SECRET 是否与引擎一致？）") from exc
