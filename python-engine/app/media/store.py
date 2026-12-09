from __future__ import annotations

import json
import logging
import os
import threading
import time
import uuid
from abc import ABC, abstractmethod
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

logger = logging.getLogger(__name__)


@dataclass
class Asset:
    id: str
    name: str
    file_url: str
    type: str = "text"
    category: str = "generated"
    tags: list[str] = field(default_factory=list)
    size: int = 0
    format: str = ""
    width: int = 0
    height: int = 0
    created_at: float = field(default_factory=time.time)


class BaseStore(ABC):

    @abstractmethod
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
    ) -> Asset: ...

    @abstractmethod
    def get(self, asset_id: str) -> Asset | None: ...

    @abstractmethod
    def list(self) -> list[Asset]: ...

    @abstractmethod
    def write_at(self, key: str, content: bytes) -> None:
        pass

    @abstractmethod
    def read_at(self, key: str) -> bytes | None:
        pass


class LocalStore(BaseStore):

    def __init__(self, root: str) -> None:
        self._root = Path(root)
        self._root.mkdir(parents=True, exist_ok=True)
        self._index_path = self._root / "metadata.json"
        self._assets: dict[str, Asset] = {}
        self._load()

    def _load(self) -> None:
        if self._index_path.exists():
            try:
                data = json.loads(self._index_path.read_text(encoding="utf-8"))
                for item in data:
                    a = Asset(**item)
                    self._assets[a.id] = a
            except Exception:
                logger.warning(
                    "Corrupted metadata.json at %s, starting with empty store",
                    self._index_path,
                )

    def _save(self) -> None:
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
        self._index_path.write_text(
            json.dumps(data, ensure_ascii=False, indent=2), encoding="utf-8"
        )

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
        rel_path = f"media/generated/{prefix}_{safe_name}"
        out = self._root / rel_path
        out.parent.mkdir(parents=True, exist_ok=True)
        out.write_bytes(content)

        asset = Asset(
            id=asset_id,
            name=name,
            file_url=str(out),
            type=asset_type,
            category=category,
            tags=tags or [],
            size=len(content),
            format=fmt,
            width=width,
            height=height,
        )
        self._assets[asset_id] = asset
        self._save()
        return asset

    def get(self, asset_id: str) -> Asset | None:
        return self._assets.get(asset_id)

    def list(self) -> list[Asset]:
        return list(self._assets.values())

    def _resolve_key(self, key: str) -> Path:
        root = self._root.resolve()
        target = (root / key).resolve()
        if not target.is_relative_to(root):
            raise ValueError(f"key escapes storage root: {key!r}")
        return target

    def write_at(self, key: str, content: bytes) -> None:
        target = self._resolve_key(key)
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(content)

    def read_at(self, key: str) -> bytes | None:
        target = self._resolve_key(key)
        if not target.is_file():
            return None
        return target.read_bytes()


MediaStore = LocalStore


def create_store() -> BaseStore:
    backend = os.getenv("MEDIA_STORE_BACKEND", "local").lower()

    if backend == "s3":
        from app.media.s3_store import S3Store

        bucket = os.getenv("S3_BUCKET", "")
        if not bucket:
            raise ValueError("S3_BUCKET is required when MEDIA_STORE_BACKEND=s3")
        prefix = os.getenv("S3_PREFIX", "media/")
        endpoint_url = os.getenv("S3_ENDPOINT_URL")
        return S3Store(bucket=bucket, prefix=prefix, endpoint_url=endpoint_url)

    root = os.getenv("MEDIA_STORE_PATH", os.path.join(".", "data", "media"))
    return LocalStore(root)


_current_store: BaseStore | None = None
_current_lock = threading.Lock()


def get_store() -> BaseStore:
    global _current_store
    if _current_store is None:
        with _current_lock:
            if _current_store is None:
                _current_store = create_store()
    return _current_store


def set_store(store: BaseStore) -> None:
    global _current_store
    with _current_lock:
        _current_store = store


def store_from_config(cfg: dict[str, Any]) -> BaseStore:
    backend = str(cfg.get("backend") or "local").lower()
    if backend == "s3":
        from app.media.s3_store import S3Store

        bucket = str(cfg.get("s3_bucket") or "")
        if not bucket:
            raise ValueError("s3_bucket is required for s3 backend")
        host = str(cfg.get("s3_endpoint") or "")
        use_ssl = bool(cfg.get("s3_use_ssl", True))
        endpoint_url: str | None = host or None
        if host and "://" not in host:
            endpoint_url = f"{'https' if use_ssl else 'http'}://{host}"
        return S3Store(
            bucket=bucket,
            prefix=os.getenv("S3_PREFIX", "media/"),
            endpoint_url=endpoint_url,
            access_key=str(cfg.get("s3_access_key") or "") or None,
            secret_key=str(cfg.get("s3_secret_key") or "") or None,
        )

    root = os.getenv("MEDIA_STORE_PATH", os.path.join(".", "data", "media"))
    return LocalStore(root)
