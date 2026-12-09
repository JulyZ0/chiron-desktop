from __future__ import annotations

from collections.abc import Iterable

_MAX_LISTED = 12


def _fmt(names: list[str]) -> str:
    if len(names) <= _MAX_LISTED:
        return ", ".join(f"`{n}`" for n in names)
    head = ", ".join(f"`{n}`" for n in names[:_MAX_LISTED])
    return f"{head} … (+{len(names) - _MAX_LISTED} more)"


def render_tool_change_notice(
    *,
    previous: Iterable[str],
    current: Iterable[str],
) -> str:
    prev = {str(n) for n in previous if str(n)}
    cur = {str(n) for n in current if str(n)}
    added = sorted(cur - prev)
    removed = sorted(prev - cur)
    if not added and not removed:
        return ""

    lines = [
        "## Tool set changed",
        "",
        "The set of tools available in this conversation changed since your previous "
        f"turn (now {len(cur)} tool(s)). Anything you remember about the previous set "
        "may be stale:",
    ]
    if added:
        lines.append(f"- **Now available:** {_fmt(added)}")
    if removed:
        lines.append(f"- **No longer available:** {_fmt(removed)}")
    lines += [
        "",
        "The tool list in this request is the truth. For something you cannot see but "
        "suspect exists, call `tool_search`; do not call a tool from memory.",
    ]
    return "\n".join(lines)
