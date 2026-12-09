from __future__ import annotations

import logging
from dataclasses import dataclass
from typing import Any

from app.config import settings
from app.knowledge import crypto
from app.knowledge.errors import KnowledgeError, ProviderUnavailableError
from app.knowledge.providers.base import (
    PROVIDER_CLOUD,
    PROVIDER_SELFHOSTED,
    STATUS_DISABLED,
    STATUS_ERROR,
    is_known_provider,
)
from app.tools.context import to_tenant_int

logger = logging.getLogger(__name__)


def builtin_service_url() -> str:
    return str(getattr(settings, "knowledge_service_url", "") or "").strip()


def default_provider() -> str:
    return PROVIDER_SELFHOSTED if builtin_service_url() else ""


def effective_provider_name(stored: UserKnowledgeSettings | None) -> str:
    if stored is not None and stored.provider:
        return stored.provider
    return default_provider()


async def effective_provider(user_id: str) -> str:
    if not user_id:
        return ""
    return effective_provider_name(await load(user_id))


@dataclass(frozen=True)
class UserKnowledgeSettings:
    user_id: str
    tenant_id: int
    provider: str
    cloud_api_key: str = ""
    cloud_folder_id: str = ""
    status: str = STATUS_DISABLED
    error_message: str = ""


async def _pool() -> Any:
    from app.db import get_pool

    return get_pool()


async def load(user_id: str) -> UserKnowledgeSettings | None:
    if not user_id:
        return None
    pool = await _pool()
    row = await pool.fetchrow(
        """SELECT user_id, tenant_id, provider, cloud_api_key_enc, cloud_folder_id,
                  status, error_message
             FROM user_knowledge_settings WHERE user_id = $1""",
        user_id,
    )
    if row is None:
        return None

    encrypted = row["cloud_api_key_enc"] or ""
    api_key = ""
    status = str(row["status"] or STATUS_DISABLED)
    error_message = str(row["error_message"] or "")
    if encrypted:
        try:
            api_key = crypto.decrypt_secret(encrypted, settings.app_secret)
        except crypto.SecretCryptoError:
            status = STATUS_ERROR
            error_message = "Cloud API key 无法解密（APP_SECRET 可能已变更），请重新填写"
            logger.warning("knowledge: cannot decrypt cloud key for user=%s", user_id)

    return UserKnowledgeSettings(
        user_id=str(row["user_id"]),
        tenant_id=to_tenant_int(row["tenant_id"]),
        provider=str(row["provider"] or ""),
        cloud_api_key=api_key,
        cloud_folder_id=str(row["cloud_folder_id"] or ""),
        status=status,
        error_message=error_message,
    )


async def save(
    *,
    user_id: str,
    tenant_id: int,
    provider: str,
    cloud_api_key: str | None = None,
) -> UserKnowledgeSettings:
    from app.tools.context import to_tenant_int

    if not user_id:
        raise KnowledgeError("user_id is required")
    if not is_known_provider(provider):
        raise KnowledgeError(f"unknown knowledge provider: {provider!r}")

    status = STATUS_DISABLED
    encrypted = ""
    fingerprint = ""

    if provider == PROVIDER_CLOUD:
        existing = await load(user_id)
        key = cloud_api_key if cloud_api_key is not None else (existing.cloud_api_key if existing else "")
        key = (key or "").strip()
        if not key:
            raise KnowledgeError("选择 Cloud 模式必须提供 PageIndex Cloud API key")
        if not crypto.encryption_available(settings.app_secret):
            raise ProviderUnavailableError("APP_SECRET 未配置，无法保存 Cloud API key")
        encrypted = crypto.encrypt_secret(key, settings.app_secret)
        fingerprint = crypto.key_fingerprint(key)
        status = "active"

    pool = await _pool()
    await pool.execute(
        """INSERT INTO user_knowledge_settings
               (user_id, tenant_id, provider, cloud_api_key_enc, cloud_key_hash, status, updated_at)
           VALUES ($1, $2, $3, $4, $5, $6, NOW())
           ON CONFLICT (user_id) DO UPDATE
              SET tenant_id = EXCLUDED.tenant_id,
                  provider = EXCLUDED.provider,
                  cloud_api_key_enc = EXCLUDED.cloud_api_key_enc,
                  cloud_key_hash = EXCLUDED.cloud_key_hash,
                  status = EXCLUDED.status,
                  error_message = NULL,
                  -- folder 属于"那个账号"的空间：换了 provider/key 就必须重新建
                  cloud_folder_id = CASE
                      WHEN user_knowledge_settings.provider IS DISTINCT FROM EXCLUDED.provider
                          THEN NULL
                      ELSE user_knowledge_settings.cloud_folder_id
                  END,
                  updated_at = NOW()""",
        user_id,
        to_tenant_int(tenant_id),
        provider,
        encrypted or None,
        fingerprint or None,
        status,
    )
    logger.info("knowledge: user=%s provider=%s saved", user_id, provider)
    saved = await load(user_id)
    assert saved is not None
    return saved


async def update_status(*, user_id: str, status: str, error_message: str = "") -> None:
    if not user_id:
        return
    pool = await _pool()
    await pool.execute(
        """UPDATE user_knowledge_settings
              SET status = $2, error_message = $3, last_checked_at = NOW(), updated_at = NOW()
            WHERE user_id = $1""",
        user_id,
        status,
        error_message or None,
    )


async def set_cloud_folder(*, user_id: str, folder_id: str) -> None:
    if not user_id or not folder_id:
        return
    pool = await _pool()
    await pool.execute(
        """UPDATE user_knowledge_settings
              SET cloud_folder_id = $2, updated_at = NOW()
            WHERE user_id = $1""",
        user_id,
        folder_id,
    )



MODEL_OVERRIDE_KEYS: tuple[str, ...] = ("index_model", "chat_model")
MAX_MODEL_NAME_LENGTH = 120


def normalize_model_name(raw: Any) -> str:
    text = str(raw or "").strip()
    if not text:
        return ""
    if len(text) > MAX_MODEL_NAME_LENGTH:
        raise KnowledgeError(
            f"模型名过长（>{MAX_MODEL_NAME_LENGTH} 字符）：{text[:40]}…"
        )
    if any(ch.isspace() or ord(ch) < 32 for ch in text):
        raise KnowledgeError(f"模型名不能包含空白或控制字符：{text!r}")
    return text


def kb_model_overrides(config: Any) -> dict[str, str]:
    from app.knowledge.service import _as_dict

    data = _as_dict(config) if not isinstance(config, dict) else config
    out: dict[str, str] = {}
    for key in MODEL_OVERRIDE_KEYS:
        value = normalize_model_name(data.get(key) or "")
        if value:
            out[key] = value
    return out


async def save_kb_models(
    *, kb_id: str, index_model: str | None = None, chat_model: str | None = None
) -> dict[str, str]:
    updates: dict[str, str] = {}
    removals: list[str] = []
    if index_model is not None:
        value = normalize_model_name(index_model)
        if value:
            updates["index_model"] = value
        else:
            removals.append("index_model")
    if chat_model is not None:
        value = normalize_model_name(chat_model)
        if value:
            updates["chat_model"] = value
        else:
            removals.append("chat_model")
    if not updates and not removals:
        return kb_model_overrides(await _load_config(kb_id))

    import json

    pool = await _pool()
    await pool.execute(
        """UPDATE knowledge_bases
              SET config = ((COALESCE(config, '{}'::jsonb) - $2::text[]) || $3::jsonb),
                  updated_at = NOW()
            WHERE id = $1""",
        kb_id,
        removals,
        json.dumps(updates, ensure_ascii=False),
    )
    logger.info("knowledge: kb=%s model overrides saved (%s)", kb_id, ",".join(updates) or "-")
    return kb_model_overrides(await _load_config(kb_id))


async def _load_config(kb_id: str) -> Any:
    pool = await _pool()
    return await pool.fetchval("SELECT config FROM knowledge_bases WHERE id = $1", kb_id)
