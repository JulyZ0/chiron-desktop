from __future__ import annotations

import logging

logger = logging.getLogger(__name__)


MODEL_TIERS: dict[str, tuple[int, str, str]] = {
    "gpt-4":           (5, "openai",    "gpt-4"),
    "gpt-4-turbo":     (5, "openai",    "gpt-4"),
    "gpt-4o":          (5, "openai",    "gpt-4o"),
    "claude-3-opus":   (5, "anthropic", "claude-3"),
    "claude-3.5-sonnet": (5, "anthropic", "claude-3.5"),
    "claude-3.5-haiku": (4, "anthropic", "claude-3.5"),
    "gpt-4o-mini":     (4, "openai",    "gpt-4o"),
    "claude-3-sonnet": (4, "anthropic", "claude-3"),
    "deepseek-chat":   (4, "deepseek",  "deepseek"),
    "gpt-3.5-turbo":   (3, "openai",    "gpt-3.5"),
    "claude-3-haiku":  (3, "anthropic", "claude-3"),
    "deepseek-reasoner": (3, "deepseek", "deepseek"),
    "gemini-pro":      (4, "google",    "gemini"),
    "gemini-1.5-flash":(3, "google",    "gemini-1.5"),
}

SERIES_FALLBACK: dict[str, str] = {
    "gpt-4": "gpt-4o-mini",
    "gpt-4o": "gpt-4o-mini",
    "claude-3-opus": "claude-3-sonnet",
    "claude-3.5-sonnet": "claude-3.5-haiku",
    "claude-3-sonnet": "claude-3-haiku",
}

PEER_ALTERNATIVES: dict[str, list[str]] = {
    "gpt-4": ["claude-3-opus", "deepseek-chat"],
    "gpt-4o": ["claude-3.5-sonnet", "deepseek-chat"],
    "gpt-4o-mini": ["claude-3.5-haiku", "deepseek-reasoner"],
    "gpt-3.5-turbo": ["claude-3-haiku", "gemini-1.5-flash"],
    "claude-3-opus": ["gpt-4", "deepseek-chat"],
    "claude-3.5-sonnet": ["gpt-4o", "deepseek-chat"],
    "claude-3.5-haiku": ["gpt-4o-mini", "deepseek-reasoner"],
    "claude-3-sonnet": ["gpt-4o-mini"],
    "claude-3-haiku": ["gpt-3.5-turbo", "gemini-1.5-flash"],
    "deepseek-chat": ["gpt-4o-mini", "claude-3.5-haiku"],
    "deepseek-reasoner": ["gpt-3.5-turbo"],
}


class ModelDegrader:

    def __init__(self, custom_tiers: dict[str, tuple[int, str, str]] | None = None):
        self._tiers = {**MODEL_TIERS, **(custom_tiers or {})}

    def select(
        self,
        original_model: str,
        failed_provider: str | None = None,
        exclude: set[str] | None = None,
    ) -> str | None:
        excluded = set(exclude or [])
        original_info = self._tiers.get(original_model)

        fallback = SERIES_FALLBACK.get(original_model)
        if fallback and fallback not in excluded:
            fb_info = self._tiers.get(fallback)
            if fb_info and (not failed_provider or fb_info[1] != failed_provider):
                logger.info(
                    "Degrade %s -> %s (series fallback)", original_model, fallback
                )
                return fallback

        peers = PEER_ALTERNATIVES.get(original_model, [])
        for peer in peers:
            if peer in excluded:
                continue
            peer_info = self._tiers.get(peer)
            if peer_info and (
                not failed_provider or peer_info[1] != failed_provider
            ):
                logger.info(
                    "Degrade %s -> %s (peer alternative)", original_model, peer
                )
                return peer

        if original_info:
            original_tier = original_info[0]
            candidates = [
                (name, info)
                for name, info in self._tiers.items()
                if info[0] < original_tier
                and name not in excluded
                and (not failed_provider or info[1] != failed_provider)
            ]
            if candidates:
                candidates.sort(key=lambda x: x[1][0], reverse=True)
                chosen = candidates[0][0]
                logger.info(
                    "Degrade %s -> %s (lower tier fallback)", original_model, chosen
                )
                return chosen

        logger.warning("No degrade target for %s", original_model)
        return None

    def degrade_chain(
        self, original_model: str, failed_provider: str | None = None
    ) -> list[str]:
        chain: list[str] = []
        excluded: set[str] = set()
        current = original_model

        for _ in range(10):
            next_model = self.select(current, failed_provider, exclude=excluded)
            if not next_model or next_model in chain:
                break
            chain.append(next_model)
            excluded.add(next_model)
            excluded.add(current)
            current = next_model

        return chain
