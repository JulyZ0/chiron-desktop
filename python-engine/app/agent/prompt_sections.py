from __future__ import annotations

from collections.abc import Mapping
from dataclasses import dataclass, field


STABLE_PREFIX = "stable_prefix"
PERSONA = "persona"
HARNESS_SUFFIX = "harness_suffix"
TENANT_SUFFIX = "tenant_suffix"
CONTROLS_SUFFIX = "controls_suffix"
PLANNING_SUFFIX = "planning_suffix"
NARRATION_SUFFIX = "narration_suffix"
DATA_PLANE_POLICY = "data_plane_policy"
GOAL_CONTEXT = "goal_context"
MEMORY = "memory"
KNOWLEDGE = "knowledge"
HOOK_CONTEXT = "hook_context"
REPORT = "report"
SHADOW_WORKSPACE = "shadow_workspace"
TOOL_CHANGE_NOTICE = "tool_change_notice"

INLINE_ORDER: tuple[str, ...] = (
    STABLE_PREFIX,
    PERSONA,
    HARNESS_SUFFIX,
    TENANT_SUFFIX,
    CONTROLS_SUFFIX,
    PLANNING_SUFFIX,
    NARRATION_SUFFIX,
    DATA_PLANE_POLICY,
)

STANDALONE_ORDER: tuple[str, ...] = (
    SHADOW_WORKSPACE,
    GOAL_CONTEXT,
    MEMORY,
    KNOWLEDGE,
    HOOK_CONTEXT,
    REPORT,
    TOOL_CHANGE_NOTICE,
)


@dataclass(frozen=True)
class PromptSections:

    inline: dict[str, str] = field(default_factory=dict)
    standalone: dict[str, str] = field(default_factory=dict)

    def merged(self) -> dict[str, str]:
        out: dict[str, str] = {}
        for name in INLINE_ORDER:
            out[name] = self.inline.get(name, "")
        for name in STANDALONE_ORDER:
            out[name] = self.standalone.get(name, "")
        return out


def render_inline(sections: PromptSections) -> str:
    return "\n\n".join(
        text for name in INLINE_ORDER if (text := sections.inline.get(name, ""))
    )


def standalone_texts(sections: PromptSections) -> list[str]:
    return [
        text for name in STANDALONE_ORDER if (text := sections.standalone.get(name, ""))
    ]


def diff_sections(
    previous: Mapping[str, str],
    current: Mapping[str, str],
) -> dict[str, str | None]:
    patch: dict[str, str | None] = {}
    for name in sorted(set(previous) | set(current)):
        before = previous.get(name) or ""
        after = current.get(name) or ""
        if before != after:
            patch[name] = after or None
    return patch


__all__ = [
    "CONTROLS_SUFFIX",
    "GOAL_CONTEXT",
    "HARNESS_SUFFIX",
    "HOOK_CONTEXT",
    "INLINE_ORDER",
    "KNOWLEDGE",
    "MEMORY",
    "NARRATION_SUFFIX",
    "PERSONA",
    "PLANNING_SUFFIX",
    "PromptSections",
    "REPORT",
    "SHADOW_WORKSPACE",
    "STABLE_PREFIX",
    "STANDALONE_ORDER",
    "TENANT_SUFFIX",
    "TOOL_CHANGE_NOTICE",
    "diff_sections",
    "render_inline",
    "standalone_texts",
]
