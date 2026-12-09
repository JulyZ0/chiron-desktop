from __future__ import annotations

import os
from dataclasses import dataclass


def _env(name: str, default: str = "") -> str:
    return (os.getenv(name) or default).strip()


def _env_int(name: str, default: int) -> int:
    try:
        return int(_env(name) or default)
    except ValueError:
        return default


def _env_float(name: str, default: float) -> float:
    try:
        return float(_env(name) or default)
    except ValueError:
        return default


@dataclass(frozen=True)
class Config:
    internal_token: str
    port: int

    redis_url: str
    kb_stream: str
    kb_group: str
    kb_dlq: str
    kb_delayed: str
    kb_stream_maxlen: int
    worker_concurrency: int
    doc_timeout_seconds: float

    postgres_dsn: str

    blob_backend: str
    blob_local_path: str
    s3_bucket: str
    s3_endpoint_url: str
    s3_endpoint_host: str
    s3_use_ssl: bool
    s3_access_key: str
    s3_secret_key: str
    s3_prefix: str

    selfhosted_root: str
    selfhosted_index_model: str
    selfhosted_chat_model: str

    cloud_chat_model: str

    selfhosted_llm_base_url: str
    selfhosted_llm_api_key: str
    selfhosted_optimize: str
    selfhosted_summary_concurrency: int

    app_secret: str

    def llm_backend(self, *, session_id: str = "") -> dict[str, object]:
        out: dict[str, object] = {}
        if self.selfhosted_llm_api_key:
            out["api_key"] = self.selfhosted_llm_api_key
        if self.selfhosted_llm_base_url:
            out["base_url"] = self.selfhosted_llm_base_url
        return out

    @classmethod
    def from_env(cls) -> Config:
        from app.runtime import rkey

        return cls(
            internal_token=_env("INTERNAL_TOKEN"),
            port=_env_int("PAGEINDEX_PORT", 8100),
            redis_url=_env("REDIS_URL"),
            kb_stream=rkey("engine:tasks:kb"),
            kb_group="kb-workers",
            kb_dlq=rkey("engine:tasks:kb:dlq"),
            kb_delayed=rkey("engine:tasks:kb:delayed"),
            kb_stream_maxlen=100000,
            worker_concurrency=_env_int("PAGEINDEX_WORKER_CONCURRENCY", 2),
            doc_timeout_seconds=_env_float("PAGEINDEX_DOC_TIMEOUT_SECONDS", 1800.0),
            postgres_dsn=_env("POSTGRES_DSN"),
            blob_backend=(_env("KNOWLEDGE_BLOB_BACKEND") or _env("MEDIA_STORE_BACKEND") or "local").lower(),
            blob_local_path=_env("KNOWLEDGE_LOCAL_PATH", "/srv/chiron/knowledge"),
            s3_bucket=_env("KNOWLEDGE_S3_BUCKET") or _env("S3_BUCKET"),
            s3_endpoint_url=_env("KNOWLEDGE_S3_ENDPOINT_URL") or _env("S3_ENDPOINT_URL"),
            s3_endpoint_host=_env("KNOWLEDGE_S3_ENDPOINT_HOST") or _env("S3_ENDPOINT_HOST"),
            s3_use_ssl=(_env("S3_USE_SSL", "true").lower() not in ("0", "false", "no")),
            s3_access_key=_env("KNOWLEDGE_S3_ACCESS_KEY") or _env("S3_ACCESS_KEY"),
            s3_secret_key=_env("KNOWLEDGE_S3_SECRET_KEY") or _env("S3_SECRET_KEY"),
            s3_prefix=_env("KNOWLEDGE_S3_PREFIX", "knowledge/"),
            selfhosted_root=_env("KNOWLEDGE_SELFHOSTED_ROOT", "/srv/chiron/knowledge_index"),
            selfhosted_index_model=_env("KNOWLEDGE_SELFHOSTED_INDEX_MODEL"),
            selfhosted_chat_model=_env("KNOWLEDGE_SELFHOSTED_CHAT_MODEL"),
            cloud_chat_model=_env("KNOWLEDGE_CLOUD_CHAT_MODEL"),
            selfhosted_llm_base_url=_env("KNOWLEDGE_SELFHOSTED_LLM_BASE_URL"),
            selfhosted_llm_api_key=_env("KNOWLEDGE_SELFHOSTED_LLM_API_KEY"),
            selfhosted_optimize=_env("KNOWLEDGE_SELFHOSTED_OPTIMIZE", "full"),
            selfhosted_summary_concurrency=_env_int("KNOWLEDGE_SUMMARY_CONCURRENCY", 4),
            app_secret=_env("APP_SECRET"),
        )

    def selfhosted_ready(self) -> bool:
        return bool(self.selfhosted_root and self.selfhosted_index_model and self.selfhosted_chat_model)

    def cloud_ready(self) -> bool:
        return bool(self.cloud_chat_model)
