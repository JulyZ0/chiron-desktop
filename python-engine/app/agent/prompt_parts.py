from __future__ import annotations

from app.agent.goal_context import render_goal_context
from app.agent.harness_profile import match_harness_profile
from app.agent.prompt_sections import (
    CONTROLS_SUFFIX,
    DATA_PLANE_POLICY,
    GOAL_CONTEXT,
    HARNESS_SUFFIX,
    HOOK_CONTEXT,
    KNOWLEDGE,
    MEMORY,
    NARRATION_SUFFIX,
    PERSONA,
    PLANNING_SUFFIX,
    REPORT,
    SHADOW_WORKSPACE,
    STABLE_PREFIX,
    TENANT_SUFFIX,
    TOOL_CHANGE_NOTICE,
    PromptSections,
)
from app.agent.runtime_types import AgentTask


def build_system_sections(
    task: AgentTask,
    *,
    extra_suffix: str = "",
    controls_suffix: str = "",
    planning_suffix: str = "",
    narration_suffix: str = "",
    tool_change_notice: str = "",
    data_plane_policy: str = "",
) -> PromptSections:
    inline: dict[str, str] = {}
    if task.system_prompt:
        profile = match_harness_profile(
            str((task.llm_config or {}).get("model", "") or "")
        )
        inline[STABLE_PREFIX] = task.system_prompt
        persona = (task.workbench_context or {}).get("persona")
        if isinstance(persona, dict):
            persona_prompt = str(persona.get("prompt") or "").strip()
            if persona_prompt:
                persona_name = str(persona.get("name") or "").strip()
                inline[PERSONA] = (
                    f"## 人格：{persona_name}\n\n{persona_prompt}"
                    if persona_name
                    else f"## 人格\n\n{persona_prompt}"
                )
        if profile is not None and profile.system_prompt_suffix:
            inline[HARNESS_SUFFIX] = profile.system_prompt_suffix
        inline[TENANT_SUFFIX] = extra_suffix
        inline[CONTROLS_SUFFIX] = controls_suffix
        inline[PLANNING_SUFFIX] = planning_suffix
        inline[NARRATION_SUFFIX] = narration_suffix
        inline[DATA_PLANE_POLICY] = data_plane_policy

    standalone: dict[str, str] = {}
    from app.agent.shadow_context import render_shadow_workspace

    standalone[SHADOW_WORKSPACE] = render_shadow_workspace()
    standalone[GOAL_CONTEXT] = render_goal_context(
        (task.workbench_context or {}).get("goal_enforce")
    )
    standalone[MEMORY] = task.memory_context
    standalone[KNOWLEDGE] = getattr(task, "knowledge_context", "") or ""
    from app.hooks.inject import render_hook_context

    standalone[HOOK_CONTEXT] = render_hook_context(getattr(task, "hook_contexts", None))
    standalone[REPORT] = getattr(task, "report_context", "") or ""
    standalone[TOOL_CHANGE_NOTICE] = tool_change_notice
    return PromptSections(inline=inline, standalone=standalone)
