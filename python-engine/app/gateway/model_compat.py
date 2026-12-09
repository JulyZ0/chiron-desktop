from __future__ import annotations

import logging
from typing import Any

logger = logging.getLogger(__name__)

DEFAULT_PLAN_ALLOWLIST: dict[str, tuple[str, ...]] = {
    "opencode-go": (
        "glm",
        "kimi",
        "qwen",
        "minimax",
        "deepseek",
        "grok",
        "gpt-oss",
        "gpt-5",
        "gpt-6",
        "gemini",
        "longcat",
        "mimo",
        "muse",
        "hy",
        "step",
        "beam",
        "iceman",
    ),
}
DEFAULT_PLAN_ALLOWLIST["opencode-go-anthropic"] = DEFAULT_PLAN_ALLOWLIST["opencode-go"]

DIRECT_PROVIDER_BY_FAMILY: dict[str, str] = {
    "anthropic": "anthropic",
    "openai": "openai",
    "google": "google",
    "deepseek": "deepseek",
    "moonshot": "moonshot",
    "zhipu": "zhipu",
    "dashscope": "dashscope",
    "minimax": "minimax",
    "xai": "xai",
}


def model_family(model: str) -> str:
    name = str(model or "").lower()
    if "claude" in name:
        return "anthropic"
    if "gemini" in name or name.startswith("gemma"):
        return "google"
    if "deepseek" in name:
        return "deepseek"
    if name.startswith(("gpt", "o1", "o3", "o4", "text-embedding", "davinci")):
        return "openai"
    if "kimi" in name or "moonshot" in name:
        return "moonshot"
    if "glm" in name or "chatglm" in name:
        return "zhipu"
    if "qwen" in name or "qwq" in name:
        return "dashscope"
    if name.startswith(("minimax", "abab")):
        return "minimax"
    if "grok" in name:
        return "xai"
    return ""


def _settings_list(mapping_name: str, provider: str) -> list[str] | None:
    try:
        from app.config import settings

        raw = getattr(settings, mapping_name, None) or {}
        if not isinstance(raw, dict):
            return None
        value = raw.get(provider)
        if value is None:
            return None
        if isinstance(value, str):
            return [p.strip().lower() for p in value.split(",") if p.strip()]
        return [str(p).strip().lower() for p in value if str(p).strip()]
    except Exception:  # noqa: BLE001 - 配置读取失败不得让路由失败
        return None


def _preset_list(preset: dict[str, Any] | None, key: str) -> list[str] | None:
    if not isinstance(preset, dict):
        return None
    raw = preset.get(key)
    if raw is None:
        return None
    if isinstance(raw, str):
        return [p.strip().lower() for p in raw.split(",") if p.strip()]
    if isinstance(raw, (list, tuple, set)):
        return [str(p).strip().lower() for p in raw if str(p).strip()]
    return None


def plan_allowlist(provider: str, preset: dict[str, Any] | None = None) -> list[str] | None:
    for candidate in (
        _preset_list(preset, "model_allowlist"),
        _settings_list("provider_model_allowlist", provider),
    ):
        if candidate is not None:
            return candidate
    default = DEFAULT_PLAN_ALLOWLIST.get(provider)
    return list(default) if default is not None else None


def deny_prefixes(provider: str, preset: dict[str, Any] | None = None) -> list[str]:
    for candidate in (
        _preset_list(preset, "model_deny_prefixes"),
        _settings_list("provider_model_deny", provider),
    ):
        if candidate is not None:
            return candidate
    return []


def provider_supports_model(
    provider: str, preset: dict[str, Any] | None, model: str
) -> bool:
    name = str(model or "").strip().lower()
    if not name:
        return True
    for prefix in deny_prefixes(provider, preset):
        if prefix and prefix in name:
            return False
    allow = plan_allowlist(provider, preset)
    if allow is None:
        return True
    return any(prefix in name for prefix in allow if prefix)


def incompatible_message(
    model: str, provider: str, available: list[str], *, configured: list[str]
) -> str:
    family = model_family(model)
    needed = DIRECT_PROVIDER_BY_FAMILY.get(family, "")
    allow = plan_allowlist(provider)
    parts = [
        f"model {model} is not supported by provider {provider}"
        + (f" (plan allowlist: {', '.join(allow[:8])}…)" if allow else "")
    ]
    if needed and needed not in configured:
        parts.append(
            f"该模型需要 provider={needed}（直连），当前未配置 —— "
            f"请在「管理后台 → API 密钥」为 {needed} 添加密钥"
        )
    elif needed:
        parts.append(f"该模型需要 provider={needed}，但它当前不可用（熔断/鉴权/额度）")
    if available:
        parts.append(f"可用 provider={', '.join(available)}")
    else:
        parts.append(
            "当前**没有**任何 provider 能接收该模型；请改选套餐内的模型或配置对应 provider"
        )
    return "；".join(parts)
