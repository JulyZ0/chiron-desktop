from __future__ import annotations

import os
import re
import threading
from pathlib import Path
from typing import Protocol, cast

__all__ = [
    "BlobStore",
    "LocalBlobStore",
    "S3BlobStore",
    "build_key",
    "create_blob_store",
    "get_blob_store",
    "set_blob_store",
    "validate_key",
]

_KEY_RE = re.compile(r"^(?!/)(?!.*(?:^|/)\.\.(?:/|$))[A-Za-z0-9._/-]{1,512}$")
_UNSAFE_NAME_RE = re.compile(r"[^A-Za-z0-9._-]+")


class BlobStore(Protocol):
    def put(self, key: str, data: bytes, content_type: str = "") -> None: ...
    def get(self, key: str) -> bytes: ...
    def delete(self, key: str) -> None: ...
    def exists(self, key: str) -> bool: ...


def validate_key(key: str) -> str:
    if not isinstance(key, str) or not _KEY_RE.match(key):
        raise ValueError(f"invalid blob key: {key!r}")
    return key


def build_key(tenant_id: int, kb_id: str, doc_id: str, filename: str) -> str:
    safe_name = _UNSAFE_NAME_RE.sub("_", filename or "file").strip("._") or "file"
    return f"{tenant_id}/{kb_id}/{doc_id}/{safe_name[:180]}"


class LocalBlobStore:

    def __init__(self, root: str) -> None:
        self._root = Path(root).expanduser().resolve()
        self._root.mkdir(parents=True, exist_ok=True)

    def _path(self, key: str) -> Path:
        validate_key(key)
        path = (self._root / key).resolve()
        if self._root not in path.parents:
            raise ValueError(f"blob key escapes storage root: {key!r}")
        return path

    def put(self, key: str, data: bytes, content_type: str = "") -> None:
        path = self._path(key)
        path.parent.mkdir(parents=True, exist_ok=True)
        tmp = path.with_name(path.name + ".tmp")
        tmp.write_bytes(data)
        os.replace(tmp, path)

    def get(self, key: str) -> bytes:
        return self._path(key).read_bytes()

    def delete(self, key: str) -> None:
        self._path(key).unlink(missing_ok=True)

    def exists(self, key: str) -> bool:
        return self._path(key).is_file()


class S3BlobStore:

    def __init__(
        self,
        bucket: str,
        prefix: str = "knowledge/",
        endpoint_url: str | None = None,
        access_key: str | None = None,
        secret_key: str | None = None,
    ) -> None:
        import boto3
        from botocore.config import Config as BotoConfig

        self._bucket = bucket
        self._prefix = prefix.rstrip("/") + "/"
        self._s3 = boto3.client(
            "s3",
            endpoint_url=endpoint_url,
            aws_access_key_id=access_key,
            aws_secret_access_key=secret_key,
            config=BotoConfig(
                retries={"max_attempts": 3, "mode": "standard"},
                signature_version="s3v4",
            ),
        )

    def _object_key(self, key: str) -> str:
        return self._prefix + validate_key(key)

    def put(self, key: str, data: bytes, content_type: str = "") -> None:
        self._s3.put_object(
            Bucket=self._bucket,
            Key=self._object_key(key),
            Body=data,
            ContentType=content_type or "application/octet-stream",
        )

    def get(self, key: str) -> bytes:
        resp = self._s3.get_object(Bucket=self._bucket, Key=self._object_key(key))
        return cast(bytes, resp["Body"].read())

    def delete(self, key: str) -> None:
        self._s3.delete_object(Bucket=self._bucket, Key=self._object_key(key))

    def exists(self, key: str) -> bool:
        try:
            self._s3.head_object(Bucket=self._bucket, Key=self._object_key(key))
            return True
        except Exception:  # noqa: BLE001 — 404/权限都按"不可用"处理，由调用方决定
            return False


_current_store: BlobStore | None = None
_store_lock = threading.Lock()


def create_blob_store() -> BlobStore:
    backend = (
        os.getenv("KNOWLEDGE_BLOB_BACKEND") or os.getenv("MEDIA_STORE_BACKEND") or "local"
    ).lower()
    if backend == "s3":
        bucket = os.getenv("KNOWLEDGE_S3_BUCKET") or os.getenv("S3_BUCKET", "")
        if not bucket:
            raise ValueError(
                "KNOWLEDGE_S3_BUCKET (or S3_BUCKET) is required when blob backend is s3"
            )
        return S3BlobStore(
            bucket=bucket,
            prefix=os.getenv("KNOWLEDGE_S3_PREFIX", "knowledge/"),
            endpoint_url=os.getenv("KNOWLEDGE_S3_ENDPOINT_URL") or os.getenv("S3_ENDPOINT_URL"),
            access_key=os.getenv("KNOWLEDGE_S3_ACCESS_KEY") or os.getenv("S3_ACCESS_KEY"),
            secret_key=os.getenv("KNOWLEDGE_S3_SECRET_KEY") or os.getenv("S3_SECRET_KEY"),
        )
    return LocalBlobStore(os.getenv("KNOWLEDGE_LOCAL_PATH", os.path.join("data", "knowledge")))


def get_blob_store() -> BlobStore:
    global _current_store
    if _current_store is None:
        with _store_lock:
            if _current_store is None:
                _current_store = create_blob_store()
    return _current_store


def set_blob_store(store: BlobStore) -> None:
    global _current_store
    with _store_lock:
        _current_store = store
