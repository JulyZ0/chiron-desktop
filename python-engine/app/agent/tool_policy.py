from __future__ import annotations

import hashlib
import json
import sys
from typing import Any

READ = "read"
WRITE = "write"
DELETE = "delete"
EXTERNAL = "external"

VALID_LEVELS: frozenset[str] = frozenset({READ, WRITE, DELETE, EXTERNAL})



_READ_TOOLS: frozenset[str] = frozenset(
    {
        "read_file", "read_image", "ls", "glob_files", "grep_files", "search_files", "file_analyzer",
        "git_status", "git_log", "git_diff",
        "kb_list", "kb_search", "knowledge",
        "memory_search", "recall",
        "skill_list", "skill_discover", "skill_run",
        "compact_conversation",
        "graph_templates",
        "read_subagent_result", "read_tool_result", "read_archive", "list_subagent_runs", "job_output", "job_list", "stderr_drain",
        "lsp_definition", "lsp_diagnostics",
        "requirement_validate", "task_decompose", "tech_design", "prd_generate",
        "vision_analyze", "speech_to_text", "video_analyze",
        "tool",
    }
)

_WRITE_TOOLS: frozenset[str] = frozenset(
    {
        "write_file", "edit_file", "replace_in_files",
        "git_commit", "git_branch",
        "remember", "media_create",
        "image_generate", "text_to_speech", "skill_generate",
        "subagent", "workflow_run", "graph_run",
        "graph_create",
        "rerun_subagent",
        "resume_subagent",
    }
)

_DELETE_TOOLS: frozenset[str] = frozenset({"job_kill", "forget", "delete_file", "kb_delete"})

_EXTERNAL_TOOLS: frozenset[str] = frozenset({"web_fetch", "web_search", "skill_install"})

_PREFIX_LEVELS: tuple[tuple[str, str], ...] = (
    ("browser", EXTERNAL),
    ("computer", EXTERNAL),
    ("web_", EXTERNAL),
    ("mcp_", EXTERNAL),
)

_TOOL_LEVELS: dict[str, str] = {}
for _names, _level in (
    (_READ_TOOLS, READ),
    (_WRITE_TOOLS, WRITE),
    (_DELETE_TOOLS, DELETE),
    (_EXTERNAL_TOOLS, EXTERNAL),
):
    for _name in _names:
        _TOOL_LEVELS[_name] = _level

COMMAND_TOOLS: frozenset[str] = frozenset(
    {"shell_exec", "execute_command", "persistent_shell", "execute_python", "run_code", "run_in_background"}
)

_SAFE_SIMPLE_EXECUTABLES = frozenset(
    {"ls", "dir", "cat", "type", "head", "tail", "wc", "pwd", "echo", "which", "where", "whoami"}
)
_SAFE_VERSION_ARGV = frozenset(
    {
        ("python", "--version"), ("python3", "--version"), ("go", "version"),
        ("node", "--version"), ("npm", "--version"),
    }
)

_COMMAND_ARG_KEYS = ("command", "cmd", "script", "code", "source")


def tool_level(name: str, args: dict[str, Any] | None = None) -> str:
    base = _declared_level(name)
    if name in COMMAND_TOOLS:
        command = _command_text(args)
        if name in {"execute_python", "run_code"}:
            return DELETE
        dialect = _shell_dialect(name)
        if command and _carries_inline_code(command, dialect):
            return DELETE
        if command and _is_safe_simple_shell_command(command, dialect=dialect):
            return WRITE
        return DELETE
    return base


def _carries_inline_code(command: str, dialect: str) -> bool:
    from app.tools.terminal import command_carries_inline_code

    return command_carries_inline_code(command, dialect=dialect)


def _shell_dialect(tool_name: str) -> str:
    if tool_name == "persistent_shell" and sys.platform == "win32":
        return "cmd"
    return "posix"


def _is_safe_simple_shell_command(command: str, dialect: str) -> bool:
    from app.tools.sandbox import parse_shell_program, text_escape_reason

    if text_escape_reason(command):
        return False
    try:
        program = parse_shell_program(command, dialect=dialect)
    except ValueError:
        return False
    if program.operators or program.grouped or program.asynchronous or len(program.commands) != 1:
        return False
    parsed = program.commands[0]
    if parsed.assignments or parsed.redirections or not parsed.argv:
        return False
    argv = tuple(arg.lower() for arg in parsed.argv)
    exe = argv[0]
    if "/" in exe or "\\" in exe:
        return False
    if exe in _SAFE_SIMPLE_EXECUTABLES:
        return True
    if argv in _SAFE_VERSION_ARGV:
        return True
    return exe == "git" and len(argv) == 2 and argv[1] in {"status", "log", "diff", "show"}


def _declared_level(name: str) -> str:
    level = _TOOL_LEVELS.get(name)
    if level is not None:
        return level
    for prefix, prefixed_level in _PREFIX_LEVELS:
        if name.startswith(prefix):
            return prefixed_level
    return WRITE


def _command_text(args: dict[str, Any] | None) -> str:
    if not isinstance(args, dict):
        return ""
    for key in _COMMAND_ARG_KEYS:
        value = args.get(key)
        if isinstance(value, str) and value.strip():
            return value
    return ""


def requires_confirmation(level: str, mode: str) -> bool:
    if mode == "yolo":
        return False
    if mode == "ask":
        return level in {WRITE, DELETE, EXTERNAL}
    return level in {DELETE, EXTERNAL}


def requires_second_check(level: str) -> bool:
    return level in {DELETE, EXTERNAL}



_PATH_ARG_KEYS: frozenset[str] = frozenset(
    {"path", "file", "filepath", "filename", "dir", "directory", "root", "cwd", "target", "dest", "source"}
)


def _normalize_path(value: str) -> str:
    path = value.replace("\\", "/")
    while path.startswith("./"):
        path = path[2:]
    return path.rstrip("/") or path


def canonical_args(name: str, args: dict[str, Any] | None) -> dict[str, Any]:
    if not isinstance(args, dict):
        return {}
    out: dict[str, Any] = {}
    for key in sorted(args):
        value = args[key]
        if isinstance(value, str):
            value = value.strip()
            if key.lower() in _PATH_ARG_KEYS:
                value = _normalize_path(value)
        out[key] = value
    return out


def args_hash(name: str, args: dict[str, Any] | None) -> str:
    payload = json.dumps(
        {"name": name, "args": canonical_args(name, args)},
        ensure_ascii=False,
        sort_keys=True,
        default=str,
    )
    return hashlib.sha256(payload.encode("utf-8")).hexdigest()[:32]
