from pathlib import Path
from typing import Any, Self

from pydantic import model_validator
from pydantic_settings import BaseSettings, SettingsConfigDict

DEFAULT_TENANT_ID = 1


def _find_env_file() -> str:
    cur = Path(__file__).resolve().parent
    for p in (cur.parent, cur.parent.parent, cur.parent.parent.parent):
        env = p / ".env"
        if env.is_file():
            return str(env)
    return ""


class Settings(BaseSettings):

    http_port: int = 8000
    http_host: str = "127.0.0.1"

    redis_url: str = ""
    redis_max_connections: int = 50
    redis_key_prefix: str = ""

    degraded_mode: bool = False

    backend_kind: str = "local"

    mcp_pool_enabled: bool = True
    mcp_max_users_per_instance: int = 20
    mcp_max_connections_per_instance: int = 50
    mcp_owner_lease_enabled: bool = False
    mcp_owner_lease_ttl: int = 90
    mcp_bridge_timeout: float = 30.0

    postgres_dsn: str = ""
    db_pool_min_size: int = 5
    db_pool_max_size: int = 20
    pg_statement_cache_size: int = 0

    milvus_address: str = ""

    anthropic_api_key: str = ""
    anthropic_base_url: str = ""
    openai_api_key: str = ""
    openai_base_url: str = ""
    deepseek_api_key: str = ""
    deepseek_base_url: str = "https://api.deepseek.com"

    llm_http_user_agent: str = "chiron/1.0"

    llm_http_timeout: float = 120.0

    mcp_broker_url: str = "http://127.0.0.1:8001"

    workflow_local_fallback: bool = False

    llm_provider_catalog: list[dict[str, Any]] = []
    provider_model_allowlist: dict[str, Any] = {}
    provider_model_deny: dict[str, Any] = {}
    provider_overrides: dict[str, str] = {}

    llm_provider: str = "openai"
    llm_api_key: str = ""
    llm_base_url: str = "https://api.deepseek.com"
    llm_model: str = "deepseek-v4-flash"

    max_turns: int = 40
    key_retry_max: int = 1
    tool_concurrency_limit: int = 4
    sandbox_max_concurrency_per_tenant: int = 0

    guardian_enabled: bool = True
    guardian_model: str = ""
    default_model: str = "claude-sonnet-4-20250514"
    default_max_tokens: int = 0
    default_temperature: float = 0.1

    hooks_enabled: bool = False
    hooks_allow_user_defined: bool = False
    hooks_timeout_seconds: int = 5
    hooks_event_budget_seconds: int = 10
    hooks_config_path: str = ""
    hooks_allow_commands: bool = False
    hooks_command_allowlist: str = ""
    hooks_allow_webhooks: bool = False
    hooks_webhook_allowlist: str = ""
    hooks_allow_context_injection: bool = False

    deploy_extensions_enabled: bool = False
    deploy_extensions_dir: str = ""

    run_reconciler_enabled: bool = True
    run_auto_resume_enabled: bool = True

    remote_subagent_enabled: bool = False

    embedding_model: str = "text-embedding-3-small"
    embedding_dim: int = 1536
    local_embedding_model: str = ""

    knowledge_service_url: str = ""
    knowledge_service_timeout: float = 600.0
    knowledge_selfhosted_root: str = ""
    knowledge_selfhosted_index_model: str = ""
    knowledge_selfhosted_chat_model: str = ""
    knowledge_cloud_chat_model: str = ""

    short_term_ttl: int = 604800
    long_term_ttl: int = 0
    memory_profile_max_items: int = (
        200
    )
    memory_archive_days: int = 180
    memory_tombstone_days: int = 30
    memory_dedup_threshold: float = 0.95
    memory_search_min_cosine: float = 0.30
    memory_vector_backend: str = "pg"
    memory_summary_top_k: int = 5
    memory_summary_retention_days: int = 90
    memory_summary_min_cosine: float = 0.45
    memory_recall_token_budget: int = 8000
    memory_consolidate_batch: int = 32

    memory_summariser_enabled: bool = True
    memory_summariser_model: str = ""
    memory_summariser_max_tokens: int = 700
    memory_summariser_max_input_chars: int = 12000

    memory_organize_auto: bool = True
    memory_organize_min_entries: int = 20
    memory_organize_min_turns: int = 10
    memory_organize_interval_seconds: int = 6 * 3600

    memory_distill_enabled: bool = False
    memory_distill_max_items: int = 3
    memory_distill_confidence: int = 30

    cache_l1_capacity: int = 2048
    cache_l2_ttl: int = 3600
    cache_l3_ttl: int | None = None
    semantic_cache_threshold: float = 0.95
    semantic_cache_prefix_dims: int = 64

    llm_gateway_key: str = ""

    http_timeout_default: float = 15.0
    http_timeout_long: float = 60.0
    http_timeout_critical: float = 30.0
    http_timeout_web: float = 15.0

    rate_limit_rpm: int = 60
    rate_limit_rps: int = 10
    gateway_model_rpm: int = 0
    gateway_model_rps: int = 0
    gateway_model_user_rpm: int = 0
    gateway_model_user_rps: int = 0
    gateway_model_tpm: int = 0
    gateway_model_user_tpm: int = 0

    queue_worker_concurrency: int = 10
    queue_worker_global_concurrency: int = 10

    engine_max_concurrent_runs: int = 16

    jwt_secret: str = ""

    app_secret: str = ""

    internal_token: str = ""

    metrics_token: str = ""

    sandbox_backend: str = "service"

    docs_enabled: bool = False
    sandbox_service_url: str = "http://sandbox-service:8001"
    sandbox_service_tenants: str = ""
    sandbox_service_max_concurrency: int = 0

    sandbox_isolation_level: str = ""
    xerj_mcp_url: str = "http://127.0.0.1:9200"
    sandbox_isolation_allow_downgrade: bool = False

    fs_require_observation: bool = False

    subagent_suspend_wait_seconds: int = 900
    subagent_resume_enabled: bool = False

    subagent_host_receipts: bool = True

    subagent_write_arbitration: bool = False
    subagent_max_concurrency: int = 0
    subagent_max_writers: int = 0

    superagent_watchdog_enabled: bool = False
    superagent_watchdog_act: bool = False
    superagent_watchdog_interval: int = 300
    superagent_watchdog_nudge_after: int = 2
    superagent_watchdog_stop_after: int = 4

    superagent_takeover_enabled: bool = False
    superagent_takeover_tick_seconds: int = 60

    allow_direct_jwt: bool = False

    chaos_enabled: bool = False

    speech_local_enabled: bool = True
    speech_local_model: str = "small"
    speech_local_model_dir: str = ""
    speech_local_device: str = "cpu"
    speech_local_compute_type: str = "int8"

    gateway_internal_url: str = "http://127.0.0.1:8080"

    agent_submit_timeout: str = ""

    log_level: str = "INFO"
    otel_endpoint: str = ""

    log_dir: str = ""

    data_dir: str = ""

    pod_name: str = ""
    instance_id: str = ""
    engine_replica: bool = False
    engine_idle_shutdown_seconds: int = 0
    shadow_quota_mb: int = 5120
    shadow_global_quota_mb: int = 20480
    shadow_ttl_days: int = 14
    shadow_min_free_mb: int = 2048
    agent_interaction_wait_seconds: float = 240.0

    agent_interaction_ttl_seconds: int = 24 * 3600

    agent_plan_approval: str = "never"
    agent_narration: str = "off"
    agent_no_progress_notice: bool = True
    agent_no_progress_threshold: int = 3
    agent_token_window_ratio: float = 8.0

    grep_over_cap: str = "head"

    engine_advertise_url: str = ""

    model_config = SettingsConfigDict(
        env_prefix="", case_sensitive=False, extra="ignore", env_file=_find_env_file()
    )

    @model_validator(mode="after")
    def _validate_security_defaults(self) -> Self:
        import base64
        import hashlib
        import hmac

        from app.envmode import is_production

        is_prod = is_production()

        if not self.jwt_secret and self.app_secret:
            self.jwt_secret = (
                base64.urlsafe_b64encode(
                    hmac.new(
                        self.app_secret.encode("utf-8"), b"chiron-jwt", hashlib.sha256
                    ).digest()
                )
                .decode("ascii")
                .rstrip("=")
            )

        if not self.internal_token and self.app_secret:
            self.internal_token = (
                base64.urlsafe_b64encode(
                    hmac.new(
                        self.app_secret.encode("utf-8"),
                        b"chiron-internal",
                        hashlib.sha256,
                    ).digest()
                )
                .decode("ascii")
                .rstrip("=")
            )

        WEAK_SECRETS = {  # noqa: N806 — 函数内阈值集合，沿用模块级大写常量惯例
            "",
            "dev-secret-change-in-production",
            "dev-secret-change-in-production-12345678",
            "changeme",
            "change-me",
            "secret",
            "test-secret",
            "change-me-to-32-plus-random-chars",
        }
        if not self.jwt_secret or self.jwt_secret in WEAK_SECRETS:
            raise ValueError(
                "JWT_SECRET must be set to a strong value (>=32 chars) "
                "via env or .env; weak/empty defaults are rejected"
            )
        if len(self.jwt_secret) < 32:
            raise ValueError(
                f"JWT_SECRET too short ({len(self.jwt_secret)} chars); "
                "must be at least 32 characters for HMAC-SHA256 security"
            )
        if not self.postgres_dsn and is_prod:
            raise ValueError(
                "POSTGRES_DSN must be explicitly set via env or .env (production)"
            )
        if is_prod and "sslmode=disable" in self.postgres_dsn:
            raise ValueError(
                "POSTGRES_DSN with sslmode=disable is forbidden in production; "
                "use sslmode=require or verify-full"
            )
        import logging as _logging
        import os as _os

        if self.app_secret and not _os.getenv("JWT_SECRET") and self.jwt_secret:
            _logging.getLogger(__name__).warning(
                "JWT_SECRET derived from APP_SECRET (deprecated). "
                "DR R6: inject JWT_SECRET explicitly; derivation will be removed."
            )
        if self.app_secret and not _os.getenv("INTERNAL_TOKEN") and self.internal_token:
            _logging.getLogger(__name__).warning(
                "INTERNAL_TOKEN derived from APP_SECRET (deprecated). "
                "DR R6: inject INTERNAL_TOKEN explicitly; derivation will be removed."
            )
        return self

    @model_validator(mode="after")
    def _resolve_llm_fallback(self) -> Self:
        if self.llm_api_key and not self.openai_api_key:
            self.openai_api_key = self.llm_api_key
            if "openai_base_url" not in self.model_fields_set:
                self.openai_base_url = self.llm_base_url or self.openai_base_url
        if "llm_model" in self.model_fields_set:
            self.default_model = self.llm_model
        return self


def _load_secret_files() -> None:
    import os

    for name in (
        "APP_SECRET",
        "JWT_SECRET",
        "INTERNAL_TOKEN",
        "S3_ACCESS_KEY",
        "S3_SECRET_KEY",
        "LLM_API_KEY",
        "METRICS_TOKEN",
    ):
        if os.getenv(name):
            continue
        path = os.getenv(f"{name}_FILE")
        if not path:
            continue
        try:
            value = Path(path).read_text(encoding="utf-8").strip()
        except OSError:
            continue
        if value:
            os.environ[name] = value


_load_secret_files()

settings = Settings()


def _load_gateway_config() -> dict[str, Any]:
    import json
    import logging
    import urllib.request

    if not settings.internal_token:
        return {}
    url = f"{settings.gateway_internal_url.rstrip('/')}/v1/internal/engine-config"
    try:
        req = urllib.request.Request(
            url, headers={"X-Internal-Token": settings.internal_token}
        )
        with urllib.request.urlopen(req, timeout=1) as resp:
            payload = json.loads(resp.read().decode())
        data = payload.get("data", payload) if isinstance(payload, dict) else {}
        return {k: v for k, v in data.items() if v is not None}
    except Exception as exc:  # noqa: BLE001 - 配置下发失败不阻断引擎启动
        logging.getLogger(__name__).warning(
            "load engine config from gateway failed: %s", exc
        )
        return {}


_db_overrides = _load_gateway_config()
_allowed = set(Settings.model_fields.keys())

_ENV_FIRST_KEYS = {
    "knowledge_service_url",
    "internal_token",
    "jwt_secret",
    "gateway_internal_url",
    "sandbox_service_url",
}
_merged = {
    k: v
    for k, v in _db_overrides.items()
    if k in _allowed and not (k in _ENV_FIRST_KEYS and isinstance(v, str) and not v.strip())
}

_provider_overrides = {
    k: v
    for k, v in _db_overrides.items()
    if k not in _allowed
    and k.endswith(("_base_url", "_api_key"))
    and isinstance(v, (str, int, float))
}
if _provider_overrides:
    _merged["provider_overrides"] = {
        k: str(v) for k, v in _provider_overrides.items() if str(v)
    }

if _merged:
    settings = settings.model_copy(update=_merged)
    import logging as _log

    _log.getLogger(__name__).info(
        "applied %d engine settings from gateway", len(_merged)
    )
