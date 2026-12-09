from __future__ import annotations

import asyncio
import logging
import re
import time
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from typing import TYPE_CHECKING, Any

import redis.asyncio as aioredis
import uvicorn
from fastapi import Depends, FastAPI, Request
from fastapi.responses import JSONResponse, Response, StreamingResponse

from app import crash_forensics
from app.config import settings
from app.deps import (
    verify_media_store,
    verify_sandbox_backend,
    verify_sandbox_root,
)

from app.run_registry import activate_run_fence, deactivate_run_fence
from app.session_store import SessionStore

if TYPE_CHECKING:
    from app.agent.runtime import AgentRuntime
    from app.plugins.pool import MCPClientPool

_session_cache = SessionStore(max_sessions=200)
_ACTIVE_RUNTIMES: dict[str, tuple[AgentRuntime, str, str]] = {}

def _drop_active_runtime(session_id: str, run_token: str) -> None:
    current = _ACTIVE_RUNTIMES.get(session_id)
    if current is not None and current[2] != run_token:
        logger.warning(
            "skip unregistering active runtime for session %s: owned by %s, finishing %s",
            session_id, current[2][:8], run_token[:8],
        )
        return
    _ACTIVE_RUNTIMES.pop(session_id, None)

_BACKGROUND_TURNS: set[asyncio.Task[Any]] = set()

logger = logging.getLogger(__name__)

_start_time = time.monotonic()
_redis: aioredis.Redis | None = None
_gateway = None
_queue_worker = None
_queue_worker_instance = None
_mcp_client = None
_plugin_pool = None


def get_plugin_pool() -> MCPClientPool | None:
    return _plugin_pool




async def get_redis() -> aioredis.Redis:
    if _redis is None:
        raise RuntimeError("Redis not initialized")
    return _redis


async def get_gateway() -> Any:
    if _gateway is None:
        raise RuntimeError("Gateway not initialized")
    return _gateway


def touch_user(user_id: str) -> None:
    if _plugin_pool is not None and user_id:
        _plugin_pool._tracker.touch(user_id)  # noqa: SLF001 — 池内专用入口


async def _auto_resume_runner(task: Any) -> None:
    from app.agent.event_sink import EventSink
    from app.agent.runtime import AgentRuntime
    from app.memory.service import get_service as get_memory_service
    from app.run_registry import RunLease, activate_run_fence, deactivate_run_fence, resolve_run_fence
    from app.tools.context import set_tool_context

    gateway = await get_gateway()
    if gateway is None:
        logger.warning("auto-resume skipped: gateway unavailable")
        return
    set_tool_context(
        event_sink=EventSink(session_id=getattr(task, "session_id", "") or ""),
        unattended=True,
    )
    resume_runtime = AgentRuntime(
        gateway=gateway,
        session_store=_session_cache,
        memory=get_memory_service(),
        unattended=True,
    )
    token = getattr(task, "run_token", "") or ""
    fence = resolve_run_fence(token)
    lease = None
    context_token = None
    if fence is not None:
        lease = RunLease(
            _redis, task.session_id, _get_instance_id(), fence.run_token,
            owner_uid=getattr(task, "user_id", "") or "",
            url=settings.engine_advertise_url, generation=fence.generation,
        )
        if not await lease.start():
            logger.warning("auto-resume skipped: run ownership already replaced")
            return
        context_token = activate_run_fence(fence)
    from app.run_gate import instance_run_gate

    gate = instance_run_gate()
    if not gate.try_acquire():
        logger.warning("auto-resume skipped: engine concurrency limit reached")
        return
    try:
        async for _ev in resume_runtime.run(task):
            pass
    finally:
        gate.release()
        if context_token is not None:
            deactivate_run_fence(context_token)
        if lease is not None:
            await lease.stop()




@asynccontextmanager
async def lifespan(app: FastAPI) -> AsyncIterator[None]:
    global _redis, _gateway, _queue_worker
    _metrics_task: Any = None
    _retention_task: Any = None
    _price_sync_task: Any = None
    _engine_registry: Any = None

    await _install_global_exception_handler()
    crash_forensics.install_signal_handlers()
    crash_forensics.install_asyncio_hook(asyncio.get_running_loop())
    crash_forensics.record_event("engine-startup", port=settings.http_port)
    _start_observability()

    _verify_deployment_preconditions()

    await _start_file_backend()

    _start_deployment_extensions()

    await _start_redis()
    await _start_postgres()
    _llm_keys_task = await _start_gateway()

    _bind_gateways()

    await _start_memory_service()

    await _register_workbench_capabilities()
    _start_rate_limiter(app)

    await _start_mcp_pool()
    await _start_subagent_governance()
    await _start_queue_worker()

    _retention_task = _start_retention_cleaner()

    _metrics_task = _start_process_metrics()
    _harness_task = _start_harness_watch()

    _storage_task = _start_storage_watch()

    _knowledge_task = _start_knowledge_watch()

    _agent_config_task = _start_agent_config_watch()

    _price_sync_task = _start_price_sync()
    logger.info("Process metrics collector started (interval=10s)")

    _engine_registry = await _start_engine_registry()

    _liveness = await _start_instance_liveness()

    _apply_hook_config()

    _reconciler_task = await _start_run_reconciler()

    _idle_task: Any = None
    if settings.engine_replica and settings.engine_idle_shutdown_seconds > 0:
        from app.idle_shutdown import idle_shutdown_watch

        def _engine_busy() -> bool:
            if _BACKGROUND_TURNS:
                return True
            if _queue_worker_instance is not None and getattr(
                _queue_worker_instance, "in_flight_count", False
            ):
                return True
            try:
                from app.subagent import registry as _subagent_registry

                return bool(_subagent_registry.list_active())
            except Exception:  # noqa: BLE001 - 探针坏了按"忙"处理，宁可晚缩容
                return True

        _idle_task = asyncio.create_task(
            idle_shutdown_watch(settings.engine_idle_shutdown_seconds, busy_probe=_engine_busy)
        )

    logger.info("=" * 60)
    logger.info("Ready. HTTP port: %d", settings.http_port)
    logger.info("=" * 60)
    crash_forensics.record_event("engine-ready", port=settings.http_port)

    yield

    if _idle_task is not None:
        _idle_task.cancel()
    await _shutdown_lifespan(
        reconciler_task=_reconciler_task,
        metrics_task=_metrics_task,
        retention_task=_retention_task,
        harness_task=_harness_task,
        storage_task=_storage_task,
        knowledge_task=_knowledge_task,
        agent_config_task=_agent_config_task,
        price_sync_task=_price_sync_task,
        engine_registry=_engine_registry,
        liveness=_liveness,
        llm_keys_task=_llm_keys_task,
    )


async def _install_global_exception_handler() -> None:

    import sys
    import traceback

    crash_forensics.install()
    previous_hook = sys.excepthook

    def global_exception_handler(exc_type: Any, exc_value: Any, exc_tb: Any) -> None:
        if issubclass(exc_type, KeyboardInterrupt):
            return
        logger.critical(
            "Unhandled exception",
            exc_info=(exc_type, exc_value, exc_tb),
            extra={
                "traceback": "".join(traceback.format_exception(exc_type, exc_value, exc_tb))
            },
        )
        try:
            if previous_hook is not None and previous_hook is not global_exception_handler:
                previous_hook(exc_type, exc_value, exc_tb)
        except Exception:  # pragma: no cover — 收尾路径不允许再抛
            pass

    sys.excepthook = global_exception_handler


def _start_observability() -> None:
    from app.observability.logging import configure_logging
    from app.observability.metrics import ENGINE_INFO
    from app.observability.tracing import configure_tracing

    configure_logging(settings.log_level)
    configure_tracing(
        service_name="python-engine", otlp_endpoint=settings.otel_endpoint
    )
    ENGINE_INFO.info({"version": "3.0.0", "instance_id": _get_instance_id()})

    logger.info("=" * 60)
    logger.info("Chiron Python AI Engine v3.0 — Enterprise Edition")
    logger.info("=" * 60)

    _log_resource_layout()


def _log_resource_layout() -> None:
    from app import paths

    root = paths.resource_root()
    migrations = paths.migrations_dir()
    web = paths.web_root()
    logger.info(
        "Resource root: %s", root or "<not found — set CHIRON_RESOURCES_DIR>"
    )
    logger.info("Migrations dir: %s", migrations or "<not found>")
    logger.info("Web root: %s", web or "<none>")
    logger.info(
        "Data dir: %s | Log dir: %s",
        paths.data_dir(settings.data_dir),
        paths.log_dir(settings.log_dir, settings.data_dir),
    )


def _verify_deployment_preconditions() -> None:
    verify_sandbox_backend()
    verify_sandbox_root()
    verify_media_store()


async def _start_file_backend() -> None:
    from app.backends.context import set_default_backend
    from app.backends.filestore import build_filestore_backend_from_settings

    file_backend = build_filestore_backend_from_settings()
    from app.backends.composite import CompositeBackend
    from app.backends.local import LocalWorkspaceBackend
    from app.backends.protocol import BackendProtocol
    from app.backends.skill import MOUNT as SKILLS_MOUNT
    from app.backends.skill import SkillBackend

    base_backend: BackendProtocol = (
        file_backend if file_backend is not None else LocalWorkspaceBackend()
    )
    _sandbox_healthy: bool | None = None
    if (
        (settings.sandbox_backend or "").strip().lower() == "service"
        and settings.sandbox_service_url
    ):
        _sandbox_healthy = await _probe_sandbox_service(
            settings.sandbox_service_url, settings.internal_token
        )
    base_backend = _apply_sandbox_service_branch(
        base_backend, service_healthy=_sandbox_healthy
    )
    set_default_backend(CompositeBackend(base_backend, {SKILLS_MOUNT: SkillBackend()}))
    if file_backend is not None:
        logger.info(
            "file backend: filestore via %s", settings.gateway_internal_url
        )
    elif (settings.backend_kind or "local") == "filestore":
        logger.warning(
            "BACKEND_KIND=filestore but GATEWAY_INTERNAL_URL is empty — "
            "falling back to the local workspace backend; multi-replica deployments "
            "will lose agent file writes across replicas"
        )


def _bind_gateways() -> None:
    from app.tools.pm import bind_gateway as bind_pm_gateway

    assert _gateway is not None
    bind_pm_gateway(_gateway)
    from app.llm.client import llm_client

    llm_client.bind_gateway(_gateway)
    logger.info("Tool gateways bound")


async def _start_queue_worker() -> None:
    global _queue_worker

    if _redis is not None:
        _queue_worker = asyncio.create_task(_run_queue_worker(_redis, _gateway))
        logger.info(
            "Queue worker started (concurrency=%d)", settings.queue_worker_concurrency
        )
    else:
        logger.info("Queue worker skipped (Redis not available)")



async def _start_memory_service() -> None:
    try:
        from app.agent.prompt_engine import bind_memory_service as bind_prompt_memory
        from app.db import get_pool
        from app.llm.client import llm_client
        from app.memory.conflict_manager import ConflictManager
        from app.memory.consolidator import Consolidator
        from app.memory.profile import ProfileStore
        from app.memory.profile_card import ProfileCard
        from app.memory.service import MemoryService, set_memory_service
        from app.memory.session_meta import SessionMetaStore
        from app.memory.summaries import SummaryStore as SummaryWriteStore
        from app.memory.summariser import build_summariser
        from app.memory.summary_store import SummaryStore as SummaryRecallStore
        from app.queue.producer import QueueProducer

        pool = get_pool()

        profile_store = ProfileStore(pool)
        session_meta_store = SessionMetaStore()

        summary_write = SummaryWriteStore(pool)
        consolidator = Consolidator(
            store=summary_write,
            embedder=llm_client.embed,
            summariser=build_summariser(_gateway),
        )
        summary_store = (
            SummaryRecallStore(_redis, embedding_fn=llm_client.embed)
            if _redis is not None
            else summary_write
        )

        conflict_manager = ConflictManager(_redis)
        mem_svc = MemoryService(
            store=profile_store,
            embedder=llm_client.embed,
            summary_store=summary_store,
            consolidator=consolidator,
            session_meta_store=session_meta_store,
            profile_card=ProfileCard(redis=_redis),
            conflict_manager=conflict_manager,
            producer=QueueProducer(_redis) if _redis is not None else None,
        )
        set_memory_service(mem_svc)
        bind_prompt_memory(mem_svc)

        await session_meta_store.start_periodic_cleanup(on_expired=mem_svc.on_session_end)
        logger.info(
            "Memory service initialized (L2 entries + profile card + L3 summaries; "
            "consolidation enqueue %s)",
            "on" if _redis is not None else "OFF — Redis unavailable, L3 不会入队",
        )
    except Exception as e:
        from app.memory.service import set_memory_init_error

        set_memory_init_error(f"{type(e).__name__}: {e}")
        logger.warning("Memory service not available: %s", e)


async def _start_gateway() -> Any:
    global _gateway

    from app.gateway.budget import TokenBudget
    from app.gateway.cache import SemanticCache
    from app.gateway.provider import LLMProvider
    from app.gateway.ratelimit import TenantRateLimiter
    from app.gateway.router import GatewayRouter

    providers: dict[str, LLMProvider] = {}
    from app.providers.catalog import (
        provider_api_key,
        provider_base_url,
        provider_catalog,
        provider_kind,
        provider_requires_key,
    )

    _catalog = provider_catalog()
    from app.gateway.key_ring import KeyRing

    _key_ring = KeyRing(
        redis=_redis,
        env_seeds={
            str(preset["id"]): [seed]
            for preset in _catalog
            if (seed := provider_api_key(preset))
        },
        app_secret=settings.app_secret,
    )
    placeholder = "sk-chiron-keyset-managed"

    async def _keyset_has(provider: str) -> bool:
        try:
            return len(await _key_ring.active_keys(provider)) > 0
        except Exception:
            return False

    from app.providers.named import (
        NamedAnthropicProvider,
        NamedOpenAIProvider,
        NamedResponsesProvider,
    )

    router: GatewayRouter | None = None

    def _custom_preset(provider_id: str) -> dict[str, Any]:
        return {
            "id": provider_id,
            "label": provider_id,
            "kind": "openai",
            "base_url": "",
            "api_key_env": "",
            "model_prefixes": [f"{provider_id}/"],
            "cost": 5.0,
            "quality": 0.80,
            "requires_key": True,
            "model_discovery": True,
        }

    async def _keyset_provider_ids() -> list[str]:
        if _redis is None:
            return []
        from app.redis_keys import rkey

        prefix = rkey("llm:keys:")
        ids: list[str] = []
        try:
            async for key in _redis.scan_iter(match=f"{prefix}*", count=100):
                name = key.decode() if isinstance(key, bytes) else str(key)
                provider = name[len(prefix) :] if name.startswith(prefix) else ""
                if provider and provider != "ver" and provider not in ids:
                    ids.append(provider)
        except Exception as exc:  # noqa: BLE001 - 扫描失败不阻断启动
            logger.warning("keyset provider scan failed: %s", exc)
        return ids

    async def _build_provider(_preset: dict[str, Any]) -> LLMProvider | None:
        _pid = str(_preset.get("id") or "")
        if not _pid:
            return None
        _seed = provider_api_key(_preset)
        if not _seed and provider_requires_key(_preset) and not await _keyset_has(_pid):
            return None
        _base_url = provider_base_url(_preset)
        if not provider_requires_key(_preset):
            _default_base = str(_preset.get("base_url") or "")
            _configured = await _keyset_has(_pid) or (
                _base_url != "" and _base_url != _default_base
            )
            if not _configured:
                logger.info(
                    "skip unconfigured local provider: %s (default base_url=%s)",
                    _pid,
                    _default_base or "<none>",
                )
                return None
        _kind = provider_kind(_preset)
        _provider_cls: (
            type[NamedAnthropicProvider] | type[NamedResponsesProvider] | type[NamedOpenAIProvider]
        )
        if _kind == "anthropic":
            _provider_cls = NamedAnthropicProvider
        elif _kind == "responses":
            _provider_cls = NamedResponsesProvider
        else:
            _provider_cls = NamedOpenAIProvider
        return _provider_cls(
            _pid,
            api_key=_seed or placeholder,
            base_url=_base_url,
            key_ring=_key_ring,
        )

    def _register(_pid: str, _provider: LLMProvider, _preset: dict[str, Any]) -> None:
        if router is None:
            logger.error("provider %s registered before GatewayRouter exists", _pid)
            providers[_pid] = _provider
            return
        router.register_provider(_pid, _provider, _preset)
        logger.info(
            "LLM provider registered: %s (kind=%s, base_url=%s)",
            _pid,
            provider_kind(_preset),
            provider_base_url(_preset) or "<sdk-default>",
        )

    async def _register_missing_providers() -> int:
        _added = 0
        for _preset in list(_catalog):
            _pid = str(_preset.get("id") or "")
            if not _pid or _pid in providers:
                continue
            _provider = await _build_provider(_preset)
            if _provider is None:
                continue
            _register(_pid, _provider, _preset)
            _added += 1

        for _pid in await _keyset_provider_ids():
            if not _pid or _pid in providers:
                continue
            _preset = _custom_preset(_pid)
            _base_url = provider_base_url(_preset)
            if not _base_url:
                logger.warning(
                    "custom provider %s skipped: no base_url (set it in 管理端「服务提供商」或 %s_BASE_URL)",
                    _pid,
                    _pid.upper().replace("-", "_"),
                )
                continue
            _catalog.append(_preset)
            _provider = await _build_provider(_preset)
            if _provider is None:
                continue
            _register(_pid, _provider, _preset)
            logger.info("custom LLM provider registered: %s (base_url=%s)", _pid, _base_url)
            _added += 1
        return _added

    async def _embed_for_cache(text: str) -> list[float]:
        if "openai" in providers:
            resp = await providers["openai"].embed(text, settings.embedding_model)
            return resp.embedding
        return []

    if _redis is not None:
        cache = SemanticCache(
            redis=_redis,
            embed_fn=_embed_for_cache,
            l1_capacity=settings.cache_l1_capacity,
            l2_ttl=settings.cache_l2_ttl,
            l3_ttl=settings.cache_l3_ttl,
            semantic_threshold=settings.semantic_cache_threshold,
            semantic_prefix_dims=settings.semantic_cache_prefix_dims,
        )
        budget = TokenBudget(_redis)
    else:
        cache = None
        budget = None

    model_limiter: Any = None
    if _redis is not None and (settings.gateway_model_rpm > 0 or settings.gateway_model_rps > 0):
        model_limiter = TenantRateLimiter(
            redis=_redis,
            requests_per_minute=max(0, settings.gateway_model_rpm),
            requests_per_second=max(0, settings.gateway_model_rps),
            key_prefix="ratelimit:llm",
        )
    user_model_limiter: Any = None
    if _redis is not None and (
        settings.gateway_model_user_rpm > 0 or settings.gateway_model_user_rps > 0
    ):
        user_model_limiter = TenantRateLimiter(
            redis=_redis,
            requests_per_minute=max(0, settings.gateway_model_user_rpm),
            requests_per_second=max(0, settings.gateway_model_user_rps),
            key_prefix="ratelimit:llm:user",
        )
    token_quota: Any = None
    if _redis is not None and (
        settings.gateway_model_tpm > 0 or settings.gateway_model_user_tpm > 0
    ):
        from app.gateway.token_quota import TokenQuota

        token_quota = TokenQuota(
            _redis,
            tenant_tpm=settings.gateway_model_tpm,
            user_tpm=settings.gateway_model_user_tpm,
        )

    router = GatewayRouter(
        providers=providers,
        cache=cache,
        budget=budget,
        rate_limiter=model_limiter,
        user_rate_limiter=user_model_limiter,
        token_quota=token_quota,
        gateway_url=settings.gateway_internal_url,
        internal_token=settings.internal_token,
        provider_catalog=_catalog,
        provider_refresh=_register_missing_providers,
    )
    _gateway = router

    await _register_missing_providers()
    if not providers:
        logger.warning(
            "No LLM providers configured: 目录里没有任何 provider 够格（既没有 env 密钥、keyset 里也没有 key，"
            "且没有免 key 的本地端点被显式配置）。管理端「API 密钥」保存后会自动补注册（llm:keys:changed 广播），"
            "不必重启；env 部署则设置 ANTHROPIC_API_KEY / OPENAI_API_KEY / DEEPSEEK_API_KEY / LLM_API_KEY 后重启"
        )

    try:
        routes_count = await _gateway.sync_routes()
        if routes_count > 0:
            logger.info("Tenant model routes synced: %d routes", routes_count)
    except Exception as e:
        logger.warning("Model route sync failed (non-blocking): %s", e)
    logger.info("LLM Gateway: %s providers", ", ".join(providers.keys()) or "none")

    return _start_llm_keys_watch()


def _start_deployment_extensions() -> None:
    from app.plugins.extension_registry import record_deployment_descriptors
    from app.plugins.extensions import (
        DeploymentExtensions,
        load_deployment_extensions_from_settings,
    )
    from app.tools.registry import registry as tool_registry

    deploy_extensions = DeploymentExtensions()
    deploy_report = load_deployment_extensions_from_settings(
        tool_registry, extensions=deploy_extensions
    )
    if deploy_report is not None:
        record_deployment_descriptors(deploy_report.descriptors)
        if deploy_report.ok:
            logger.info(
                "deployment extensions loaded: tools=%s",
                deploy_report.loaded_tools or "none",
            )
        else:
            logger.warning(
                "deployment extensions: %d entry(ies) rejected: %s",
                len(deploy_report.errors),
                "; ".join(deploy_report.errors),
            )
        routes = deploy_extensions.routes
        if routes:
            from app.backends.context import get_backend, set_default_backend

            set_default_backend(deploy_extensions.build_backend(get_backend()))
            logger.info("deployment backend routes mounted: %s", sorted(routes))


async def _start_redis() -> None:
    global _redis

    if not settings.redis_url:
        if not settings.degraded_mode:
            logger.error(
                "REDIS_URL not configured — refusing to start "
                "(set REDIS_URL, or DEGRADED_MODE=true for single-instance development)"
            )
            raise RuntimeError("REDIS_URL is required unless DEGRADED_MODE=true")
        logger.warning(
            "Redis URL not configured — degraded mode (session cache in-process, distributed features disabled)"
        )
        _redis = None
    else:
        _redis = aioredis.from_url(
            settings.redis_url,
            decode_responses=False,
            max_connections=settings.redis_max_connections,
        )
        try:
            await _redis.ping()
            logger.info(
                "Redis connected: %s (pool=%d)",
                settings.redis_url,
                settings.redis_max_connections,
            )
            _session_cache._redis = _redis
            logger.info("SessionStore switched to Redis backend")
        except Exception as e:
            if not settings.degraded_mode:
                logger.error(
                    "Redis unavailable — refusing to start (%s); "
                    "set DEGRADED_MODE=true only for single-instance development",
                    e,
                )
                raise RuntimeError("Redis is required but unavailable") from e
            logger.warning(
                "Redis unavailable — degraded mode (session cache in-process, distributed features disabled): %s",
                e,
            )
            _redis = None

async def _start_postgres() -> None:

    if settings.postgres_dsn:
        from app.db import ensure_tables, init_pool

        try:
            await init_pool(settings.postgres_dsn)
            await ensure_tables()
            logger.info("PostgreSQL connected and tables ensured")
        except Exception as e:
            logger.warning("PostgreSQL not available: %s", e)


async def _register_workbench_capabilities() -> None:

    from app.core.capabilities import preload_default_capabilities

    await preload_default_capabilities()


async def _start_mcp_pool() -> None:
    global _plugin_pool

    if settings.mcp_pool_enabled:
        from app.plugins.pool import MCPClientPool
        from app.plugins.store import PluginStore

        _plugin_pool = MCPClientPool(store=PluginStore(), redis=_redis)
        await _plugin_pool.start()
        logger.info("MCP plugin pool started (poll=%ds)", 25)
    else:
        _plugin_pool = None
        logger.info("MCP plugin pool disabled on this instance (mcp_pool_enabled=false)")


async def _start_subagent_governance() -> None:

    from app.subagent import registry as _subagent_registry

    _subagent_registry.start_watchdog()
    if _redis is not None:
        _subagent_registry.start_cancel_subscriber()
    else:
        logger.warning(
            "subagent cancel subscriber NOT started (no Redis): 跨实例取消不可用，"
            "本实例的子 Agent 只能靠看门狗按空闲/超时收口"
        )


async def _metrics_collector() -> None:
    from app.observability.metrics import record_process_metrics

    while True:
        try:
            record_process_metrics()
        except Exception as e:
            logger.warning(f"Failed to record process metrics: {e}")
        await asyncio.sleep(10)


def _start_process_metrics() -> Any:
    return asyncio.create_task(_metrics_collector())


def _start_harness_watch() -> Any:
    from app.agent.harness_store import listen_for_changes as _listen_harness_changes

    return asyncio.create_task(_listen_harness_changes())


def _start_storage_watch() -> Any:
    from app.media.reload import listen_for_storage_changes as _listen_storage_changes

    return asyncio.create_task(_listen_storage_changes())


def _start_knowledge_watch() -> Any:
    from app.knowledge.runtime import listen_for_changes as _listen_knowledge_changes

    return asyncio.create_task(_listen_knowledge_changes())


def _start_agent_config_watch() -> Any:
    from app.agent.runtime_config import listen_for_changes as _listen_agent_config

    task = asyncio.create_task(_listen_agent_config())
    task.add_done_callback(_log_watcher_exit("agent-config"))
    return task


def _log_watcher_exit(label: str) -> Any:

    def _cb(task: asyncio.Task[Any]) -> None:
        if task.cancelled():
            return
        exc = task.exception()
        if exc is not None:
            logger.error("%s watcher exited unexpectedly: %s", label, exc, exc_info=exc)

    return _cb


_LLM_KEYS_RECONNECT_SECONDS = 5.0


def _start_llm_keys_watch() -> Any:
    return asyncio.create_task(_listen_llm_keys_changes())


async def _listen_llm_keys_changes() -> None:
    from app.redis_client import aclose_pubsub, get_redis
    from app.redis_keys import rkey

    channel = rkey("llm:keys:changed")
    while True:
        pubsub = None
        try:
            redis = await get_redis()
            if redis is None:
                await asyncio.sleep(_LLM_KEYS_RECONNECT_SECONDS)
                continue
            pubsub = redis.pubsub()
            await pubsub.subscribe(channel)
            logger.info("llm keyset listener subscribed: %s", channel)
            async for message in pubsub.listen():
                if message.get("type") != "message":
                    continue
                if _gateway is None:
                    continue
                payload = message.get("data")
                if isinstance(payload, bytes):
                    payload = payload.decode("utf-8", errors="replace")
                await _gateway.refresh_providers(
                    force=True, reason=f"keyset-changed:{payload}"
                )
        except asyncio.CancelledError:
            raise
        except Exception as exc:  # noqa: BLE001 - 订阅断了要能自己回来
            logger.warning("llm keyset listener error, retrying: %s", exc)
            await asyncio.sleep(_LLM_KEYS_RECONNECT_SECONDS)
        finally:
            if pubsub is not None:
                try:
                    await aclose_pubsub(pubsub)
                except Exception:  # noqa: BLE001 - 关连接失败不该盖住上面的异常
                    logger.debug("llm keyset pubsub close failed", exc_info=True)


def _start_price_sync() -> Any:
    from app.pricing.sync import start_price_sync

    return asyncio.create_task(start_price_sync())


def _start_rate_limiter(app: FastAPI) -> None:
    from app.gateway.ratelimit import LocalTenantRateLimiter, TenantRateLimiter

    limiter: Any
    if _redis is not None:
        limiter = TenantRateLimiter(
            redis=_redis,
            requests_per_minute=settings.rate_limit_rpm,
            requests_per_second=settings.rate_limit_rps,
        )
    else:
        from app.observability.metrics import RATE_LIMIT_DEGRADED

        RATE_LIMIT_DEGRADED.inc()
        logger.warning(
            "Redis unavailable: falling back to in-process tenant rate limiter "
            "(single-instance semantics) — global limit is NOT enforced across replicas"
        )
        limiter = LocalTenantRateLimiter(
            requests_per_minute=settings.rate_limit_rpm,
            requests_per_second=settings.rate_limit_rps,
        )
    app.state.limiter = limiter


def _start_retention_cleaner() -> Any:
    return asyncio.create_task(_run_retention_cleaner(_redis))


async def _start_engine_registry() -> Any:
    if _redis is not None and not settings.engine_advertise_url:
        logger.warning(
            "ENGINE_ADVERTISE_URL not set: engine will not register, so run-owner "
            "affinity falls back to session hash (approvals/cancel may drift after "
            "scale-out or instance restart)"
        )
    from app.engine_registry import EngineRegistry

    registry = EngineRegistry(
        redis=_redis,
        instance_id=_get_instance_id(),
        advertise_url=settings.engine_advertise_url,
        version="3.0.0",
    )
    await registry.start()
    return registry


async def _start_instance_liveness() -> Any:
    from app.instance_liveness import InstanceLiveness

    liveness = InstanceLiveness(redis=_redis, instance_id=_get_instance_id())
    await liveness.start()
    return liveness


def _apply_hook_config() -> None:
    from app.hooks import load_hooks_config, warn_if_user_defined_enabled

    warn_if_user_defined_enabled()
    load_hooks_config()


async def _start_run_reconciler() -> Any:
    try:
        from app.agent.resume import start_reconciler

        return await start_reconciler(runner=_auto_resume_runner)
    except Exception as e:  # noqa: BLE001
        logger.warning("run reconciler failed to start: %s", e)
        return None


async def _probe_sandbox_service(url: str, token: str, *, timeout: float = 3.0) -> bool:
    from app.http_client import shared_client

    probe = f"{url.rstrip('/')}/v1/internal/exec/health"
    try:
        async with shared_client(timeout=timeout) as client:
            resp = await client.get(probe, headers={"X-Internal-Token": token})
        return resp.status_code == 200
    except Exception as exc:  # noqa: BLE001 — 不可达即"不健康"
        logger.warning("sandbox service probe failed (%s): %s", probe, exc)
        return False


def _apply_sandbox_service_branch(base: Any, *, service_healthy: bool | None = None) -> Any:
    if (settings.sandbox_backend or "local").strip().lower() != "service" or not settings.sandbox_service_url:
        return base

    if service_healthy is False:
        if settings.degraded_mode:
            logger.warning(
                "sandbox service at %s unreachable; DEGRADED_MODE=true ⇒ 回退进程内执行"
                "（隔离降级，仅限单机开发）",
                settings.sandbox_service_url,
            )
            return base
        raise RuntimeError(
            f"sandbox service at {settings.sandbox_service_url} is unreachable and "
            "DEGRADED_MODE=false. 请修好服务，或显式设 SANDBOX_BACKEND=local 退出隔离，"
            "或 DEGRADED_MODE=true 允许进程内降级（仅限单机开发）。"
        )

    from app.backends.remote_exec import RemoteExecBackend

    if not base.supports_execution():
        logger.warning(
            "SANDBOX_BACKEND=service 但默认后端不支持执行（supports_execution=false）；"
            "执行不会走服务，请检查 SANDBOX_BACKEND 与 filestore 配置"
        )
        return base

    from typing import cast

    from app.backends.protocol import ExecutingBackendProtocol

    tenants = [t.strip() for t in (settings.sandbox_service_tenants or "").split(",") if t.strip()]
    wrapped = RemoteExecBackend(
        cast(ExecutingBackendProtocol, base),
        url=settings.sandbox_service_url,
        token=settings.internal_token,
        tenants=tenants,
        max_concurrency=int(settings.sandbox_service_max_concurrency or 0),
    )
    logger.info(
        "exec backend: remote sandbox service at %s (tenants=%s)",
        settings.sandbox_service_url,
        tenants or "* (all tenants — an empty whitelist routes everyone)",
    )
    return wrapped


async def _shutdown_lifespan(
    *,
    reconciler_task: Any = None,
    metrics_task: Any = None,
    retention_task: Any = None,
    harness_task: Any = None,
    storage_task: Any = None,
    knowledge_task: Any = None,
    agent_config_task: Any = None,
    price_sync_task: Any = None,
    engine_registry: Any = None,
    liveness: Any = None,
    llm_keys_task: Any = None,
) -> None:
    global _plugin_pool

    logger.info("Shutting down...")

    if reconciler_task is not None:
        reconciler_task.cancel()
        try:
            await reconciler_task
        except asyncio.CancelledError:
            pass
        except Exception as e:  # noqa: BLE001
            logger.warning("run reconciler shutdown failed: %s", e)

    if price_sync_task is not None:
        price_sync_task.cancel()
        try:
            await price_sync_task
        except asyncio.CancelledError:
            pass
        except Exception as e:  # noqa: BLE001
            logger.warning("model price sync shutdown failed: %s", e)

    if harness_task is not None:
        harness_task.cancel()
        try:
            await harness_task
        except asyncio.CancelledError:
            pass
        except Exception as e:  # noqa: BLE001
            logger.warning("harness profile listener shutdown failed: %s", e)

    if storage_task is not None:
        storage_task.cancel()
        try:
            await storage_task
        except asyncio.CancelledError:
            pass
        except Exception as e:  # noqa: BLE001
            logger.warning("storage settings listener shutdown failed: %s", e)

    if knowledge_task is not None:
        knowledge_task.cancel()
        try:
            await knowledge_task
        except asyncio.CancelledError:
            pass
        except Exception as e:  # noqa: BLE001
            logger.warning("knowledge settings listener shutdown failed: %s", e)

    if agent_config_task is not None:
        agent_config_task.cancel()
        try:
            await agent_config_task
        except asyncio.CancelledError:
            pass
        except Exception as e:  # noqa: BLE001
            logger.warning("agent runtime config listener shutdown failed: %s", e)

    if llm_keys_task is not None:
        llm_keys_task.cancel()
        try:
            await llm_keys_task
        except asyncio.CancelledError:
            pass
        except Exception as e:  # noqa: BLE001
            logger.warning("llm keyset listener shutdown failed: %s", e)

    try:
        from app.memory.service import get_memory_service

        _mem_svc = get_memory_service()
        if _mem_svc is not None:
            await _mem_svc.stop_periodic_session_cleanup()
    except Exception as e:  # noqa: BLE001
        logger.warning("L1 session cleanup shutdown failed: %s", e)

    if _queue_worker:
        if _queue_worker_instance is not None:
            try:
                await _queue_worker_instance.stop()
            except Exception as e:  # noqa: BLE001 - 排空失败不应阻断后续关闭步骤
                logger.warning("Queue worker drain failed: %s", e)
        _queue_worker.cancel()
        try:
            await _queue_worker
        except asyncio.CancelledError:
            pass

    if metrics_task is not None:
        metrics_task.cancel()
        try:
            await metrics_task
        except asyncio.CancelledError:
            pass

    if retention_task is not None:
        retention_task.cancel()
        try:
            await retention_task
        except asyncio.CancelledError:
            pass

    from app.context.manager import wait_background_tasks

    await wait_background_tasks(timeout=10.0)

    from app.db import close_pool

    await close_pool()

    if engine_registry is not None:
        await engine_registry.stop()

    from app.subagent.line_ledger import release_instance_reservations

    await release_instance_reservations()
    if liveness is not None:
        await liveness.stop()

    if _plugin_pool:
        await _plugin_pool.stop()
        _plugin_pool = None

    if _gateway:
        try:
            await _gateway.close()
        except Exception as e:
            logger.warning("Gateway close error: %s", e)

    if _redis:
        await _redis.aclose()

    logger.info("Shutdown complete")


def _get_instance_id() -> str:
    from app.subagent.affinity import cached_instance_id

    return cached_instance_id()



_MEDIA_URL_RE = re.compile(r"(!?)\[([^\]]+)\]\(([^)]+)\)")


async def _resolve_attachments(content: str) -> str:
    if not content:
        return content

    matches = _MEDIA_URL_RE.findall(content)
    if not matches:
        return content

    from app.config import settings
    from app.http_client import shared_client
    from app.tools.ssrf import fetch_url_safe

    attachment_max_bytes = 4 << 20

    async with shared_client(timeout=settings.http_timeout_web, follow_redirects=False) as client:
        for is_image, name, url in matches:
            try:
                resp = await fetch_url_safe(client, url, max_bytes=attachment_max_bytes)
                if resp.status_code != 200:
                    continue

                content_type = resp.headers.get("content-type", "") or ""
                file_ext = name.rsplit(".", 1)[-1].lower() if "." in name else ""

                if content_type.startswith("text/") or file_ext in (
                    "txt",
                    "md",
                    "csv",
                    "json",
                    "xml",
                    "yaml",
                    "yml",
                    "py",
                    "js",
                    "ts",
                    "go",
                    "java",
                    "c",
                    "cpp",
                    "h",
                    "rs",
                    "sh",
                    "bat",
                    "ps1",
                    "sql",
                    "html",
                    "css",
                    "toml",
                    "ini",
                    "cfg",
                    "conf",
                    "log",
                ):
                    text = resp.text
                    MAX_CHARS = 8000  # noqa: N806 — 局部阈值常量，沿用大写惯例
                    snippet = text[:MAX_CHARS]
                    file_block = (
                        f"\n\n===== 附件「{name}」内容 ({(len(text))} 字符) ====\n"
                        f"{snippet}"
                    )
                    if len(text) > MAX_CHARS:
                        file_block += f"\n... (已截断，仅显示前 {MAX_CHARS} 字符)"
                    file_block += "\n===== 附件结束 ====="
                    content = content.replace(
                        f"{'!' if is_image else ''}[{name}]({url})", file_block
                    )

                elif content_type == "application/pdf" or file_ext == "pdf":
                    try:
                        from app.media.pdf_text import extract_text as extract_pdf_text

                        pdf_text = extract_pdf_text(resp.content)
                        MAX_PDF_CHARS = 8000  # noqa: N806 — 同上
                        snippet = pdf_text[:MAX_PDF_CHARS]
                        file_block = (
                            f"\n\n===== 附件「{name}」内容 (PDF, {len(pdf_text)} 字符) ====\n"
                            f"{snippet}"
                        )
                        if len(pdf_text) > MAX_PDF_CHARS:
                            file_block += (
                                f"\n... (PDF 较长，已截断前 {MAX_PDF_CHARS} 字符)"
                            )
                        file_block += "\n===== 附件结束 ====="
                        content = content.replace(
                            f"{'!' if is_image else ''}[{name}]({url})", file_block
                        )
                    except Exception:
                        pass

                elif content_type.startswith("image/"):
                    content = content.replace(
                        f"![{name}]({url})",
                        f"![{name}]({url})\n[图片附件：{name}]",
                    )

                else:
                    try:
                        text = resp.text
                        if text and len(text) > 20:
                            MAX_CHARS = 4000  # noqa: N806 — 同上
                            snippet = text[:MAX_CHARS]
                            file_block = (
                                f"\n\n===== 附件「{name}」内容 ====\n" f"{snippet}"
                            )
                            if len(text) > MAX_CHARS:
                                file_block += "\n... (已截断)"
                            file_block += "\n===== 附件结束 ====="
                            content = content.replace(f"[{name}]({url})", file_block)
                    except Exception:
                        pass

            except Exception as e:
                logger.warning("解析附件失败: %s — %s", url, e)
                continue

    return content


def _setup_middleware(app: FastAPI, redis: aioredis.Redis, limiter: Any) -> None:
    from app.middleware.auth import AuthMiddleware
    from app.middleware.error_handler import ErrorHandlerMiddleware
    from app.middleware.metrics import MetricsMiddleware
    from app.middleware.rate_limit import RateLimitMiddleware
    from app.middleware.request_context import RequestContextMiddleware

    app.add_middleware(ErrorHandlerMiddleware)
    app.add_middleware(MetricsMiddleware)
    app.add_middleware(RateLimitMiddleware, limiter=limiter)
    app.add_middleware(
        AuthMiddleware,
        redis_client=redis,
        jwt_secret=settings.jwt_secret,
        internal_token=settings.internal_token,
    )
    app.add_middleware(RequestContextMiddleware)
    from app.observability.trace_context import TraceHeaderMiddleware

    app.add_middleware(TraceHeaderMiddleware)
    from app.idle_shutdown import IdleTrackingMiddleware

    app.add_middleware(IdleTrackingMiddleware)


def _setup_routes(app: FastAPI) -> None:
    import time as _time


    @app.get("/healthz")
    async def healthz() -> dict[str, Any]:
        return {"status": "ok"}

    @app.get("/metrics")
    async def metrics() -> Response:
        from fastapi import Response
        from prometheus_client import CONTENT_TYPE_LATEST, generate_latest

        return Response(content=generate_latest(), media_type=CONTENT_TYPE_LATEST)

    @app.get("/readyz")
    async def readyz() -> Any:
        if _redis is None:
            return JSONResponse(
                {"status": "not_ready", "reason": "redis not available"},
                status_code=503,
            )
        try:
            await _redis.ping()
        except Exception:
            return JSONResponse(
                {"status": "not_ready", "reason": "redis ping failed"}, status_code=503
            )

        from app.config import settings as _settings

        if _settings.postgres_dsn:
            try:
                from app import db as _db

                pool = _db.get_pool()
                await asyncio.wait_for(pool.fetchval("SELECT 1"), timeout=2.0)
            except Exception as exc:  # noqa: BLE001 - 就绪探测只回答布尔
                return JSONResponse(
                    {"status": "not_ready", "reason": f"postgres unavailable: {type(exc).__name__}"},
                    status_code=503,
                )

        return {"status": "ready"}

    @app.get("/info")
    async def info() -> dict[str, Any]:
        from app.observability.metrics import get_active_requests, get_process_resources

        cpu_percent, memory_mb = get_process_resources()
        return {
            "version": "3.0.0",
            "instance_id": _get_instance_id(),
            "uptime_seconds": int(_time.monotonic() - _start_time),
            "active_tasks": get_active_requests(),
            "cpu_percent": round(cpu_percent, 2),
            "memory_mb": round(memory_mb, 2),
            "gateway": _gateway.stats() if _gateway else None,
        }

    @app.get("/healthz/providers")
    async def healthz_providers() -> Any:
        if _gateway is None:
            return JSONResponse(
                {"status": "not_ready", "reason": "gateway not initialized"},
                status_code=503,
            )
        try:
            provider_health = await _gateway.health_check()
            all_ok = all(v["status"] == "ok" for v in provider_health.values())
            status = "ok" if all_ok else "degraded"
            return {"status": status, "providers": provider_health}
        except Exception as e:
            return JSONResponse(
                {"status": "error", "message": str(e)}, status_code=500
            )

    app.post("/v1/agent/submit")(agent_submit)
    app.post("/v1/agent/approval")(agent_approval)
    app.post("/v1/agent/interrupt")(agent_interrupt)
    app.post("/v1/agent/steer")(agent_steer)
    app.post("/v1/agent/answer")(agent_answer)

    @app.post("/v1/gateway/sync-routes")
    async def gateway_sync_routes() -> Any:
        if _gateway is None:
            return JSONResponse(
                {"status": "error", "message": "gateway not initialized"},
                status_code=503,
            )
        try:
            count = await _gateway.sync_routes()
            return {"status": "ok", "routes_synced": count}
        except Exception as e:
            return JSONResponse(
                {"status": "error", "message": str(e)}, status_code=500
            )

    @app.post("/v1/gateway/reset-breaker")
    async def gateway_reset_breaker(request: Request) -> Any:
        if _gateway is None:
            return JSONResponse(
                {"status": "error", "message": "gateway not initialized"},
                status_code=503,
            )
        try:
            body = await request.json()
            provider = body.get("provider", "")
            if not provider:
                return JSONResponse(
                    {"status": "error", "message": "provider is required"},
                    status_code=400,
                )
            ok = await _gateway.reset_breaker(provider)
            if not ok:
                return JSONResponse(
                    {"status": "error", "message": f"provider '{provider}' not found"},
                    status_code=404,
                )
            return {"status": "ok", "provider": provider}
        except Exception as e:
            return JSONResponse(
                {"status": "error", "message": str(e)}, status_code=500
            )

    from app.api import api_router

    app.include_router(api_router)





def _event_payload(event: Any) -> dict[str, Any]:
    return {
        "type": event.type,
        "content": event.content or event.error,
        "id": event.tool_call_id,
        "name": event.tool_name,
        "arguments": event.tool_arguments,
        "options": event.options,
        "input_tokens": event.input_tokens,
        "output_tokens": event.output_tokens,
        "cached_tokens": event.cached_tokens,
        "model": event.model,
        "budget": event.budget,
        "context": event.context,
        "cache": event.cache,
        "verification": event.verification,
        "revision": event.revision,
        "duration_ms": event.duration_ms,
    }


async def _inject_subagent_reports(task: Any) -> None:
    try:
        from app.agent.runtime_types import AgentTask
        from app.subagent.reporting import consume_pending_reports, format_reports
        from app.tools.context import to_tenant_int

        if not isinstance(task, AgentTask):
            logger.debug(
                "subagent reports: task is %s, not AgentTask; skipped",
                type(task).__name__,
            )
            return

        reports = await consume_pending_reports(
            session_id=getattr(task, "session_id", "") or "",
            tenant_id=to_tenant_int(getattr(task, "tenant_id", 0)),
            user_id=getattr(task, "user_id", "") or "",
        )
        if not reports:
            return
        block = format_reports(reports)
        if not block:
            logger.warning(
                "subagent reports: %d item(s) rendered to an empty block; skipped",
                len(reports),
            )
            return
        current = task.report_context
        task.report_context = f"{current}\n\n{block}" if current else block
        logger.info(
            "subagent reports queued: session=%s count=%d",
            task.session_id, len(reports),
        )
    except Exception as exc:  # noqa: BLE001 - 注入失败不阻断对话
        logger.warning("subagent reports injection failed: %s", str(exc)[:160])


async def agent_submit(
    request: Request,
    gateway: Any = Depends(get_gateway),
) -> Any:
    import json

    body = await request.json()

    detach_on_cancel = body.get("detach_on_cancel", True)
    if not isinstance(detach_on_cancel, bool):
        detach_on_cancel = True

    import app.tools  # noqa: F401
    from app.agent.runtime import AgentRuntime, AgentTask


    raw_content = body.get("content", "")
    resolved_content = await _resolve_attachments(raw_content)
    body["content"] = resolved_content

    gw_user = request.headers.get("x-user-id", "")

    task = AgentTask(
        id=f"submit_{int(time.time())}",
        tenant_id=body.get("tenant_id", ""),
        user_id=gw_user or body.get("user_id", ""),
        session_id=body.get("session_id", ""),
        content=body.get("content", ""),
        turn_id=str(body.get("turn_id", "") or ""),
        history=body.get("history", []),
        max_turns=max(
            1, min(body.get("max_turns") or settings.max_turns, settings.max_turns)
        ),
        workbench_context=body.get("context") or {},
        attachments=body.get("attachments") or [],
    )

    workbench_context = body.get("context") or {}
    agent_conf = workbench_context.get("agent") if isinstance(workbench_context.get("agent"), dict) else None
    if agent_conf:
        if agent_conf.get("system_prompt"):
            task.system_prompt = str(agent_conf["system_prompt"])
        max_turns_override = agent_conf.get("max_turns")
        if isinstance(max_turns_override, (int, float)) and max_turns_override > 0:
            task.max_turns = max(1, min(int(max_turns_override), settings.max_turns))
        agent_tools = agent_conf.get("tools")
        if isinstance(agent_tools, list):
            task.tools = [t for t in agent_tools if isinstance(t, dict)]
        experts = agent_conf.get("experts")
        if isinstance(experts, list):
            roster = [
                f"- {item.get('name')}：{item.get('description') or '（无描述）'}"
                for item in experts
                if isinstance(item, dict) and item.get("name")
            ]
            if roster:
                task.system_prompt = (
                    f"{task.system_prompt}\n\n## 可委派的专家\n"
                    "需要时用 subagent 工具并指定 expert 参数向下列专家请教：\n"
                    + "\n".join(roster)
                )

    llm_config = body.get("llm_config", {}) or {}
    if agent_conf and agent_conf.get("model"):
        llm_config["model"] = str(agent_conf["model"])
    if agent_conf:
        agent_temperature = agent_conf.get("temperature")
        if isinstance(agent_temperature, (int, float)) and agent_temperature > 0:
            llm_config["temperature"] = float(agent_temperature)
    if llm_config.get("deep_reasoning"):
        reasoning_note = (
            "First output your reasoning process inside "
            "[thinking]...[/thinking] tags, then output your final concise answer.\n"
            "Example: [thinking]I need to analyze...[/thinking]The answer is..."
        )
        task.system_prompt = (
            f"{task.system_prompt}\n\n{reasoning_note}"
            if task.system_prompt
            else f"You are Chiron. {reasoning_note}"
        )
        if "max_tokens" not in llm_config:
            llm_config["max_tokens"] = 8192
        task.llm_config = llm_config
    else:
        if not task.system_prompt:
            task.system_prompt = (
                "You are Chiron. Reply briefly in Chinese. "
                "When the user says 'this code' / '这段代码' / '上面的代码', they mean "
                "the code you generated in previous turns of this conversation — use it "
                "directly, don't ask them to re-paste it. "
                "You can save files with the write_file tool. "
                "When the user says '媒体库' / 'media library', they mean the "
                "media directory inside your sandbox workspace (create it with "
                "mkdir if needed); you only have access to your own sandbox "
                "workspace — never use absolute paths or try to access "
                "directories outside it (they are blocked). "
                "Code or text files can be saved there too — just save the file, "
                "don't refuse because it isn't an image/video/audio."
            )
        task.llm_config = llm_config

    await _inject_subagent_reports(task)

    mode = body.get("mode") or llm_config.get("mode")
    if mode:
        task.llm_config = {**task.llm_config, "mode": mode}

    from app.memory.service import get_service as get_memory_service

    runtime = AgentRuntime(
        gateway=gateway,
        session_store=_session_cache,
        memory=get_memory_service(),
    )
    session_id = task.session_id
    run_lease = None
    run_generation = 1
    if session_id:
        import uuid

        from app.run_registry import RunLease

        run_token = uuid.uuid4().hex
        _previous = _ACTIVE_RUNTIMES.get(session_id)
        if _previous and _previous[2] != run_token:
            logger.warning(
                "replacing active runtime for session %s (previous token %s, new %s)",
                session_id, _previous[2][:8], run_token[:8],
            )
        _ACTIVE_RUNTIMES[session_id] = (runtime, task.user_id, run_token)
        crash_forensics.set_active_run(session_id, run_token)
        crash_forensics.record_event("run-start", session=session_id)
        task.run_token = run_token
        run_lease = RunLease(
            _redis,
            session_id,
            _get_instance_id(),
            run_token,
            owner_uid=task.user_id or "",
            url=settings.engine_advertise_url,
        )

    async def event_generator() -> AsyncIterator[Any]:
        total_in = 0
        total_out = 0
        started = time.monotonic()

        from app.agent.event_sink import EventSink
        from app.tools.context import set_tool_context

        sink = EventSink(session_id=getattr(task, "session_id", "") or "")
        set_tool_context(event_sink=sink)
        merged: asyncio.Queue[Any] = asyncio.Queue(maxsize=1024)

        async def _pump_runtime() -> None:
            try:
                async for ev in runtime.run(task):
                    await merged.put(("runtime", ev))
            finally:
                if str((task.workbench_context or {}).get("workspace_mode") or "none").lower() == "shadow":
                    project = (task.workbench_context or {}).get("project_locator") or {}
                    pid = project.get("id") if isinstance(project, dict) else ""
                    if pid:
                        from app.shadow.manager import release_turn

                        release_turn(str(pid), getattr(task, "session_id", "") or "")
                await merged.put(("eof", None))

        def _frame(payload: dict[str, Any]) -> str:
            return f"data: {json.dumps(payload, ensure_ascii=False)}\n\n"

        runtime_cache = None
        try:
            from app.subagent.runtime_cache import get_runtime_cache

            runtime_cache = await get_runtime_cache()
        except Exception as cache_err:  # noqa: BLE001 - 缓存不可用不影响主流程
            logger.debug("subagent runtime cache unavailable: %s", cache_err)
        cache_tenant = getattr(task, "tenant_id", "") or "default"

        from app.subagent import registry as subagent_registry

        async def _persist_subagent_event(payload: Any) -> None:
            run_id = payload.get("run_id") or ""
            if run_id:
                subagent_registry.touch(run_id)
            if runtime_cache is not None:
                if run_id:
                    await runtime_cache.push_event(run_id=run_id,
                                                   tenant=cache_tenant, payload=payload)
                await runtime_cache.publish_live_event(payload={**payload, "event_id": uuid.uuid4().hex})

        sink.attach_persistent(_persist_subagent_event)

        async def _sink_frames() -> AsyncIterator[str]:
            for sub_event in sink.drain():
                yield _frame(sub_event.to_payload())

        pump: asyncio.Task[Any] | None = None
        context_token = None

        detached = False

        def _spawn_detached_finisher() -> None:

            async def _finish() -> None:
                in_tokens = 0
                out_tokens = 0
                try:
                    while True:
                        try:
                            kind, event = merged.get_nowait()
                        except asyncio.QueueEmpty:
                            if pump is None or pump.done():
                                break
                            await asyncio.wait({pump}, timeout=0.1)
                            continue
                        if kind == "eof":
                            break
                        if getattr(event, "input_tokens", 0):
                            in_tokens += event.input_tokens
                        if getattr(event, "output_tokens", 0):
                            out_tokens += event.output_tokens
                except Exception as drain_err:  # noqa: BLE001 - 后台收尾失败不能外抛
                    logger.debug("detached turn drain failed: %s", drain_err)
                finally:
                    if session_id:
                        try:
                            from app.event_bus import emit_agent_complete

                            await emit_agent_complete(
                                session_id, task.user_id or "", task.tenant_id or 0,
                                tokens_used=in_tokens + out_tokens,
                                duration_ms=int((time.monotonic() - started) * 1000),
                            )
                        except Exception as wh_err:  # noqa: BLE001
                            logger.debug("agent webhook emit failed: %s", wh_err)
                    if run_lease is not None:
                        try:
                            await run_lease.stop()
                        except Exception as lease_err:  # noqa: BLE001
                            logger.debug("run lease stop failed: %s", lease_err)
                    if session_id:
                        _drop_active_runtime(session_id, run_token)
                        crash_forensics.clear_active_run(session_id)
                        from app.run_registry import clear_active_token

                        clear_active_token(session_id, run_token)

            bg = asyncio.create_task(_finish())
            _BACKGROUND_TURNS.add(bg)
            bg.add_done_callback(_BACKGROUND_TURNS.discard)

        try:
            if run_lease is not None:
                if not await run_lease.start():
                    raise RuntimeError("run ownership replaced before start")
                from app.agent import checkpoint as checkpoint_mod

                _claimed = await checkpoint_mod.claim_new(
                    tenant_id=task.tenant_id or 0, session_id=session_id,
                    run_token=run_token, generation=run_generation,
                )
                if not _claimed:
                    from app import run_registry as _run_registry

                    _existing = await checkpoint_mod.active_row(
                        tenant_id=task.tenant_id or 0, session_id=session_id
                    )
                    if _existing and not _run_registry.is_active_token(
                        session_id, _existing["run_token"]
                    ):
                        _claimed = await checkpoint_mod.adopt(
                            tenant_id=task.tenant_id or 0,
                            session_id=session_id,
                            expected_run_token=_existing["run_token"],
                            expected_generation=_existing["generation"],
                            new_run_token=run_token,
                            new_generation=run_generation,
                        )
                        if _claimed:
                            logger.warning(
                                "adopted stale run row for session %s "
                                "(status=%s, previous token %s) — 上一轮没有画句号",
                                session_id,
                                _existing["status"],
                                _existing["run_token"][:8],
                            )
                if not _claimed:
                    raise RuntimeError(
                        "another run is active for this session (or the run store is unavailable)"
                    )
                context_token = activate_run_fence(run_lease.fence)
            assert pump is None
            pump = asyncio.create_task(_pump_runtime())
            terminal_seen = False
            while True:
                async for frame in _sink_frames():
                    yield frame
                try:
                    kind, event = merged.get_nowait()
                except asyncio.QueueEmpty:
                    await asyncio.wait({pump}, timeout=0.1)
                    async for frame in _sink_frames():
                        yield frame
                    try:
                        kind, event = merged.get_nowait()
                    except asyncio.QueueEmpty:
                        continue
                if kind == "eof":
                    break
                if event.input_tokens:
                    total_in += event.input_tokens
                if event.output_tokens:
                    total_out += event.output_tokens
                if getattr(event, "type", "") in ("done", "error", "cancelled"):
                    terminal_seen = True
                yield _frame(_event_payload(event))
            if not terminal_seen:
                logger.warning(
                    "stream ended without a terminal event (session=%s); synthesizing",
                    session_id,
                )
                yield _frame(
                    {
                        "type": "done",
                        "error": "terminal_missing",
                        "content": "",
                        "session_id": session_id,
                    }
                )
            async for frame in _sink_frames():
                yield frame
            if session_id:
                try:
                    from app.event_bus import emit_agent_complete

                    await emit_agent_complete(
                        session_id, task.user_id or "", task.tenant_id or 0,
                        tokens_used=total_in + total_out,
                        duration_ms=int((time.monotonic() - started) * 1000),
                    )
                except Exception as wh_err:  # noqa: BLE001
                    logger.debug("agent webhook emit failed: %s", wh_err)
        except asyncio.CancelledError:
            if not detach_on_cancel:
                logger.info(
                    "Agent submit cancelled by gateway (turn deadline/stop) → aborting turn",
                    extra={"session_id": session_id},
                )
                raise
            detached = True
            logger.info(
                "Agent submit stream cancelled (client disconnected) → turn keeps running in background",
                extra={"session_id": session_id},
            )
            active = 0
            if session_id:
                try:
                    from app.subagent import registry as subagent_registry

                    active = len(subagent_registry.list_active(session_id))
                except Exception as exc:  # noqa: BLE001 - 诊断失败不影响取消语义
                    logger.debug("list_active on parent cancel failed: %s", str(exc)[:160])
            if active:
                logger.info(
                    "parent turn ended without explicit stop → %d background subagent run(s) keep "
                    "running; the gateway stops them only on an explicit user stop",
                    active,
                )
            raise
        except Exception as e:
            logger.error("Agent submit error: %s", e)
            yield f"data: {json.dumps({'type': 'error', 'content': str(e)})}\n\n"
            if session_id:
                try:
                    from app.event_bus import emit_agent_error

                    await emit_agent_error(
                        session_id, task.user_id or "", task.tenant_id or 0,
                        error=str(e),
                        tokens_used=total_in + total_out,
                        duration_ms=int((time.monotonic() - started) * 1000),
                    )
                except Exception as wh_err:  # noqa: BLE001
                    logger.debug("agent webhook emit failed: %s", wh_err)
        finally:
            if detached:
                _spawn_detached_finisher()
            else:
                if pump is not None:
                    pump.cancel()
                    try:
                        await pump
                    except asyncio.CancelledError:
                        pass
                    except Exception as pump_err:  # noqa: BLE001
                        logger.debug("runtime pump cleanup failed: %s", pump_err)
                if run_lease is not None:
                    await run_lease.stop()
                if session_id:
                    _drop_active_runtime(session_id, run_token)
                    crash_forensics.clear_active_run(session_id)
                    from app.run_registry import clear_active_token

                    clear_active_token(session_id, run_token)
            if context_token is not None:
                deactivate_run_fence(context_token)

    from app.run_gate import instance_run_gate

    gate = instance_run_gate()
    if not gate.try_acquire():
        return JSONResponse(
            status_code=429,
            content={
                "code": "engine_busy",
                "detail": "engine concurrency limit reached",
                "limit": gate.limit,
            },
            headers={"Retry-After": "2"},
        )

    async def _guarded_stream() -> AsyncIterator[str]:
        try:
            async for chunk in event_generator():
                yield chunk
        finally:
            gate.release()

    return StreamingResponse(
        _guarded_stream(),
        media_type="text/event-stream",
        headers={"Cache-Control": "no-cache", "X-Accel-Buffering": "no"},
    )


async def agent_approval(
    request: Request,
) -> Any:
    body = await request.json()
    session_id = body.get("session_id", "")
    tool_call_id = body.get("tool_call_id", "")
    from app.agent.runtime import parse_approval_payload

    decision = parse_approval_payload(
        approved=body.get("approved"),
        decision=body.get("decision", ""),
        arguments=body.get("arguments", ""),
        reason=body.get("reason", ""),
    )
    if isinstance(decision, str):
        return {"ok": False, "error": decision}
    entry = _ACTIVE_RUNTIMES.get(session_id)
    if entry is None:
        from app.run_registry import owner_of

        owner = await owner_of(_redis, session_id)
        if owner and owner.get("instance_id"):
            logger.warning(
                "approval rejected: run owned by another instance (session=%s owner=%s self=%s)",
                session_id,
                owner.get("instance_id"),
                _get_instance_id(),
            )
            return {
                "ok": False,
                "error": "run owned by another engine instance",
                "owner_instance_id": owner.get("instance_id"),
            }
        return {"ok": False, "error": "no active agent for this session"}

    runtime, owner_uid, run_token = entry
    caller = request.headers.get("x-user-id", "") or body.get("user_id", "")
    if owner_uid and caller and owner_uid != caller:
        logger.warning(
            "approval rejected: caller %s != owner %s (session=%s)",
            caller,
            owner_uid,
            session_id,
        )
        return {"ok": False, "error": "not session owner"}
    given_token = body.get("run_token") or request.headers.get("x-run-token", "")
    if given_token and given_token != run_token:
        logger.warning(
            "approval rejected: stale run token (session=%s given=%.8s expected=%.8s)",
            session_id,
            given_token,
            run_token,
        )
        return {"ok": False, "error": "stale run token"}
    resolved = await runtime.submit_approval(tool_call_id, decision, owner_uid)
    return {"ok": resolved, "decision": decision.decision}


async def _authorize_run_input(
    session_id: str, caller: str, given_token: str
) -> str:
    entry = _ACTIVE_RUNTIMES.get(session_id)
    if entry is not None:
        _, owner_uid, run_token = entry
        if owner_uid and caller and owner_uid != caller:
            logger.warning(
                "run input rejected: caller %s != owner %s (session=%s)",
                caller,
                owner_uid,
                session_id,
            )
            return "not session owner"
        if given_token and given_token != run_token:
            return "stale run token"
        return ""

    from app.run_registry import owner_of

    owner = await owner_of(_redis, session_id)
    if owner is None:
        return "no active agent for this session"
    owner_uid = str(owner.get("owner_uid") or "")
    if owner_uid and caller and owner_uid != caller:
        return "not session owner"
    expected = str(owner.get("run_token") or "")
    if given_token and expected and given_token != expected:
        return "stale run token"
    return ""


async def agent_steer(request: Request) -> Any:
    body = await request.json()
    session_id = body.get("session_id", "")
    if not session_id:
        return {"ok": False, "error": "session_id is required"}

    caller = request.headers.get("x-user-id", "") or body.get("user_id", "")
    given_token = body.get("run_token") or request.headers.get("x-run-token", "")

    err = await _authorize_run_input(session_id, caller, given_token)
    if err:
        return {"ok": False, "error": err}

    from app.agent.steer import push_steer

    ok, reason = await push_steer(
        session_id,
        str(body.get("text") or ""),
        source=str(body.get("source") or "user"),
        redis=_redis,
    )
    if not ok:
        return {"ok": False, "error": reason}
    logger.info("Steer accepted (session=%s caller=%s delivery=%s)", session_id, caller, reason or "shared")
    return {"ok": True, "session_id": session_id, "delivery": reason or "shared"}


async def agent_interrupt(
    request: Request,
) -> Any:
    body = await request.json()
    session_id = body.get("session_id", "")
    if not session_id:
        return {"ok": False, "error": "session_id is required"}

    caller = request.headers.get("x-user-id", "") or body.get("user_id", "")
    given_token = body.get("run_token") or request.headers.get("x-run-token", "")

    entry = _ACTIVE_RUNTIMES.get(session_id)
    if entry is not None:
        _, owner_uid, run_token = entry
        if owner_uid and caller and owner_uid != caller:
            logger.warning(
                "interrupt rejected: caller %s != owner %s (session=%s)",
                caller,
                owner_uid,
                session_id,
            )
            return {"ok": False, "error": "not session owner"}
        if given_token and given_token != run_token:
            return {"ok": False, "error": "stale run token"}
    else:
        from app.run_registry import owner_of

        owner = await owner_of(_redis, session_id)
        if owner is None:
            return {"ok": False, "error": "no active agent for this session"}
        owner_uid = str(owner.get("owner_uid") or "")
        if owner_uid and caller and owner_uid != caller:
            return {"ok": False, "error": "not session owner"}
        expected = str(owner.get("run_token") or "")
        if given_token and expected and given_token != expected:
            return {"ok": False, "error": "stale run token"}

    from app.agent.interrupt import request_interrupt
    from app.run_registry import owner_of, resolve_run_fence

    redis_ok = await request_interrupt(session_id, redis=_redis)
    if not redis_ok:
        owner = await owner_of(_redis, session_id)
        if owner is not None:
            fence = resolve_run_fence(
                str(owner.get("run_token") or ""), int(owner.get("generation") or 0)
            )
            if fence is not None:
                redis_ok = await request_interrupt(
                    session_id, redis=_redis, run_token=fence.run_token,
                    generation=fence.generation,
                )
    logger.info(
        "Interrupt requested (session=%s caller=%s redis=%s)",
        session_id,
        caller,
        redis_ok,
    )
    return {"ok": True, "session_id": session_id, "redis": redis_ok}


async def agent_answer(
    request: Request,
) -> Any:
    body = await request.json()
    session_id = body.get("session_id", "")
    tool_call_id = body.get("tool_call_id", "")
    answer = str(body.get("answer", ""))
    if body.get("declined"):
        from app.agent.runtime import ASK_DECLINED

        answer = ASK_DECLINED
    elif not answer.strip():
        return {"ok": False, "error": "answer is required"}
    entry = _ACTIVE_RUNTIMES.get(session_id)
    if entry is None:
        from app.run_registry import owner_of

        owner = await owner_of(_redis, session_id)
        if owner and owner.get("instance_id"):
            logger.warning(
                "answer rejected: run owned by another instance (session=%s owner=%s self=%s)",
                session_id,
                owner.get("instance_id"),
                _get_instance_id(),
            )
            return {
                "ok": False,
                "error": "run owned by another engine instance",
                "owner_instance_id": owner.get("instance_id"),
            }
        return {"ok": False, "error": "no active agent for this session"}

    runtime, owner_uid, run_token = entry
    caller = request.headers.get("x-user-id", "") or body.get("user_id", "")
    if owner_uid and caller and owner_uid != caller:
        logger.warning(
            "answer rejected: caller %s != owner %s (session=%s)",
            caller,
            owner_uid,
            session_id,
        )
        return {"ok": False, "error": "not session owner"}
    given_token = body.get("run_token") or request.headers.get("x-run-token", "")
    if given_token and given_token != run_token:
        logger.warning(
            "answer rejected: stale run token (session=%s given=%.8s expected=%.8s)",
            session_id,
            given_token,
            run_token,
        )
        return {"ok": False, "error": "stale run token"}
    resolved = await runtime.submit_answer(tool_call_id, answer)
    return {"ok": resolved}


async def _run_retention_cleaner(redis: aioredis.Redis | None = None) -> None:
    import os as _os

    from app.redis_keys import rkey

    days = int(_os.getenv("TASK_IDEMPOTENCY_RETENTION_DAYS", "30") or 30)
    hours = int(_os.getenv("RETENTION_INTERVAL_HOURS", "6") or 6)
    lock_key = rkey("retention:lock:idempotency")
    lock_ttl = 1800
    from app.queue.idempotency import purge_older_than

    logger.info(
        "idempotency retention cleaner started (days=%d, interval=%dh)", days, hours
    )
    while True:
        try:
            await asyncio.sleep(hours * 3600)
            if redis is not None:
                try:
                    got = await redis.set(lock_key, "1", nx=True, ex=lock_ttl)
                except Exception as lock_err:  # noqa: BLE001 - Redis 抖动：跳过本轮
                    logger.warning(
                        "idempotency retention lock failed, skipping: %s", lock_err
                    )
                    continue
                if not got:
                    logger.debug(
                        "idempotency retention skipped: another instance holds the lock"
                    )
                    continue
            removed = await purge_older_than(days)
            if removed:
                logger.info(
                    "task_idempotency retention: removed %d rows (>%dd)", removed, days
                )
        except asyncio.CancelledError:
            logger.info("idempotency retention cleaner stopped")
            return
        except Exception as e:  # noqa: BLE001 - 清理失败不影响主链路
            logger.warning("idempotency retention failed: %s", e)


async def _run_queue_worker(redis: aioredis.Redis, gateway: Any = None) -> None:
    global _queue_worker_instance
    from app.memory.service import get_service as get_memory_service
    from app.queue.worker import QueueWorker


    worker = QueueWorker(
        redis=redis,
        concurrency=settings.queue_worker_concurrency,
        gateway=gateway,
        memory_service=get_memory_service(),
        global_concurrency=settings.queue_worker_global_concurrency,
    )
    _queue_worker_instance = worker
    try:
        await worker.start()
    finally:
        if _queue_worker_instance is worker:
            _queue_worker_instance = None
            await worker.stop()
        from app.subagent import registry as subagent_registry

        await subagent_registry.stop()


def main() -> None:
    crash_forensics.install()
    crash_forensics.record_event("engine-main", port=settings.http_port)
    uvicorn.run(
        "app.main:create_app",
        factory=True,
        host=settings.http_host,
        port=settings.http_port,
        log_level="warning",
        access_log=False,
    )


def create_app() -> FastAPI:
    crash_forensics.install()
    from app.config import settings as _settings

    docs_enabled = bool(getattr(_settings, "docs_enabled", False))
    app = FastAPI(
        title="Chiron Python AI Engine",
        version="3.0.0",
        lifespan=lifespan,
        docs_url="/docs" if docs_enabled else None,
        redoc_url="/redoc" if docs_enabled else None,
        openapi_url="/openapi.json" if docs_enabled else None,
    )
    _setup_middleware_early(app)
    _setup_routes(app)
    return app


def _setup_middleware_early(app: FastAPI) -> None:
    from opentelemetry import trace
    from opentelemetry.propagate import extract

    from app.middleware.error_handler import ErrorHandlerMiddleware
    from app.middleware.metrics import MetricsMiddleware
    from app.middleware.privacy_middleware import PrivacyModeMiddleware
    from app.middleware.request_context import RequestContextMiddleware

    @app.middleware("http")
    async def trace_context_middleware(request: Request, call_next: Any) -> Any:
        carrier = dict(request.headers)
        ctx = extract(carrier)

        tracer = trace.get_tracer(__name__)
        span = tracer.start_span(
            request.url.path,
            context=ctx,
            kind=trace.SpanKind.SERVER,
        )

        try:
            response = await call_next(request)
            span.set_status(trace.Status(trace.StatusCode.OK))
            return response
        except Exception as e:
            span.set_status(trace.Status(trace.StatusCode.ERROR, str(e)))
            raise
        finally:
            span.end()

    app.add_middleware(ErrorHandlerMiddleware)
    app.add_middleware(MetricsMiddleware)

    from app.config import settings as _settings
    from app.middleware.auth import AuthMiddleware

    app.add_middleware(
        AuthMiddleware,
        internal_token=_settings.internal_token,
        jwt_secret=_settings.jwt_secret,
    )
    app.add_middleware(RequestContextMiddleware)
    from app.observability.trace_context import TraceHeaderMiddleware

    app.add_middleware(TraceHeaderMiddleware)
    app.add_middleware(PrivacyModeMiddleware)

    from app.chaos.injector import ChaosInjectionMiddleware

    app.add_middleware(ChaosInjectionMiddleware)


if __name__ == "__main__":
    crash_forensics.install()
    crash_forensics.run_guarded(main)
