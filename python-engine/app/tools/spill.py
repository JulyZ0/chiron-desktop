from __future__ import annotations

import logging
import uuid
from dataclasses import dataclass
from typing import Any

logger = logging.getLogger(__name__)

SPILL_THRESHOLD_CHARS = 16 * 1024
HEAD_CHARS = 1500
TAIL_CHARS = 1500
MAX_DEPTH = 4

EXEMPT_TOOLS: frozenset[str] = frozenset({"read_tool_result", "read_image"})


@dataclass(frozen=True)
class SpillOutcome:

    text: str
    spilled: bool = False
    result_ref: str = ""
    original_chars: int = 0


def new_result_ref() -> str:
    return f"sp_{uuid.uuid4().hex[:12]}"


def clip_around(
    text: str,
    result_ref: str,
    *,
    head_chars: int = HEAD_CHARS,
    tail_chars: int = TAIL_CHARS,
) -> str:
    head = text[:head_chars]
    tail = text[-tail_chars:]
    dropped = len(text) - len(head) - len(tail)
    return (
        f"{head}\n"
        f"…（已省略 {dropped} 字符，原文共 {len(text)} 字符）…\n"
        f"{tail}\n"
        f'[结果过大已落盘] result_ref="{result_ref}"；需要细节时用 '
        f'read_tool_result(result_ref="{result_ref}", offset=0, limit=8000) 分段取，'
        f"不要重复调用原工具去拿同样的内容。"
    )


async def _store(session_id: str, ref: str, text: str) -> bool:
    try:
        from app.agent import result_store

        return bool(await result_store.store(session_id, ref, text))
    except Exception as e:  # noqa: BLE001 - 落盘是旁路，不能把工具结果一起带走
        logger.warning("tool result spill store failed (ref=%s): %s", ref, e)
        return False


async def spill_text(
    text: str,
    *,
    tool_name: str = "",
    session_id: str = "",
    threshold: int = SPILL_THRESHOLD_CHARS,
) -> SpillOutcome:
    if len(text) <= threshold:
        return SpillOutcome(text)

    ref = new_result_ref()
    if not await _store(session_id, ref, text):
        logger.warning(
            "tool result spill skipped (store unavailable): tool=%s chars=%d",
            tool_name,
            len(text),
        )
        return SpillOutcome(text, original_chars=len(text))

    logger.info(
        "tool result spilled: tool=%s chars=%d ref=%s", tool_name, len(text), ref
    )
    return SpillOutcome(
        text=clip_around(text, ref),
        spilled=True,
        result_ref=ref,
        original_chars=len(text),
    )


async def _spill_node(
    node: Any,
    *,
    path: str,
    refs: list[dict[str, Any]],
    tool_name: str,
    session_id: str,
    threshold: int,
    depth: int,
) -> tuple[Any, bool]:
    if depth > MAX_DEPTH:
        return node, False

    if isinstance(node, str):
        outcome = await spill_text(
            node,
            tool_name=tool_name,
            session_id=session_id,
            threshold=threshold,
        )
        if not outcome.spilled:
            return node, False
        refs.append(
            {
                "field": path or "output",
                "original_chars": outcome.original_chars,
                "result_ref": outcome.result_ref,
            }
        )
        return outcome.text, True

    if isinstance(node, dict):
        rebuilt: dict[Any, Any] = {}
        changed = False
        for key, value in node.items():
            child_path = f"{path}.{key}" if path else str(key)
            new_value, child_changed = await _spill_node(
                value,
                path=child_path,
                refs=refs,
                tool_name=tool_name,
                session_id=session_id,
                threshold=threshold,
                depth=depth + 1,
            )
            rebuilt[key] = new_value
            changed = changed or child_changed
        return (rebuilt if changed else node), changed

    if isinstance(node, (list, tuple)):
        rebuilt_items: list[Any] = []
        changed = False
        for index, item in enumerate(node):
            new_item, child_changed = await _spill_node(
                item,
                path=f"{path}[{index}]",
                refs=refs,
                tool_name=tool_name,
                session_id=session_id,
                threshold=threshold,
                depth=depth + 1,
            )
            rebuilt_items.append(new_item)
            changed = changed or child_changed
        if not changed:
            return node, False
        return (rebuilt_items if isinstance(node, list) else tuple(rebuilt_items)), True

    return node, False


async def apply_spill(
    result: Any,
    *,
    tool_name: str = "",
    session_id: str = "",
    threshold: int = SPILL_THRESHOLD_CHARS,
) -> Any:
    if not isinstance(result, dict):
        return await apply_spill(
            {"output": result},
            tool_name=tool_name,
            session_id=session_id,
            threshold=threshold,
        )
    if result.get("error") or tool_name in EXEMPT_TOOLS:
        return result

    refs: list[dict[str, Any]] = []
    try:
        rebuilt, changed = await _spill_node(
            result,
            path="",
            refs=refs,
            tool_name=tool_name,
            session_id=session_id,
            threshold=threshold,
            depth=0,
        )
    except Exception as e:  # noqa: BLE001 - 出口兜底：宁可原样回吐，也不能丢结果
        logger.warning("tool result spill failed (tool=%s): %s", tool_name, e)
        return result

    if not changed or not refs:
        return result

    main = max(refs, key=lambda item: item["original_chars"])
    out = dict(rebuilt)
    out.setdefault("result_ref", main["result_ref"])
    out["spill"] = {
        "result_ref": main["result_ref"],
        "count": len(refs),
        "fields": refs,
        "note": "被裁字段的原文已落盘；用 read_tool_result(result_ref=...) 分段取回。",
    }
    return out


__all__ = [
    "EXEMPT_TOOLS",
    "HEAD_CHARS",
    "MAX_DEPTH",
    "SPILL_THRESHOLD_CHARS",
    "TAIL_CHARS",
    "SpillOutcome",
    "apply_spill",
    "clip_around",
    "spill_text",
]
