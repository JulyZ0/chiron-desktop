from __future__ import annotations

import asyncio
import json
import logging
import time
import urllib.error
import urllib.request
from dataclasses import dataclass, field
from typing import Any

logger = logging.getLogger(__name__)

NEGATIVE_TTL_SECONDS = 5.0
POSITIVE_TTL_SECONDS = 300.0
FETCH_TIMEOUT_SECONDS = 3.0


@dataclass(frozen=True)
class ResolvedModels:

    chat_model: str = ""
    index_model: str = ""
    provider: str = ""
    base_url: str = ""
    api_key: str = field(default="", repr=False)
    source: str = "none"
    reason: str = ""

    def ready(self) -> bool:
        return bool(self.chat_model and self.index_model)

    def llm_backend(self, *, session_id: str = "") -> dict[str, object]:
        out: dict[str, object] = {}
        if self.api_key:
            out["api_key"] = self.api_key
        if self.base_url:
            out["base_url"] = self.base_url
        return out


def _infer_provider(base_url: str) -> str:
    return "opencode" if "opencode.ai" in (base_url or "") else ""


def opencode_headers(
    provider: str = "", base_url: str = "", *, session_id: str = ""
) -> dict[str, str]:
    if not (provider.startswith("opencode") or "opencode.ai" in (base_url or "")):
        return {}
    return {
        "x-opencode-session": session_id or "chiron-knowledge",
        "User-Agent": "chiron-knowledge/1.0",
    }


def from_env(cfg: Any) -> ResolvedModels:
    chat = str(getattr(cfg, "selfhosted_chat_model", "") or "").strip()
    index = str(getattr(cfg, "selfhosted_index_model", "") or "").strip()
    base_url = str(getattr(cfg, "selfhosted_llm_base_url", "") or "").strip()
    api_key = str(getattr(cfg, "selfhosted_llm_api_key", "") or "").strip()
    if chat and index:
        return ResolvedModels(
            chat_model=chat,
            index_model=index,
            provider=_infer_provider(base_url),
            base_url=base_url,
            api_key=api_key,
            source="env",
        )
    if chat or index:
        missing = "INDEX_MODEL" if chat else "CHAT_MODEL"
        return ResolvedModels(
            chat_model=chat,
            index_model=index,
            provider=_infer_provider(base_url),
            base_url=base_url,
            api_key=api_key,
            source="none",
            reason=f"KNOWLEDGE_SELFHOSTED_* 只配了一半（缺 {missing}）",
        )
    return ResolvedModels()


def _gateway_base_url() -> str:
    import os

    return (os.getenv("GATEWAY_INTERNAL_URL") or "").strip().rstrip("/")


def _fetch_from_gateway(cfg: Any) -> ResolvedModels:
    base = _gateway_base_url()
    if not base:
        return ResolvedModels(
            reason="网关地址未注入（GATEWAY_INTERNAL_URL 为空），无法从 /models 读取模型配置"
        )
    token = str(getattr(cfg, "internal_token", "") or "").strip()
    if not token:
        return ResolvedModels(reason="INTERNAL_TOKEN 未配置，无法向网关索取模型配置")
    req = urllib.request.Request(
        f"{base}/v1/internal/knowledge-model",
        headers={"X-Internal-Token": token, "Accept": "application/json"},
        method="GET",
    )
    try:
        with urllib.request.urlopen(req, timeout=FETCH_TIMEOUT_SECONDS) as resp:
            raw = resp.read()
    except urllib.error.HTTPError as exc:
        return ResolvedModels(reason=f"网关返回 HTTP {exc.code}（{base}/v1/internal/knowledge-model）")
    except Exception as exc:  # noqa: BLE001 — 不可达 = 还没起来，不是配置错误
        return ResolvedModels(reason=f"网关不可达（{base}）：{exc}")

    try:
        body = json.loads(raw.decode("utf-8") or "{}")
    except Exception:  # noqa: BLE001
        return ResolvedModels(reason="网关返回的不是合法 JSON")
    payload = body.get("data") if isinstance(body, dict) and isinstance(body.get("data"), dict) else body
    if not isinstance(payload, dict):
        return ResolvedModels(reason="网关返回结构无法识别")
    if not payload.get("available"):
        return ResolvedModels(reason=str(payload.get("reason") or "网关侧没有可用模型"))
    chat = str(payload.get("chat_model") or "").strip()
    if not chat:
        return ResolvedModels(reason="网关返回的 chat_model 为空")
    return ResolvedModels(
        chat_model=chat,
        index_model=str(payload.get("index_model") or chat).strip(),
        provider=str(payload.get("provider") or "").strip().lower(),
        base_url=str(payload.get("base_url") or "").strip(),
        api_key=str(payload.get("api_key") or "").strip(),
        source="gateway",
    )


_state: dict[str, Any] = {"models": None, "at": 0.0}
_lock: asyncio.Lock | None = None


def _lock_of() -> asyncio.Lock:
    global _lock
    if _lock is None:
        _lock = asyncio.Lock()
    return _lock


def reset_cache() -> None:
    _state["models"] = None
    _state["at"] = 0.0


async def resolve(cfg: Any, *, force: bool = False) -> ResolvedModels:
    env_models = from_env(cfg)
    if env_models.ready():
        return env_models

    now = time.monotonic()
    cached: ResolvedModels | None = _state["models"]
    ttl = POSITIVE_TTL_SECONDS if (cached is not None and cached.ready()) else NEGATIVE_TTL_SECONDS
    if cached is not None and not force and (now - float(_state["at"])) < ttl:
        return cached

    async with _lock_of():
        cached = _state["models"]
        if cached is not None and not force and (time.monotonic() - float(_state["at"])) < ttl:
            return cached
        fetched = await asyncio.to_thread(_fetch_from_gateway, cfg)
        if not fetched.ready() and env_models.reason:
            fetched = ResolvedModels(reason=env_models.reason)
        _state["models"] = fetched
        _state["at"] = time.monotonic()
        if not fetched.ready():
            logger.warning("knowledge models unresolved: %s", fetched.reason)
        else:
            logger.info(
                "knowledge models resolved (source=%s provider-model=%s)", fetched.source, fetched.chat_model
            )
        return fetched


def effective(cfg: Any) -> ResolvedModels:
    cached: ResolvedModels | None = _state["models"]
    if cached is not None and cached.ready():
        return cached
    env_models = from_env(cfg)
    if env_models.ready():
        return env_models
    return cached or env_models


def unavailable_detail(models: ResolvedModels) -> str:
    base = "这台机器还没有可用模型，请先在 /models 配置（模型服务 → 添加服务商与模型）"
    if models.reason:
        return f"{base}；当前原因：{models.reason}"
    return base




def apply_overrides(models: ResolvedModels, overrides: dict[str, str] | None) -> ResolvedModels:
    data = {k: str(v or "").strip() for k, v in (overrides or {}).items() if str(v or "").strip()}
    if not data:
        return models
    index_model = data.get("index_model") or models.index_model
    chat_model = data.get("chat_model") or models.chat_model
    if index_model == models.index_model and chat_model == models.chat_model:
        return models
    return ResolvedModels(
        chat_model=chat_model,
        index_model=index_model,
        provider=models.provider,
        base_url=models.base_url,
        api_key=models.api_key,
        source="kb",
        reason="",
    )
