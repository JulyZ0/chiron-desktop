from __future__ import annotations

import logging
from pathlib import Path
from typing import Any

from app.tools.lsp.config import (
    LspConfigError,
    language_for_path,
    normalize_language,
)
from app.tools.lsp.session import (
    LspDocumentError,
    LspSessionClosedError,
    LspSessionManager,
    LspStartError,
    uri_to_path,
)
from app.tools.registry import registry
from app.tools.sandbox import safe_join, workspace_dir

logger = logging.getLogger(__name__)

DIAGNOSTICS_WAIT = 5.0

_SEVERITY_NAMES = {1: "error", 2: "warning", 3: "information", 4: "hint"}

_manager: LspSessionManager | None = None


def manager() -> LspSessionManager:
    global _manager
    if _manager is None:
        _manager = LspSessionManager()
    return _manager


def set_manager(instance: LspSessionManager | None) -> None:
    global _manager
    _manager = instance




def _error(code: str, message: str) -> dict[str, Any]:
    return {"error": message, "code": code}


def _relative(path: Path) -> str:
    try:
        return path.resolve().relative_to(workspace_dir().resolve()).as_posix()
    except (ValueError, OSError):
        return path.as_posix()


def _resolve_language(language: str, path: Path) -> str:
    if language.strip():
        return normalize_language(language)
    return language_for_path(path)


async def _acquire(language: str, raw_path: str) -> tuple[Any, dict[str, Any] | None]:
    try:
        target = safe_join(raw_path)
    except ValueError as exc:
        return None, _error("path_escapes_sandbox", f"路径越界，拒绝访问：{exc}")
    try:
        lang = _resolve_language(language, target)
    except LspConfigError as exc:
        return None, _error("lsp_language_unknown", str(exc))
    try:
        session = await manager().acquire(workspace_dir(), lang)
    except LspConfigError as exc:
        return None, _error("lsp_not_configured", str(exc))
    except LspStartError as exc:
        return None, _error("lsp_start_failed", str(exc))
    return (session, target), None




async def lsp_definition(
    path: str,
    line: int,
    character: int,
    language: str = "",
) -> dict[str, Any]:
    if line < 1 or character < 1:
        return _error(
            "invalid_position",
            f"line/character 必须 >= 1（1 基），实得 line={line}, character={character}",
        )
    resolved, failure = await _acquire(language, path)
    if failure is not None:
        return failure
    session, target = resolved
    try:
        locations = await session.definition(target, line - 1, character - 1)
    except LspDocumentError as exc:
        return _error("lsp_file_unreadable", str(exc))
    except LspSessionClosedError as exc:
        return _error("lsp_session_closed", str(exc))
    except TimeoutError as exc:
        return _error("lsp_query_timeout", str(exc))
    except (ConnectionError, RuntimeError) as exc:
        return _error("lsp_query_failed", str(exc))

    converted = [_location_payload(item) for item in locations]
    return {
        "path": _relative(target),
        "language": session.language,
        "count": len(converted),
        "locations": converted,
    }


def _location_payload(item: dict[str, Any]) -> dict[str, Any]:
    uri = item["uri"]
    ready = uri_to_path(uri)
    return {
        "uri": uri,
        "path": _relative(ready) if ready is not None else "",
        "line": item["start_line"] + 1,
        "character": item["start_character"] + 1,
        "end_line": item["end_line"] + 1,
        "end_character": item["end_character"] + 1,
    }




async def lsp_diagnostics(
    path: str,
    language: str = "",
    timeout: float = 0.0,
) -> dict[str, Any]:
    resolved, failure = await _acquire(language, path)
    if failure is not None:
        return failure
    session, target = resolved
    wait = timeout if timeout > 0 else DIAGNOSTICS_WAIT
    try:
        result = await session.diagnostics(target, wait=wait)
    except LspDocumentError as exc:
        return _error("lsp_file_unreadable", str(exc))
    except LspSessionClosedError as exc:
        return _error("lsp_session_closed", str(exc))
    except TimeoutError as exc:
        return _error("lsp_query_timeout", str(exc))
    except (ConnectionError, RuntimeError) as exc:
        return _error("lsp_query_failed", str(exc))

    items = [_diagnostic_payload(item, _relative(target)) for item in result.items]
    payload: dict[str, Any] = {
        "path": _relative(target),
        "language": session.language,
        "source": result.source,
        "count": len(items),
        "diagnostics": items,
    }
    if result.stale:
        payload["stale"] = True
        payload["note"] = (
            f"语言服务器没有在 {wait:g}s 内推送新诊断，返回的是上一次的结果"
            "（诊断是异步通知：大项目首次分析可能更慢，可稍后重试或增大 timeout）"
        )
    return payload


def _diagnostic_payload(item: dict[str, Any], path_label: str) -> dict[str, Any]:
    raw_range = item.get("range")
    range_: dict[str, Any] = raw_range if isinstance(raw_range, dict) else {}
    raw_start = range_.get("start")
    start: dict[str, Any] = raw_start if isinstance(raw_start, dict) else {}
    raw_end = range_.get("end")
    end: dict[str, Any] = raw_end if isinstance(raw_end, dict) else start
    severity = item.get("severity")
    return {
        "path": path_label,
        "line": _one_based(start.get("line")),
        "character": _one_based(start.get("character")),
        "end_line": _one_based(end.get("line")),
        "end_character": _one_based(end.get("character")),
        "severity": _SEVERITY_NAMES.get(severity, "unknown")
        if isinstance(severity, int)
        else "unknown",
        "message": str(item.get("message") or ""),
        "source": str(item.get("source") or ""),
        "code": "" if item.get("code") is None else str(item.get("code")),
    }


def _one_based(value: Any) -> int:
    if isinstance(value, int) and not isinstance(value, bool):
        return value + 1
    return 1



_WORKSPACE_NOTE = "路径必须落在工作区内（越界会被 sandbox.safe_join 拒绝）"

registry.register(
    name="lsp_definition",
    description=(
        "跳转到定义：返回 path/line/character 指向的符号在项目里的定义位置。"
        f"line 与 character 都是 1 基。{_WORKSPACE_NOTE}。"
        "语言服务器命令来自环境变量 CHIRON_LSP_<LANG>（未配置时会明确报错）。"
    ),
    parameters={
        "type": "object",
        "properties": {
            "path": {"type": "string", "description": "文件路径（工作区相对或工作区内绝对）"},
            "line": {"type": "integer", "description": "1 基行号"},
            "character": {"type": "integer", "description": "1 基列号"},
            "language": {
                "type": "string",
                "description": "语言键（python / typescript / go …）；留空按扩展名推断",
                "default": "",
            },
        },
        "required": ["path", "line", "character"],
    },
    handler=lsp_definition,
)

registry.register(
    name="lsp_diagnostics",
    description=(
        "取文件的诊断（错误/警告/提示）：等语言服务器推送或按需拉取。"
        f"{_WORKSPACE_NOTE}。语言服务器命令来自环境变量 CHIRON_LSP_<LANG>。"
    ),
    parameters={
        "type": "object",
        "properties": {
            "path": {"type": "string", "description": "文件路径（工作区相对或工作区内绝对）"},
            "language": {
                "type": "string",
                "description": "语言键；留空按扩展名推断",
                "default": "",
            },
            "timeout": {
                "type": "number",
                "description": "等待推送式诊断的上限（秒）；0 表示用默认值",
                "default": 0,
            },
        },
        "required": ["path"],
    },
    handler=lsp_diagnostics,
)
