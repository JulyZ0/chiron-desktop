from __future__ import annotations

from enum import StrEnum
from typing import Any

LANGUAGE_AUTO = "auto"

SUPPORTED_LANGUAGES: tuple[str, ...] = (LANGUAGE_AUTO, "zh-CN", "en-US", "ar")

_LANGUAGE_NAMES: dict[str, str] = {
    "zh-CN": "Simplified Chinese",
    "en-US": "English",
    "ar": "Arabic",
}


class OutputStyle(StrEnum):

    DEFAULT = "default"
    CONCISE = "concise"
    DETAILED = "detailed"
    TEACHING = "teaching"
    CODE = "code"


_STYLE_INSTRUCTIONS: dict[str, str] = {
    OutputStyle.CONCISE: (
        "Answer in the fewest words that fully answer the question. Lead with the "
        "conclusion. Skip preamble, restatement, and closing pleasantries. If the user "
        "needs a long explanation, prefer a short answer plus an offer to expand."
    ),
    OutputStyle.DETAILED: (
        "Answer thoroughly. State the conclusion first, then give the reasoning, the "
        "evidence you relied on, and any caveats or edge cases the user should know."
    ),
    OutputStyle.TEACHING: (
        "Teach rather than just answer: explain the underlying concept, why the approach "
        "works, and what a reader would get wrong. Use small concrete examples. Check "
        "understanding by naming the key idea explicitly."
    ),
    OutputStyle.CODE: (
        "Prefer showing working code over prose. Keep explanation to the minimum needed "
        "to use it (what it does, how to run it, what it assumes). Put code first, notes "
        "after."
    ),
}


def normalize_style(raw: Any) -> str:
    value = str(raw or "").strip().lower()
    if value in {s.value for s in OutputStyle}:
        return value
    return OutputStyle.DEFAULT.value


def normalize_language(raw: Any) -> str:
    value = str(raw or "").strip()
    if value in SUPPORTED_LANGUAGES:
        return value
    lowered = value.lower().replace("_", "-")
    for lang in SUPPORTED_LANGUAGES:
        if lang.lower() == lowered:
            return lang
    return LANGUAGE_AUTO


def style_instruction(style: str) -> str:
    return _STYLE_INSTRUCTIONS.get(normalize_style(style), "")


def language_instruction(language: str) -> str:
    lang = normalize_language(language)
    if lang == LANGUAGE_AUTO:
        return ""
    name = _LANGUAGE_NAMES.get(lang, lang)
    return (
        f"Always reply in {name} ({lang}), regardless of the language of the question, "
        f"unless the user explicitly asks for another language."
    )


def build_controls_suffix(
    style: str = "", language: str = "", reasoning_language: str = ""
) -> str:
    from app.providers.reasoning_language import reasoning_language_instruction

    parts = [
        p
        for p in (
            style_instruction(style),
            language_instruction(language),
            reasoning_language_instruction(reasoning_language),
        )
        if p
    ]
    if not parts:
        return ""
    return "## Output preferences\n" + "\n\n".join(parts)


def resolve_controls(llm_config: dict[str, Any] | None) -> tuple[str, str, str]:
    from app.providers.reasoning_language import normalize_reasoning_language

    cfg = llm_config or {}
    return (
        normalize_style(cfg.get("output_style")),
        normalize_language(cfg.get("language")),
        normalize_reasoning_language(cfg.get("reasoning_language")),
    )


def describe_controls() -> dict[str, Any]:
    return {
        "styles": [
            {"value": OutputStyle.DEFAULT.value, "i18n": "chat.style_default"},
            {"value": OutputStyle.CONCISE.value, "i18n": "chat.style_concise"},
            {"value": OutputStyle.DETAILED.value, "i18n": "chat.style_detailed"},
            {"value": OutputStyle.TEACHING.value, "i18n": "chat.style_teaching"},
            {"value": OutputStyle.CODE.value, "i18n": "chat.style_code"},
        ],
        "languages": [
            {"value": LANGUAGE_AUTO, "i18n": "chat.lang_auto"},
            {"value": "zh-CN", "i18n": "chat.lang_zh"},
            {"value": "en-US", "i18n": "chat.lang_en"},
            {"value": "ar", "i18n": "chat.lang_ar"},
        ],
    }
