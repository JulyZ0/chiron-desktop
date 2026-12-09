from __future__ import annotations

from typing import Any

LANGUAGE_AUTO = "auto"

SUPPORTED_REASONING_LANGUAGES: tuple[str, ...] = (LANGUAGE_AUTO, "zh-CN", "en-US", "ar")

_LANGUAGE_NAMES: dict[str, str] = {
    "zh-CN": "Simplified Chinese",
    "en-US": "English",
    "ar": "Arabic",
}


def normalize_reasoning_language(raw: Any) -> str:
    value = str(raw or "").strip()
    if value in SUPPORTED_REASONING_LANGUAGES:
        return value
    lowered = value.lower().replace("_", "-")
    for lang in SUPPORTED_REASONING_LANGUAGES:
        if lang.lower() == lowered:
            return lang
    return LANGUAGE_AUTO


def reasoning_language_instruction(language: str) -> str:
    lang = normalize_reasoning_language(language)
    if lang == LANGUAGE_AUTO:
        return ""
    name = _LANGUAGE_NAMES.get(lang, lang)
    return (
        f"Think and reason in {name} ({lang}). Your visible reasoning should be in that "
        f"language; only the final answer follows the reply-language setting."
    )


def describe_reasoning_languages() -> list[dict[str, str]]:
    return [
        {"value": LANGUAGE_AUTO, "i18n": "chat.think_lang_auto"},
        {"value": "zh-CN", "i18n": "chat.think_lang_zh"},
        {"value": "en-US", "i18n": "chat.think_lang_en"},
        {"value": "ar", "i18n": "chat.think_lang_ar"},
    ]
