from __future__ import annotations

import json
import logging
import threading
import uuid
from typing import Any, cast

from app.media.store import Asset, BaseStore

logger = logging.getLogger(__name__)


class S3StoreError(RuntimeError):
    pass


def _client_error_type() -> type[BaseException] | None:
    try:
        from botocore.exceptions import ClientError
    except Exception:  # noqa: BLE001 - 未装 boto3 的部署也应能 import 本模块
        return None
    return cast("type[BaseException]", ClientError)


def _is_missing_object_error(exc: BaseException) -> bool:
    client_error = _client_error_type()
    if client_error is not None and isinstance(exc, client_error):
        code = str(getattr(exc, "response", {}).get("Error", {}).get("Code", ""))
        return code in {"NoSuchKey", "NoSuchBucket", "AccessDenied", "403", "404"}
    return isinstance(exc, KeyError)


class S3Store(BaseStore):

    def __init__(
        self,
        bucket: str,
        prefix: str = "media/",
        endpoint_url: str | None = None,
        access_key: str | None = None,
        secret_key: str | None = None,
        client: Any | None = None,
    ) -> None:
        if client is None:
            import boto3
            from botocore.config import Config as BotoConfig

            client = boto3.client(
                "s3",
                endpoint_url=endpoint_url,
                aws_access_key_id=access_key,
                aws_secret_access_key=secret_key,
                config=BotoConfig(
                    retries={"max_attempts": 3, "mode": "standard"},
                    signature_version="s3v4",
                ),
            )

        self._bucket = bucket
        self._prefix = prefix.rstrip("/") + "/"
        self._s3 = client
        self._index_key = f"{self._prefix}metadata.json"
        self._assets: dict[str, Asset] = {}
        self._lock = threading.Lock()
        self._write_lock = threading.Lock()
        self._load()


    def _load(self) -> None:
        try:
            resp = self._s3.get_object(Bucket=self._bucket, Key=self._index_key)
            data = json.loads(resp["Body"].read().decode("utf-8"))
        except Exception as exc:  # noqa: BLE001 - 空桶/无权限/损坏都不阻断启动
            logger.warning(
                "Failed to load S3 metadata from %s/%s, starting with empty store: %s",
                self._bucket,
                self._index_key,
                type(exc).__name__,
            )
            return
        loaded: dict[str, Asset] = {}
        try:
            for item in data:
                asset = Asset(**item)
                loaded[asset.id] = asset
        except Exception as exc:  # noqa: BLE001 - 结构不合法等同"没有可用索引"
            logger.warning(
                "S3 metadata at %s/%s is malformed (%s), starting with empty store",
                self._bucket,
                self._index_key,
                type(exc).__name__,
            )
            return
        with self._lock:
            self._assets.update(loaded)

    def _snapshot_locked(self) -> bytes:
        data = [
            {
                "id": a.id,
                "name": a.name,
                "file_url": a.file_url,
                "type": a.type,
                "category": a.category,
                "tags": a.tags,
                "size": a.size,
                "format": a.format,
                "width": a.width,
                "height": a.height,
                "created_at": a.created_at,
            }
            for a in self._assets.values()
        ]
        return json.dumps(data, ensure_ascii=False, indent=2).encode("utf-8")

    def _put_index(self, payload: bytes) -> None:
        try:
            self._s3.put_object(
                Bucket=self._bucket,
                Key=self._index_key,
                Body=payload,
                ContentType="application/json",
            )
        except Exception as exc:  # noqa: BLE001 - 统一转成明确的 S3StoreError
            raise S3StoreError(
                f"failed to persist S3 asset index {self._index_key}: "
                f"{type(exc).__name__}: {exc}"
            ) from exc

    def _save(self) -> None:
        with self._write_lock:
            with self._lock:
                payload = self._snapshot_locked()
            self._put_index(payload)


    def write(
        self,
        name: str,
        content: bytes,
        asset_type: str = "text",
        category: str = "generated",
        tags: list[str] | None = None,
        fmt: str = "",
        width: int = 0,
        height: int = 0,
    ) -> Asset:
        asset_id = uuid.uuid4().hex[:12]
        prefix = asset_id[:8]
        safe_name = name.replace("/", "_").replace("\\", "_")
        key = f"{self._prefix}generated/{prefix}_{safe_name}"

        content_type = fmt if fmt else "application/octet-stream"
        extra_args: dict[str, Any] = {"ContentType": content_type}

        try:
            self._s3.put_object(
                Bucket=self._bucket,
                Key=key,
                Body=content,
                **extra_args,
            )
        except Exception as exc:  # noqa: BLE001
            raise S3StoreError(
                f"failed to upload object {key}: {type(exc).__name__}: {exc}"
            ) from exc

        if endpoint_url := self._s3.meta.endpoint_url:
            file_url = f"{endpoint_url}/{self._bucket}/{key}"
        else:
            file_url = f"https://{self._bucket}.s3.amazonaws.com/{key}"

        asset = Asset(
            id=asset_id,
            name=name,
            file_url=file_url,
            type=asset_type,
            category=category,
            tags=tags or [],
            size=len(content),
            format=fmt,
            width=width,
            height=height,
        )
        with self._lock:
            self._assets[asset_id] = asset
        try:
            self._save()
        except BaseException:
            with self._lock:
                self._assets.pop(asset_id, None)
            logger.error("S3 asset index update failed; rolled back asset %s", asset_id)
            raise
        return asset

    def get(self, asset_id: str) -> Asset | None:
        with self._lock:
            return self._assets.get(asset_id)

    def list(self) -> list[Asset]:
        with self._lock:
            return list(self._assets.values())

    def write_at(self, key: str, content: bytes) -> None:
        safe = key.replace("\\", "/").lstrip("/")
        if ".." in safe.split("/"):
            raise ValueError(f"key escapes storage prefix: {key!r}")
        try:
            self._s3.put_object(
                Bucket=self._bucket,
                Key=f"{self._prefix}{safe}",
                Body=content,
                ContentType="text/plain; charset=utf-8",
            )
        except Exception as exc:  # noqa: BLE001
            raise S3StoreError(
                f"failed to upload object {safe}: {type(exc).__name__}: {exc}"
            ) from exc

    def read_at(self, key: str) -> bytes | None:
        safe = key.replace("\\", "/").lstrip("/")
        if ".." in safe.split("/"):
            raise ValueError(f"key escapes storage prefix: {key!r}")
        try:
            resp = self._s3.get_object(Bucket=self._bucket, Key=f"{self._prefix}{safe}")
        except Exception as exc:  # noqa: BLE001
            if not _is_missing_object_error(exc):
                raise S3StoreError(
                    f"failed to read object {safe}: {type(exc).__name__}: {exc}"
                ) from exc
            logger.warning("s3 archive read failed (key=%s): %s", safe, exc)
            return None
        return cast(bytes, resp["Body"].read())
