from __future__ import annotations

import logging
from dataclasses import dataclass
from typing import Any

logger = logging.getLogger(__name__)


@dataclass(frozen=True)
class LLMTarget:

    model: str
    api_key: str = ""
    base_url: str = ""

    def backend(self) -> dict[str, Any]:
        out: dict[str, Any] = {}
        if self.api_key:
            out["api_key"] = self.api_key
        if self.base_url:
            out["base_url"] = self.base_url
        return out


def _match_preset(model: str) -> tuple[dict[str, Any] | None, str]:
    from app.providers.catalog import provider_catalog

    raw = (model or "").strip()
    if not raw:
        return None, ""
    catalog = provider_catalog()

    if "/" in raw:
        prefix, _, bare = raw.partition("/")
        for preset in catalog:
            if str(preset.get("id") or "") == prefix:
                return preset, bare
        for preset in catalog:
            if str(preset.get("kind") or "") == prefix and bare:
                return preset, bare

    for preset in catalog:
        for mp in preset.get("model_prefixes") or []:
            if raw.startswith(str(mp)):
                return preset, raw
    return None, raw


def resolve_target(model: str) -> LLMTarget:
    from app.providers.catalog import (
        provider_api_key,
        provider_base_url,
        provider_kind,
    )

    preset, bare = _match_preset(model)
    if preset is None:
        logger.debug("knowledge llm: model=%r not in provider catalog, using as-is", model)
        return LLMTarget(model=(model or "").strip())

    kind = provider_kind(preset)
    return LLMTarget(
        model=f"{kind}/{bare}" if bare else str(model),
        api_key=provider_api_key(preset),
        base_url=provider_base_url(preset),
    )
