from __future__ import annotations

import difflib
import re
from typing import Any

from app.tools.registry import registry

MAX_FILE_BYTES = 2 * 1024 * 1024

MAX_DIFF_LINES_PER_FILE = 40

DEFAULT_MAX_FILES = 50
DEFAULT_MAX_REPLACEMENTS = 1000

MAX_PREVIEW_LINES = 10


def _preview_hits(original: str, regex: re.Pattern[str]) -> list[tuple[int, str]]:
    lines = original.splitlines()
    hits: dict[int, str] = {}
    for m in regex.finditer(original):
        lineno = original.count("\n", 0, m.start()) + 1
        if lineno not in hits and 0 < lineno <= len(lines):
            hits[lineno] = lines[lineno - 1]
    return sorted(hits.items())


def _preview_lines(lines: list[tuple[int, str]]) -> list[str]:
    shown = [f"  {n}: {text}" for n, text in lines[:MAX_PREVIEW_LINES]]
    if len(lines) > MAX_PREVIEW_LINES:
        shown.append(f"  … (+{len(lines) - MAX_PREVIEW_LINES} more matching lines)")
    return shown


def _truncate_diff(diff: str) -> str:
    rows = diff.splitlines()
    if len(rows) <= MAX_DIFF_LINES_PER_FILE:
        return diff
    kept = rows[:MAX_DIFF_LINES_PER_FILE]
    kept.append(f"… (diff truncated: {len(rows) - MAX_DIFF_LINES_PER_FILE} more lines)")
    return "\n".join(kept)


async def replace_in_files(
    pattern: str,
    replacement: str,
    glob: str = "",
    root: str = ".",
    dry_run: bool = True,
    fixed: bool = False,
    max_files: int = DEFAULT_MAX_FILES,
    max_replacements: int = DEFAULT_MAX_REPLACEMENTS,
) -> dict[str, Any]:
    from app.agent import undo_stack
    from app.backends.context import get_backend
    from app.tools.context import get_session_id
    from app.tools.fs_guard import check_before_write
    from app.tools.sandbox import safe_join

    if not pattern:
        return {"error": "pattern must not be empty"}

    source = re.escape(pattern) if fixed else pattern
    try:
        regex = re.compile(source, re.MULTILINE)
    except re.error as exc:
        return {"error": f"invalid pattern: {exc}"}

    try:
        safe_join(root or ".")
    except ValueError:
        return {"error": "path escapes sandbox"}

    backend = get_backend()
    try:
        globbed = await backend.glob(f"**/{glob or '*'}", path=root or ".")
    except ValueError:
        return {"error": "path escapes sandbox"}
    if globbed.error:
        return {"error": globbed.error}

    candidates: list[str] = []
    for path in globbed.paths:
        info = await backend.stat(path)
        if info is None or not info.is_file:
            continue
        candidates.append(path)
    candidates.sort()

    files: list[dict[str, Any]] = []
    scanned = 0
    matched = 0
    total_replacements = 0
    skipped: list[dict[str, str]] = []
    truncated = False

    for path in candidates:
        if matched >= max_files:
            truncated = True
            break
        if total_replacements >= max_replacements:
            truncated = True
            break

        info = await backend.stat(path)
        if info is not None and info.size > MAX_FILE_BYTES:
            skipped.append(
                {
                    "path": path,
                    "reason": f"larger than {MAX_FILE_BYTES // 1024}KB",
                }
            )
            continue

        read = await backend.read(path, limit=0)
        if read.error:
            skipped.append({"path": path, "reason": read.error[:120]})
            continue
        scanned += 1
        original = read.content

        if "\x00" in original:
            skipped.append({"path": path, "reason": "looks like a binary file (contains NUL)"})
            continue

        occurrences = len(regex.findall(original))
        if occurrences == 0:
            continue

        matched += 1
        remaining = max_replacements - total_replacements
        if occurrences > remaining:
            count = [0]

            def _limited(
                m: re.Match[str], _limit: int = remaining, _count: list[int] = count
            ) -> str:
                _count[0] += 1
                if _count[0] > _limit:
                    return m.group(0)
                return m.expand(replacement) if not fixed else replacement

            modified = regex.sub(_limited, original)
            applied = min(occurrences, remaining)
            total_replacements += applied
            truncated = True
        else:
            if fixed:
                modified = regex.sub(lambda _m: replacement, original)
            else:
                modified = regex.sub(replacement, original)
            applied = occurrences
            total_replacements += occurrences

        entry: dict[str, Any] = {
            "path": path,
            "matches": occurrences,
            "replacements": applied,
        }

        if dry_run:
            entry["preview"] = _preview_lines(_preview_hits(original, regex))
            files.append(entry)
            continue

        from app.isolation_policy import credential_write_denial

        secret_denial = credential_write_denial(path)
        if secret_denial:
            entry["error"] = secret_denial
            entry.pop("replacements", None)
            files.append(entry)
            total_replacements -= applied
            matched -= 1
            continue
        target = safe_join(path)
        conflict = check_before_write(target)
        if conflict:
            entry["error"] = conflict
            entry.pop("replacements", None)
            files.append(entry)
            total_replacements -= applied
            matched -= 1
            continue

        undo_note = await undo_stack.snapshot_before_write(
            get_session_id(), target, "replace_in_files"
        )
        written = await backend.write(path, modified)
        if written.error:
            entry["error"] = written.error
            files.append(entry)
            total_replacements -= applied
            matched -= 1
            continue

        diff = "".join(
            difflib.unified_diff(
                original.splitlines(keepends=True),
                modified.splitlines(keepends=True),
                fromfile=f"a/{path}",
                tofile=f"b/{path}",
            )
        )
        entry["diff"] = _truncate_diff(diff)
        if undo_note:
            entry["undo_warning"] = undo_note
        files.append(entry)

    result: dict[str, Any] = {
        "dry_run": dry_run,
        "files_scanned": scanned,
        "files_matched": matched,
        "replacements": total_replacements,
        "files": files,
    }
    if skipped:
        result["skipped"] = skipped
    if truncated:
        result["truncated"] = True
        result["note"] = (
            "stopped at the file/replacement budget; narrow `glob` or `root` and run "
            "again for the rest — this call did NOT cover everything"
        )
    if dry_run and files:
        result["next"] = (
            "Review the previews above. If the hit set is right, call again with "
            "`dry_run=false` to apply; the same `pattern`/`glob`/`root` will select the "
            "same files."
        )
    return result


registry.register(
    name="replace_in_files",
    description=(
        "Find-and-replace across many files in one call (regex or literal), with a "
        "dry-run preview by default. **Use this instead of many `edit_file` calls when "
        "the same change applies to several places or several files** — renaming a "
        "symbol, updating an import path, changing a signature. `edit_file` demands a "
        "unique `old_string`, which is exactly what blocks multi-site edits. Previews "
        "first (dry_run defaults to true), then call again with `dry_run=false` to apply. "
        "Matches against whole file contents, so patterns may span lines."
    ),
    parameters={
        "type": "object",
        "properties": {
            "pattern": {
                "type": "string",
                "description": "Regex to find (a literal string when fixed=true)",
            },
            "replacement": {
                "type": "string",
                "description": "Replacement text; supports \\\\1 backreferences in regex mode",
            },
            "glob": {
                "type": "string",
                "default": "",
                "description": "Only touch files matching this glob (e.g. '*.py'); empty = all",
            },
            "root": {
                "type": "string",
                "default": ".",
                "description": "Directory to search under (relative to the workspace)",
            },
            "dry_run": {
                "type": "boolean",
                "default": True,
                "description": "Preview only; set false to actually write the changes",
            },
            "fixed": {
                "type": "boolean",
                "default": False,
                "description": "Treat pattern as a literal string instead of a regex",
            },
            "max_files": {
                "type": "integer",
                "default": DEFAULT_MAX_FILES,
                "description": "Stop after touching this many files",
            },
            "max_replacements": {
                "type": "integer",
                "default": DEFAULT_MAX_REPLACEMENTS,
                "description": "Stop after this many individual replacements",
            },
        },
        "required": ["pattern", "replacement"],
    },
    handler=replace_in_files,
)
