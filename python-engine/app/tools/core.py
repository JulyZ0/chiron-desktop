from __future__ import annotations

import json
import logging
import os
import re
from pathlib import Path
from typing import Any

from app.tools.registry import registry

logger = logging.getLogger(__name__)


def _safe_path(path: str, root: str) -> Path:
    base = Path(root).resolve()
    target = (base / path).resolve()
    if target != base and not str(target).startswith(str(base) + os.sep):
        raise ValueError("path escapes root")
    return target


READ_FILE_DEFAULT_LIMIT = 2000

READ_FILE_MAX_LINE_CHARS = 500

READ_FILE_MAX_BYTES = 64 * 1024

GREP_MAX_LINE_CHARS = 240

GREP_MAX_BYTES = 48 * 1024

GREP_COLLECT_MAX_HITS = 2000

GREP_OVER_CAP_ENV = "CHIRON_GREP_OVER_CAP"

GREP_OVER_CAP_POLICIES: tuple[str, ...] = ("head", "sample")

GREP_OVER_CAP_DEFAULT = "head"

OUTLINE_PATTERNS: dict[str, str] = {
    ".py": r"^(\s*)(?:async\s+)?(?:def|class)\s+\w+",
    ".js": r"^(\s*)(?:export\s+)?(?:async\s+)?(?:function|class)\s+\w+|^(\s*)(?:export\s+)?const\s+\w+\s*=\s*(?:async\s*)?\(",
    ".ts": r"^(\s*)(?:export\s+)?(?:async\s+)?(?:function|class|interface|type|enum)\s+\w+",
    ".vue": r"^(\s*)(?:export\s+)?(?:async\s+)?(?:function|class)\s+\w+|^(\s*)(?:const|function)\s+\w+\s*[=(]",
    ".go": r"^func\s|^type\s+\w+\s+(?:struct|interface)|^var\s+\w+\s*=",
    ".rs": r"^(\s*)(?:pub\s+)?(?:async\s+)?(?:fn|struct|enum|trait|impl)\s+",
    ".java": r"^(\s*)(?:public|private|protected)?\s*(?:static\s+)?(?:class|interface|enum)\s+\w+",
    ".rb": r"^(\s*)(?:def|class|module)\s+",
    ".sh": r"^(\s*)\w+\s*\(\)\s*\{",
    ".sql": r"^\s*(?:CREATE|ALTER)\s+(?:TABLE|VIEW|INDEX|FUNCTION)",
}

OUTLINE_FALLBACK = r"^(\s*)(?:def|class|function|func|fn|struct|interface|impl|type|enum|module)\s+\w+"

OUTLINE_MAX_LINES = 400


def _outline_regex(suffix: str) -> tuple[str, bool]:
    key = suffix.lower()
    pattern = OUTLINE_PATTERNS.get(key)
    if pattern:
        return pattern, False
    return OUTLINE_FALLBACK, True


def _clip_line(line: str, limit: int) -> str:
    if len(line) <= limit:
        return line
    return f"{line[:limit]}… [line truncated: {len(line)} chars total]"


async def read_file(path: str, offset: int = 0, limit: int = READ_FILE_DEFAULT_LIMIT) -> dict[str, Any]:
    from app.backends.context import get_backend
    from app.tools.fs_guard import observe
    from app.tools.sandbox import safe_join

    result = await get_backend().read(path, offset=offset, limit=limit)
    if result.error:
        return {"error": result.error}
    observe(safe_join(path))

    lines = result.content.splitlines()
    kept: list[str] = []
    used = 0
    byte_capped = False
    for line in lines:
        clipped = _clip_line(line, READ_FILE_MAX_LINE_CHARS)
        cost = len(clipped.encode("utf-8")) + 1
        if kept and used + cost > READ_FILE_MAX_BYTES:
            byte_capped = True
            break
        kept.append(clipped)
        used += cost

    content = "\n".join(kept)
    truncated = result.truncated or byte_capped
    if truncated:
        next_offset = result.offset + len(kept)
        if byte_capped:
            content = (
                f"{content}\n[byte budget reached: this window stopped at "
                f"{READ_FILE_MAX_BYTES} bytes; pass offset={next_offset} to continue]"
            )
        else:
            content = f"{content}\n[more lines below; pass offset={next_offset} to continue]"
    return {
        "path": result.path,
        "total_lines": result.total_lines,
        "offset": result.offset,
        "limit": result.limit,
        "truncated": truncated,
        "content": content,
    }


async def read_image(path: str, max_bytes: int = 0) -> dict[str, Any]:
    import base64

    from app.backends.context import get_backend
    from app.media.image_fit import MAX_IMAGE_BYTES, ImageUnfit, fit, sniff_mime
    from app.tools.fs_guard import observe
    from app.tools.sandbox import safe_join

    limit = int(max_bytes) if max_bytes and max_bytes > 0 else MAX_IMAGE_BYTES
    backend = get_backend()
    target = safe_join(path)

    info = await backend.stat(path)
    if info is None:
        return {"error": f"file not found: {path}"}
    if info.size <= 0:
        return {"error": f"image is empty: {path}"}
    if info.size > limit:
        return {"error": f"image too large ({info.size} bytes, max {limit})"}
    blob = await backend.read_bytes(path)
    if blob.error:
        return {"error": blob.error}

    mime = sniff_mime(blob.data)
    if not mime:
        return {"error": f"unsupported image data: {path} is not PNG/JPEG/GIF/WebP"}
    try:
        data, mime = fit(blob.data, mime)
    except ImageUnfit as exc:
        return {"error": f"{path}: {exc}"}
    observe(target)
    return {
        "path": str(target),
        "media_type": mime,
        "bytes": len(data),
        "data_url": f"data:{mime};base64,{base64.b64encode(data).decode('ascii')}",
    }


async def write_file(
    path: str, content: str, append: bool = False
) -> dict[str, Any]:
    from app.agent import undo_stack
    from app.backends.context import get_backend
    from app.backends.protocol import AppendingBackendProtocol
    from app.tools.context import get_session_id
    from app.tools.fs_guard import check_before_write
    from app.tools.sandbox import safe_join

    target = safe_join(path)
    from app.isolation_policy import credential_write_denial

    secret_denial = credential_write_denial(path)
    if secret_denial:
        return {"error": secret_denial, "error_code": "isolation_credential_denied"}
    conflict = check_before_write(target)
    if conflict:
        return {"error": conflict}
    undo_note = await undo_stack.snapshot_before_write(get_session_id(), target, "write_file")
    backend = get_backend()
    if append:
        if isinstance(backend, AppendingBackendProtocol):
            written_append = await backend.append(path, content)
            if written_append.error:
                return {"error": written_append.error}
            appended: dict[str, Any] = {
                "path": written_append.path,
                "bytes": written_append.bytes_written,
                "appended": True,
            }
            if undo_note:
                appended["undo_warning"] = undo_note
            return appended
        info = await backend.stat(path)
        base = ""
        if info is not None and info.is_file:
            existing = await backend.read(path, limit=0)
            if existing.error:
                return {"error": existing.error}
            base = existing.content
        content = base + content
    written = await backend.write(path, content)
    if written.error:
        return {"error": written.error}
    result: dict[str, Any] = {"path": written.path, "bytes": written.bytes_written}
    if append:
        result["appended"] = True
    if undo_note:
        result["undo_warning"] = undo_note
    return result


async def execute_command(command: str, timeout: int = 30) -> dict[str, Any]:
    from app.tools.sandbox import run_in_sandbox

    return await run_in_sandbox(command, timeout=timeout)


def resolve_grep_over_cap_policy() -> tuple[str, str]:
    raw = (os.environ.get(GREP_OVER_CAP_ENV) or "").strip().lower()
    if not raw:
        try:
            from app.config import settings

            raw = str(getattr(settings, "grep_over_cap", "") or "").strip().lower()
        except Exception:  # noqa: BLE001 - 配置模块不可用不是拒绝搜索的理由
            raw = ""
    if not raw:
        return GREP_OVER_CAP_DEFAULT, ""
    if raw not in GREP_OVER_CAP_POLICIES:
        return "", (
            f"invalid grep over-cap policy '{raw}' (from {GREP_OVER_CAP_ENV} / grep_over_cap); "
            f"choose one of: {', '.join(GREP_OVER_CAP_POLICIES)}"
        )
    return raw, ""


def _grep_failure(message: str) -> dict[str, Any]:
    return {
        "error": message,
        "count": 0,
        "matches": [],
        "offset": 0,
        "next_offset": 0,
        "eof": True,
        "total": 0,
    }


def _top_level_group(path: str, root: str) -> str:
    norm = path.replace("\\", "/")
    base = (root or ".").replace("\\", "/").rstrip("/")
    if base and base != "." and norm.startswith(base + "/"):
        norm = norm[len(base) + 1 :]
    parts = [piece for piece in norm.split("/") if piece]
    return parts[0] if len(parts) > 1 else ""


def _canonical_hits(
    pool: list[tuple[str, int, str]], mtimes: dict[str, float]
) -> list[tuple[str, int, str]]:
    return sorted(pool, key=lambda hit: (-mtimes.get(hit[0], 0.0), hit[0], hit[1]))


def _sample_hits(
    hits: list[tuple[str, int, str]], root: str
) -> list[tuple[str, int, str]]:
    buckets: dict[str, list[tuple[str, int, str]]] = {}
    for hit in hits:
        buckets.setdefault(_top_level_group(hit[0], root), []).append(hit)
    order = sorted(buckets)
    out: list[tuple[str, int, str]] = []
    round_index = 0
    while True:
        added = False
        for key in order:
            bucket = buckets[key]
            if round_index < len(bucket):
                out.append(bucket[round_index])
                added = True
        if not added:
            return out
        round_index += 1


def _order_hits(
    pool: list[tuple[str, int, str]],
    *,
    root: str,
    policy: str,
    mtimes: dict[str, float],
) -> list[tuple[str, int, str]]:
    ordered = _canonical_hits(pool, mtimes)
    if policy == "sample":
        return _sample_hits(ordered, root)
    return ordered


def _slice_page(
    hits: list[tuple[str, int, str]], *, start: int, max_results: int
) -> tuple[list[dict[str, Any]], int, bool]:
    page: list[dict[str, Any]] = []
    used = 0
    budget_hit = False
    index = start
    end = min(len(hits), start + max_results)
    while index < end:
        path_, line_no, line = hits[index]
        text = _clip_line(line, GREP_MAX_LINE_CHARS)
        cost = len(text.encode("utf-8")) + 1
        if page and used + cost > GREP_MAX_BYTES:
            budget_hit = True
            break
        page.append({"path": path_, "line": line_no, "text": text})
        used += cost
        index += 1
    return page, index, budget_hit


async def _stat_mtimes(backend: Any, paths: list[str], known: dict[str, float]) -> None:
    for path_ in paths:
        if path_ in known:
            continue
        info = None
        try:
            info = await backend.stat(path_)
        except Exception as exc:  # noqa: BLE001 - 元信息拿不到不该让整次搜索失败
            logger.debug("Cannot stat %s for grep order: %s", path_, exc)
        known[path_] = float(getattr(info, "mtime", 0.0) or 0.0) if info is not None else 0.0


async def _store_full_hits(hits: list[tuple[str, int, str]], *, session_id: str) -> str:
    body = "\n".join(
        json.dumps(
            {"path": path_, "line": line_no, "text": _clip_line(line, GREP_MAX_LINE_CHARS)},
            ensure_ascii=False,
        )
        for path_, line_no, line in hits
    )
    try:
        from app.agent import result_store
        from app.tools.spill import new_result_ref

        ref = new_result_ref()
        if await result_store.store(session_id, ref, body):
            return ref
        logger.warning("grep over-cap spill skipped (result store unavailable)")
    except Exception as exc:  # noqa: BLE001 - 落盘是旁路，存不下也要让调用方拿到这一页
        logger.warning("grep over-cap spill failed: %s", exc)
    return ""


async def grep_files(
    query: str,
    root: str = ".",
    glob: str = "",
    max_results: int = 200,
    offset: int = 0,
) -> dict[str, Any]:
    from app.backends.context import get_backend
    from app.tools.context import get_session_id

    try:
        re.compile(query)
    except re.error as exc:
        return _grep_failure(f"invalid pattern: {exc}")

    policy, policy_error = resolve_grep_over_cap_policy()
    if policy_error:
        return _grep_failure(policy_error)

    try:
        start = max(0, int(offset))
    except (TypeError, ValueError):
        return _grep_failure(f"offset must be an integer, got {offset!r}")

    page_size = max(1, int(max_results))

    backend = get_backend()
    pool: list[tuple[str, int, str]] = []
    mtimes: dict[str, float] = {}
    scan_truncated = False

    if not glob:
        found = await backend.grep(query, path=root or ".", max_results=GREP_COLLECT_MAX_HITS)
        if found.error:
            return _grep_failure(found.error)
        pool = [(m.path, m.line_number, m.line) for m in found.matches]
        scan_truncated = found.truncated
    else:
        globbed = await backend.glob(f"**/{glob}", path=root or ".")
        if globbed.error:
            return _grep_failure(globbed.error)
        for candidate in globbed.paths:
            info = await backend.stat(candidate)
            if info is None or not info.is_file:
                continue
            mtimes[candidate] = float(getattr(info, "mtime", 0.0) or 0.0)
            remaining = GREP_COLLECT_MAX_HITS - len(pool)
            if remaining <= 0:
                scan_truncated = True
                break
            one = await backend.grep(query, path=candidate, max_results=remaining)
            if one.error:
                logger.debug("Cannot grep file %s, skipping", candidate)
                continue
            pool.extend((m.path, m.line_number, m.line) for m in one.matches)
            if one.truncated:
                scan_truncated = True

    await _stat_mtimes(backend, [path_ for path_, _line, _text in pool], mtimes)
    mtime_available = any(value > 0.0 for value in mtimes.values())

    ordered = _order_hits(pool, root=root or ".", policy=policy, mtimes=mtimes)
    total = len(ordered)
    start = min(start, total)

    page, next_offset, budget_hit = _slice_page(
        ordered, start=start, max_results=page_size
    )
    eof = next_offset >= total
    over_cap = total > page_size

    result: dict[str, Any] = {
        "count": len(page),
        "matches": page,
        "offset": start,
        "next_offset": next_offset,
        "eof": eof,
        "total": total,
    }
    if scan_truncated:
        result["scan_truncated"] = True

    clauses: list[str] = []
    if over_cap:
        ref = await _store_full_hits(ordered, session_id=get_session_id())
        result["over_cap"] = {
            "policy": policy,
            "total": total,
            "page": len(page),
            "mtime_available": mtime_available,
            "result_ref": ref,
            "stored": bool(ref),
        }
        if start == 0:
            if policy == "sample":
                kept = f"按顶层目录均匀抽样保留前 {len(page)} 条"
            elif mtime_available:
                kept = f"按修改时间保留前 {len(page)} 条"
            else:
                kept = f"按路径序保留前 {len(page)} 条（后端未提供修改时间）"
            clauses.append(f"命中 {total} 条超过单次上限 {page_size} 条：{kept}")
        else:
            clauses.append(
                f"命中 {total} 条超过单次上限 {page_size} 条：按同一顺序续页"
                f"（offset={start}，本页 {len(page)} 条）"
            )
        if ref:
            clauses.append(
                f'全量 {total} 条已落盘 result_ref="{ref}"；需要完整清单时用 '
                f'read_tool_result(result_ref="{ref}", offset=0, limit=8000) 取回'
            )
        else:
            clauses.append(
                f"全量 {total} 条未能落盘（结果存储不可用）；按同一顺序用 offset= 续页取回"
            )

    if scan_truncated:
        clauses.append(
            f"扫描在 {GREP_COLLECT_MAX_HITS} 条命中处停止（扫描上限），可能还有更多命中；"
            "缩小 root/glob 再搜"
        )
    if budget_hit:
        clauses.append(
            f"byte budget reached ({GREP_MAX_BYTES} bytes); pass offset={next_offset} to continue"
        )
    elif not eof:
        clauses.append(f"more hits on the next page; pass offset={next_offset} to continue")

    if over_cap or scan_truncated or budget_hit or not eof:
        result["truncated"] = True
    if clauses:
        result["note"] = "; ".join(clauses)
    return result


async def search_files(
    pattern: str, root: str = ".", max_results: int = 200
) -> dict[str, Any]:
    from app.backends.context import get_backend

    backend = get_backend()
    globbed = await backend.glob(f"**/{pattern or '*'}", path=root or ".")
    if globbed.error:
        return {"error": globbed.error, "count": 0, "files": []}

    files: list[str] = []
    for candidate in globbed.paths:
        info = await backend.stat(candidate)
        if info is not None and info.is_file:
            files.append(candidate)
        if len(files) >= max_results:
            break
    return {"count": len(files), "files": files}


async def outline_file(
    path: str, max_lines: int = OUTLINE_MAX_LINES
) -> dict[str, Any]:
    from app.backends.context import get_backend

    backend = get_backend()
    result = await backend.read(path, limit=0)
    if result.error:
        return {"error": result.error, "path": path, "count": 0, "entries": []}

    pattern, fallback = _outline_regex(Path(path).suffix)
    try:
        matcher = re.compile(pattern)
    except re.error as exc:  # pragma: no cover - 表内正则都经过测试覆盖
        return {"error": f"invalid outline pattern: {exc}", "path": path, "count": 0, "entries": []}

    entries: list[dict[str, Any]] = []
    truncated = False
    for number, raw in enumerate(result.content.splitlines(), start=1):
        if not matcher.search(raw):
            continue
        if len(entries) >= max_lines:
            truncated = True
            break
        indent = len(raw) - len(raw.lstrip())
        entries.append(
            {
                "line": number,
                "depth": indent // 2,
                "text": _clip_line(raw.strip(), GREP_MAX_LINE_CHARS),
            }
        )

    payload: dict[str, Any] = {
        "path": path,
        "total_lines": result.total_lines,
        "count": len(entries),
        "entries": entries,
        "fallback": fallback,
    }
    if truncated:
        payload["truncated"] = True
        payload["note"] = (
            f"stopped at {max_lines} entries; narrow the file or read a window with "
            "read_file(offset=N) for the rest"
        )
    if fallback:
        payload["note"] = (
            payload.get("note", "")
            + ("; " if payload.get("note") else "")
            + f"no rule for '{Path(path).suffix or '(no extension)'}' — the outline may be incomplete"
        ).strip("; ")
    if not entries:
        payload["note"] = (
            payload.get("note", "")
            + ("; " if payload.get("note") else "")
            + "no definition lines matched — the file may have none, or fall back to read_file"
        ).strip("; ")
    return payload


async def execute_python(code: str, timeout: int = 30) -> dict[str, Any]:
    if not code:
        return {"error": "code is required"}
    import base64

    payload = base64.b64encode(code.encode("utf-8")).decode("ascii")
    command = (
        'python -c "import base64;'
        f"exec(base64.b64decode('{payload}').decode('utf-8'))\""
    )
    return await execute_command(command=command, timeout=timeout)




registry.register(
    name="read_file",
    description=(
        "Read a text file from the workspace with pagination. Use `offset`/`limit` to page "
        "through large files; a truncated result says so in a trailer and names the offset to "
        "continue from. **Prefer `grep_files`/`glob_files` to locate the interesting region "
        "first**: a read returns at most ~64KB with over-long lines clipped, so pulling a whole "
        "large file page by page to find one function wastes the context you need for the work "
        "itself. Read the window around what you actually need."
    ),
    parameters={
        "type": "object",
        "properties": {
            "path": {"type": "string", "description": "File path relative to the workspace root"},
            "offset": {"type": "integer", "default": 0, "description": "Line to start from (0-based)"},
            "limit": {
                "type": "integer",
                "default": 2000,
                "description": "Max lines to return (default 2000)",
            },
        },
        "required": ["path"],
    },
    handler=read_file,
    concurrency_safe=True,
)

registry.register(
    name="write_file",
    description=(
        "Write text to a file in the workspace (parent directories are created). "
        "This is for work-in-progress files; to hand the user a file they can open or "
        "download, use media_create instead. "
        "**If the content is too large for one response** (your output is capped by "
        "max_tokens), write the first chunk normally, then send the remaining chunks with "
        "`append=true` — do NOT retry the whole call, it will be truncated again."
    ),
    parameters={
        "type": "object",
        "properties": {
            "path": {"type": "string", "description": "File path relative to the workspace root"},
            "content": {"type": "string", "description": "Content to write (one chunk when appending)"},
            "append": {
                "type": "boolean",
                "default": False,
                "description": "Append to the file instead of overwriting it (use for chunked writes)",
            },
        },
        "required": ["path", "content"],
    },
    handler=write_file,
)

registry.register(
    name="shell_exec",
    description=(
        "Run a shell command in the sandbox. The working directory is always the workspace "
        "(it cannot be changed). Returns stdout/stderr/exit_code."
    ),
    parameters={
        "type": "object",
        "properties": {
            "command": {"type": "string", "description": "Shell command to run"},
            "timeout": {"type": "integer", "default": 30, "description": "Timeout in seconds"},
        },
        "required": ["command"],
    },
    handler=execute_command,
)

registry.register(
    name="grep_files",
    description=(
        "Regex-search file contents under a workspace directory. **Start here when you do not "
        "already know where something lives** — locating first and then reading a window costs "
        "a fraction of the tokens of opening files to find out. Returns `path`/`line`/`text` per "
        "match with match lines clipped to a byte budget; treat it as an index, then call "
        "`read_file` with `offset` to read the surrounding code.\n"
        "**Paging**: hits come in one stable order (newest file first, then path, then line). "
        "Each page reports `offset`, `next_offset`, `eof` and `total`; when `eof` is false, call "
        "again with `offset=next_offset` — the pages concatenate to the full hit list, so you "
        "never have to invent a narrower regex just to see the rest.\n"
        "**Over the cap**: the order is an explicit deployment policy (default keeps the most "
        "recently modified hits; a repo-wide sampling policy is also available). When hits "
        "exceed what one page can carry, the trailer says which policy was applied and gives a "
        "`result_ref` locator for the complete list (`read_tool_result`)."
    ),
    parameters={
        "type": "object",
        "properties": {
            "query": {"type": "string", "description": "Regular expression to match against each line"},
            "root": {"type": "string", "default": ".", "description": "Directory to search under (relative to the workspace)"},
            "glob": {"type": "string", "default": "", "description": "Only scan files matching this glob (e.g. '*.py')"},
            "max_results": {"type": "integer", "default": 200, "description": "Max matches returned per page (default 200)"},
            "offset": {
                "type": "integer",
                "default": 0,
                "description": (
                    "Hit index to start from (0-based, in the documented stable order). "
                    "Pass the `next_offset` of the previous page to continue."
                ),
            },
        },
        "required": ["query"],
    },
    handler=grep_files,
    concurrency_safe=True,
)

registry.register(
    name="search_files",
    description="Search files by glob pattern",
    parameters={
        "type": "object",
        "properties": {
            "pattern": {"type": "string"},
            "root": {"type": "string", "default": "."},
            "max_results": {"type": "integer", "default": 200},
        },
        "required": ["pattern"],
    },
    handler=search_files,
    concurrency_safe=True,
)

registry.register(
    name="outline_file",
    description=(
        "List the definition lines (functions / classes / types) of a source file with their "
        "line numbers, **without** returning the body. Call this before `read_file` on any file "
        "you have not read: one outline call usually replaces several paged reads, and each "
        "avoided read is a saved round trip. Then `read_file(path, offset=line)` at the entry you "
        "want. Treat it as an index — regex-based rules can miss or over-report (`fallback: true` "
        "means this extension has no dedicated rule)."
    ),
    parameters={
        "type": "object",
        "properties": {
            "path": {"type": "string", "description": "File path relative to the workspace"},
            "max_lines": {
                "type": "integer",
                "default": OUTLINE_MAX_LINES,
                "description": "Stop after this many definition lines",
            },
        },
        "required": ["path"],
    },
    handler=outline_file,
    concurrency_safe=True,
)

registry.register(
    name="execute_python",
    description=(
        "Run a short Python snippet in the sandbox. The code is passed as base64 so quoting "
        "works identically on every platform. For multi-step work that should call several "
        "tools in one shot, prefer run_code."
    ),
    parameters={
        "type": "object",
        "properties": {
            "code": {"type": "string", "description": "Python source to execute"},
            "timeout": {"type": "integer", "default": 30, "description": "Timeout in seconds"},
        },
        "required": ["code"],
    },
    handler=execute_python,
)

registry.register(
    name="read_image",
    description=(
        "Read an image file (PNG/JPEG/GIF/WebP, sniffed from the bytes rather than the "
        "extension) as a base64 data-URL for vision-capable models. Images larger than "
        "MAX_DIM (1568px) are downscaled to fit before encoding."
    ),
    parameters={
        "type": "object",
        "properties": {
            "path": {"type": "string", "description": "Image path relative to the workspace root"},
            "max_bytes": {
                "type": "integer",
                "default": 10485760,
                "description": "Max image bytes (default 10 MB)",
            },
        },
        "required": ["path"],
    },
    handler=read_image,
    concurrency_safe=True,
)
