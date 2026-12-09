from __future__ import annotations

from typing import Any

from app.tools.registry import registry

SCOPE_CONTEXT_KEY = "run_code_capabilities"

GRANT_CONTEXT_KEY = "run_code_grants"

RUN_CODE_CAPABILITIES: frozenset[str] = frozenset(
    {
        "read_file",
        "write_file",
        "edit_file",
        "replace_in_files",
        "read_image",
        "read_archive",
        "file_analyzer",
        "outline_file",
        "ls",
        "glob_files",
        "grep_files",
        "search_files",
        "read_tool_result",
        "read_subagent_result",
        "list_subagent_runs",
        "job_output",
        "shell_exec",
        "git_status",
        "git_diff",
        "git_log",
        "git_branch",
        "git_commit",
        "compact_conversation",
        "kb_list",
        "kb_search",
        "memory_search",
        "recall",
        "remember",
        "todo_write",
        "skill_list",
        "skill_discover",
    }
)

_EXCLUDED_FAMILIES_NOTE = (
    "delete_file/forget/job_kill, web_fetch/web_search/browser_*, use_capability/mcp_*/, "
    "subagent/rerun_subagent/resume_subagent/best_of_n, skill_run/skill_install/skill_generate, "
    "persistent_shell/execute_python/run_code, media_*, ask_user, tool_search, workflow/PRD tools"
)


def _context_names(key: str) -> frozenset[str] | None:
    from app.tools.context import get_tool_context

    raw = get_tool_context(key, None)
    if not isinstance(raw, (list, tuple, set, frozenset)):
        return None
    return frozenset(str(item).strip() for item in raw if str(item).strip())


def scoped_tool_names(available: list[str] | frozenset[str] | None = None) -> frozenset[str]:
    names = frozenset(registry.list_names() if available is None else available)
    scope = RUN_CODE_CAPABILITIES & names
    narrowed = _context_names(SCOPE_CONTEXT_KEY)
    if narrowed is not None:
        scope &= narrowed
    return frozenset(scope)


def _level_denial(name: str, args: dict[str, Any] | None) -> str | None:
    from app.agent.tool_policy import DELETE, EXTERNAL, tool_level

    try:
        level = tool_level(name, args)
    except Exception:  # noqa: BLE001 — 分级失败按最严处理（fail-closed）
        return f"nested call to '{name}' cannot be leveled; refusing (fail-closed)"
    if level not in {DELETE, EXTERNAL}:
        return None
    grants = _context_names(GRANT_CONTEXT_KEY) or frozenset()
    if name in grants:
        return None
    return (
        f"nested call to '{name}' requires per-tool authorization (level={level}); "
        "run_code does not inherit the outer approval"
    )


def authorize_nested_call(
    name: str,
    args: dict[str, Any] | None = None,
    *,
    allowed: frozenset[str] | None = None,
) -> str | None:
    scope = allowed if allowed is not None else scoped_tool_names()
    if name not in scope:
        return (
            f"tool '{name}' is outside the run_code capability scope "
            f"({len(scope)} scoped capabilities available)"
        )
    return _level_denial(name, args)
