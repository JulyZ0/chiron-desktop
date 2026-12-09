from __future__ import annotations

from app.knowledge import settings_store
from app.knowledge.errors import KnowledgeError
from app.knowledge.providers.base import (
    STATUS_DISABLED,
    STATUS_ERROR,
    HealthResult,
    KnowledgeProvider,
    is_known_provider,
)
from app.knowledge.remote import RemoteProvider
from app.knowledge.settings_store import UserKnowledgeSettings


def build_provider(
    name: str, *, cloud_api_key: str = "", folder_id: str = "", user_folder_id: str = ""
) -> KnowledgeProvider:
    if not is_known_provider(name):
        raise KnowledgeError(f"unknown knowledge provider: {name!r}")
    return RemoteProvider(
        mode=name,
        api_key=cloud_api_key,
        folder_id=folder_id,
        user_folder_id=user_folder_id,
    )


async def resolve_for_user(
    user_id: str, *, folder_id: str = ""
) -> tuple[KnowledgeProvider | None, UserKnowledgeSettings | None, HealthResult]:
    if not user_id:
        return None, None, HealthResult(False, STATUS_DISABLED, "缺少用户身份")

    user_settings = await settings_store.load(user_id)

    provider_name = settings_store.effective_provider_name(user_settings)
    if not provider_name:
        detail = (
            "尚未选择知识库 provider，且未检测到内置检索服务（KNOWLEDGE_SERVICE_URL 未配置）"
            if user_settings is None
            else "知识库 provider 为空，且未检测到内置检索服务（KNOWLEDGE_SERVICE_URL 未配置）"
        )
        return None, user_settings, HealthResult(False, STATUS_DISABLED, detail)
    if user_settings is None:
        user_settings = settings_store.UserKnowledgeSettings(
            user_id=user_id, tenant_id=0, provider=provider_name
        )

    try:
        provider = build_provider(
            provider_name,
            cloud_api_key=user_settings.cloud_api_key,
            folder_id=folder_id,
            user_folder_id=user_settings.cloud_folder_id,
        )
    except Exception as exc:  # noqa: BLE001 — 构造失败按"不可用"上报，不 500
        return None, user_settings, HealthResult(False, STATUS_ERROR, str(exc))

    try:
        health = provider.health()
    except Exception as exc:  # noqa: BLE001 — health 约定不抛，这里兜底
        health = HealthResult(False, STATUS_ERROR, f"健康检查异常: {exc}")
    return provider, user_settings, health


def selfhosted_health() -> HealthResult:
    try:
        provider: KnowledgeProvider = build_provider("selfhosted")
    except Exception as exc:  # noqa: BLE001
        return HealthResult(False, STATUS_ERROR, str(exc))
    return provider.health()
