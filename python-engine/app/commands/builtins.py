from __future__ import annotations

from typing import Any

from app.commands.registry import CommandContext, registry
from app.tools.context import to_tenant_int



async def _help(args: str, ctx: CommandContext | None) -> str:
    cmds = registry.list_commands()
    lines = ["Available commands:\n"]
    for cmd in cmds:
        lines.append(f"  /{cmd.name:<20s} {cmd.description}")
    return "\n".join(lines)




async def _clear(args: str, ctx: CommandContext | None) -> str:
    if ctx is not None:
        ctx.history.clear()
    return "Conversation history cleared."




async def _compact(args: str, ctx: CommandContext | None) -> str:
    if ctx is None or not ctx.history:
        return "No conversation to compact."

    from dataclasses import replace

    from app.agent.compaction import CompactionConfig, _compact_messages, _estimate_tokens

    cfg = replace(
        CompactionConfig(model=ctx.model or ""),
        threshold_ratio=0.0,
        snipe_ratio=0.0,
        strategy="auto",
        max_messages=max(4, len(ctx.history) // 2),
    )
    before_tokens = _estimate_tokens(ctx.history, cfg.model)
    before_count = len(ctx.history)
    compacted = _compact_messages(list(ctx.history), cfg)
    after_tokens = _estimate_tokens(compacted, cfg.model)

    if after_tokens >= before_tokens:
        return "当前对话没有可压缩的内容（历史很短，或已在预算内）。"

    ctx.history[:] = compacted
    return (
        f"Compacted {before_count} → {len(compacted)} messages, "
        f"{before_tokens} → {after_tokens} tokens "
        f"(saved {before_tokens - after_tokens})."
    )




async def _model(args: str, ctx: CommandContext | None) -> str:
    if not args.strip():
        current = ctx.model if ctx else "unknown"
        return f"Current model: {current}. Usage: /model <name>"
    if ctx is not None:
        ctx.model = args.strip()
    return f"Model switched to: {args.strip()}"




async def _temperature(args: str, ctx: CommandContext | None) -> str:
    if not args.strip():
        current = ctx.temperature if ctx else "unknown"
        return f"Current temperature: {current}. Usage: /temperature <0.0-2.0>"
    try:
        value = float(args.strip())
    except ValueError:
        return f"Invalid temperature: {args.strip()}. Must be a number."
    if not 0.0 <= value <= 2.0:
        return f"Temperature must be between 0.0 and 2.0, got {value}."
    if ctx is not None:
        ctx.temperature = value
    return f"Temperature set to {value}."




async def _think(args: str, ctx: CommandContext | None) -> str:
    if ctx is not None:
        ctx.metadata["mode"] = "think"
    return "Entered thinking mode. The agent will plan before acting."




async def _act(args: str, ctx: CommandContext | None) -> str:
    if ctx is not None:
        ctx.metadata["mode"] = "act"
    return "Exited thinking mode. The agent will now take actions."




async def _skill(args: str, ctx: CommandContext | None) -> str:
    name = args.strip()
    if not name:
        return "Usage: /skill <name>"
    if ctx is not None:
        ctx.metadata["active_skill"] = name
    return f"Skill '{name}' loaded."




async def _memory(args: str, ctx: CommandContext | None) -> str:
    query = args.strip()
    from app.memory.service import get_service

    svc = get_service()
    if svc is None:
        return "Memory service not available (database not connected)."

    user_id = ""
    raw_tenant: Any = 0
    if ctx is not None:
        raw_tenant = ctx.metadata.get("tenant_id", 0)
        user_id = ctx.metadata.get("user_id", "")
    tenant_id = to_tenant_int(raw_tenant)
    if not user_id:
        return "User context missing — cannot access memory."

    if not query:
        data = await svc.list_entries(tenant_id, user_id)
        if data["total"] == 0:
            return "No memories stored yet."
        lines = [f"Stored memories ({data['total']} entries):"]
        counts = data.get("counts", {})
        for slot, cnt in counts.items():
            if cnt:
                lines.append(f"  {slot}: {cnt}")
        for e in data["entries"][:20]:
            lines.append(f"  [{e['slot']}] {e['key']}: {e['value']}")
        return "\n".join(lines)

    data = await svc.search(tenant_id, user_id, query=query)
    if data["count"] == 0:
        return f"No memories found for '{query}'."
    lines = [f"Memory search '{query}' ({data['count']} hits, {data['mode']} mode):"]
    for r in data["results"]:
        lines.append(
            f"  [{r['slot']}] {r['key']}: {r['value']} (score={r.get('score', 0):.2f})"
        )
    return "\n".join(lines)




async def _context(args: str, ctx: CommandContext | None) -> str:
    parts = ["Current context:"]
    if ctx is not None:
        parts.append(f"  Model:       {ctx.model or '(not set)'}")
        parts.append(f"  Temperature: {ctx.temperature}")
        parts.append(f"  Mode:        {ctx.metadata.get('mode', 'act')}")
        parts.append(f"  Skill:       {ctx.metadata.get('active_skill', '(none)')}")
        parts.append(f"  History:     {len(ctx.history)} messages")
    else:
        parts.append("  (no context available)")
    return "\n".join(parts)




async def _cost(args: str, ctx: CommandContext | None) -> str:
    total = sum(len(m.get("content", "")) for m in (ctx.history if ctx else []))
    parts = [
        "Token usage (approximate):",
        f"  Total characters in history: {total}",
        "  (Detailed token counting requires the LLM gateway.)",
    ]
    return "\n".join(parts)




async def _undo(args: str, ctx: CommandContext | None) -> str:
    from app.agent import undo_stack
    from app.tools.context import get_session_id

    session_id = get_session_id()
    if not session_id:
        return "没有活动会话，无法撤销。"

    detail, snapshot = await undo_stack.pop_and_restore(session_id)
    if snapshot is None or detail is None:
        return "没有可撤销的文件写入（快照保留 24 小时，最多 20 步）。"
    return f"已撤销 {snapshot.tool}：{detail}"




async def _retry(args: str, ctx: CommandContext | None) -> str:
    if ctx is not None:
        ctx.metadata["retry"] = True
    return "Retrying last agent response..."



_BUILTINS: list[tuple[str, str, Any]] = [
    ("help", "List all available commands", _help),
    ("clear", "Clear conversation history", _clear),
    ("compact", "Compress/summarize conversation context", _compact),
    ("model", "Switch LLM model (/model <name>)", _model),
    ("temperature", "Adjust temperature (/temperature <val>)", _temperature),
    ("think", "Enter thinking/plan mode", _think),
    ("act", "Exit thinking mode, start acting", _act),
    ("skill", "Load a skill (/skill <name>)", _skill),
    ("memory", "Search or list memories (/memory [query])", _memory),
    ("context", "Show current context", _context),
    ("cost", "Show token usage and cost", _cost),
    ("undo", "Undo last file edit", _undo),
    ("retry", "Retry last agent response", _retry),
]


def register_builtins() -> None:
    for name, desc, handler in _BUILTINS:
        registry.register(name, desc, handler)
