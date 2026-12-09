from __future__ import annotations

import json
import logging
from dataclasses import dataclass
from enum import StrEnum
from pathlib import Path
from typing import Any, cast

logger = logging.getLogger(__name__)

CORE_TOOL_NAMES = frozenset(
    {
        "recall",
        "remember",
        "skill_list",
        "skill_run",
        "web_search",
        "web_fetch",
        "search_files",
        "shell_exec",
        "execute_python",
        "git_status",
        "read_file",
        "ls",
        "write_file",
        "replace_in_files",
        "delete_file",
        "grep_files",
        "media_create",
        "subagent",
        "run_in_background",
        "job_output",
        "job_kill",
        "job_list",
        "use_capability",
        "browser_navigate",
        "browser_click",
        "browser_type",
        "browser_read",
        "browser_screenshot",
        "browser_scroll",
        "browser_get_state",
        "browser_tab_list",
        "browser_tab_create",
        "browser_tab_switch",
        "browser_tab_close",
        "computer_list_windows",
        "computer_get_app_state",
        "computer_click",
        "computer_type",
        "computer_set_value",
        "computer_key",
        "computer_scroll",
        "computer_screenshot",
        "best_of_n",
        "compact_conversation",
        "todo_write",
    }
)

CODE_TOOL_NAMES = frozenset(
    {
        "read_file",
        "write_file",
        "edit_file",
        "replace_in_files",
        "ls",
        "grep_files",
        "glob_files",
        "shell_exec",
        "persistent_shell",
        "run_in_background",
        "job_output",
        "job_kill",
        "job_list",
        "run_code",
        "git_status",
        "git_diff",
        "use_capability",
        "subagent",
        "skill_list",
        "skill_run",
        "compact_conversation",
        "todo_write",
        "web_search",
        "web_fetch",
    }
)


class AgentMode(StrEnum):
    NORMAL = "normal"
    CODE = "code"


@dataclass(frozen=True)
class ModeConfig:
    mode: AgentMode
    persona: str | None = None
    include_context: bool = True
    include_tools: frozenset[str] = frozenset(CORE_TOOL_NAMES)
    extra_tools: frozenset[str] = frozenset()
    enable_compaction: bool = True
    compaction: dict[str, Any] | None = (
        None
    )


_BASE_MODES: dict[AgentMode, ModeConfig] = {
    AgentMode.NORMAL: ModeConfig(mode=AgentMode.NORMAL),
    AgentMode.CODE: ModeConfig(
        mode=AgentMode.CODE,
        persona=(
            "You are a coding agent working inside a sandboxed workspace.\n\n"
            "Work in small verified steps: locate (grep_files/glob_files) → read → edit → "
            "run the check → inspect the diff with git_diff. Never claim a change works "
            "without running the relevant command; if you cannot verify it, say so plainly.\n\n"
            "Prefer edit_file for surgical changes and write_file only for new or fully "
            "rewritten files. Batch mechanical multi-file edits in one run_code program "
            "instead of many separate round trips.\n\n"
            "When a command fails, read the actual error before changing anything, and fix "
            "the root cause rather than the symptom."
        ),
        include_context=True,
        include_tools=frozenset(CODE_TOOL_NAMES),
        enable_compaction=True,
    ),
}


def _overrides_path() -> Path:
    return Path(__file__).resolve().parent / "mode_overrides.json"


def _load_overrides() -> dict[str, Any]:
    try:
        return cast("dict[str, Any]", json.loads(_overrides_path().read_text(encoding="utf-8")))
    except (FileNotFoundError, json.JSONDecodeError):
        return {}


def _apply_overrides(cfg: ModeConfig, overrides: dict[str, Any]) -> ModeConfig:
    o = overrides.get(cfg.mode.value)
    if not isinstance(o, dict) or not o:
        return cfg
    return ModeConfig(
        mode=cfg.mode,
        persona=o.get("persona", cfg.persona),
        include_context=o.get("include_context", cfg.include_context),
        include_tools=frozenset(o.get("include_tools", list(cfg.include_tools))),
        extra_tools=frozenset(o.get("extra_tools", list(cfg.extra_tools))),
        enable_compaction=o.get("enable_compaction", cfg.enable_compaction),
        compaction=o.get("compaction", cfg.compaction),
    )


def get_mode_config(mode: str | None) -> ModeConfig:
    raw = (mode or "normal").strip().lower()
    if raw == "minimal":
        raw = "normal"
    try:
        base = _BASE_MODES[AgentMode(raw)]
    except (ValueError, KeyError):
        base = _BASE_MODES[AgentMode.NORMAL]
    try:
        return _apply_overrides(base, _load_overrides())
    except Exception as e:
        logger.warning("mode overrides load failed: %s", e)
        return base
