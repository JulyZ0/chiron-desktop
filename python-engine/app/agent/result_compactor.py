from __future__ import annotations

import json
import re
from dataclasses import dataclass
from typing import Any

INLINE_LIMIT = 16 * 1024
SUMMARY_LIMIT = 256 * 1024

INLINE = "inline"
COMPACT = "compact"
REF_ONLY = "ref_only"

CLIP_NONE = "none"
CLIP_BYTE_CAP = "byte_cap"
CLIP_HEAD_TAIL = "head_tail"

STRATEGY_JSON = "json"
STRATEGY_LINES = "lines"
STRATEGY_PATHS = "paths"
STRATEGY_HEAD_TAIL = "head_tail"

_IMPORTANT_LINE_RE = re.compile(
    r"(?i)\b(error|failed|failure|exception|traceback|denied|timeout|panic|warning|fatal)\b"
    r"|错误|失败|异常|警告|报错"
)

_PATH_LINE_RE = re.compile(r"^[^\s]*[/\\][^\s]*$")


@dataclass(frozen=True)
class Compaction:

    text: str
    tier: str
    strategy: str
    clip_reason: str = CLIP_NONE
    original_bytes: int = 0


def classify(text: str) -> str:
    size = len(text.encode("utf-8"))
    if size <= INLINE_LIMIT:
        return INLINE
    if size <= SUMMARY_LIMIT:
        return COMPACT
    return REF_ONLY


def compact(text: str, *, budget_chars: int = 3000) -> Compaction:
    size = len(text.encode("utf-8"))
    tier = classify(text)

    stripped = text.lstrip()
    if stripped[:1] in "{[":
        parsed = _try_json(text)
        if parsed is not None:
            out, clip = _summarize_json(parsed, budget_chars)
            return Compaction(out, tier, STRATEGY_JSON, clip, size)

    lines = text.splitlines()
    if len(lines) >= 8:
        if _looks_like_path_list(lines):
            out, clip = _summarize_paths(lines, budget_chars)
            return Compaction(out, tier, STRATEGY_PATHS, clip, size)
        out, clip = _summarize_lines(lines, budget_chars)
        return Compaction(out, tier, STRATEGY_LINES, clip, size)

    out, clip = _head_tail(text, budget_chars)
    return Compaction(out, tier, STRATEGY_HEAD_TAIL, clip, size)


def summarize(text: str, *, budget_chars: int = 3000) -> str:
    return compact(text, budget_chars=budget_chars).text




def _try_json(text: str) -> Any:
    try:
        return json.loads(text)
    except Exception:  # noqa: BLE001 - 不是合法 JSON 就走行文本路径
        return None


def _summarize_json(value: Any, budget_chars: int) -> tuple[str, str]:
    head = f"JSON {type(value).__name__}"
    if isinstance(value, dict):
        parts = [f"{head}（{len(value)} 个键）"]
        for key in list(value)[:20]:
            parts.append(f"  - {key}: {_shape(value[key])}")
            if sum(len(p) for p in parts) > budget_chars:
                parts.append("  …（其余键省略）")
                break
        return "\n".join(parts), CLIP_NONE
    if isinstance(value, list):
        parts = [f"JSON 数组（{len(value)} 项）"]
        for index, item in enumerate(value[:3]):
            parts.append(f"  - [{index}]: {_shape(item)}")
        if len(value) > 3:
            parts.append(f"  …（其余 {len(value) - 3} 项省略）")
        return "\n".join(parts), CLIP_NONE

    text = json.dumps(value, ensure_ascii=False, default=str)
    return _head_tail(f"{head}: {text}", budget_chars)


def _shape(value: Any) -> str:
    if isinstance(value, dict):
        return f"object({len(value)} keys)"
    if isinstance(value, list):
        preview = ", ".join(_short(v, 40) for v in value[:2])
        return f"array({len(value)}){f' e.g. {preview}' if preview else ''}"
    if isinstance(value, str):
        size = len(value.encode("utf-8"))
        return f"str({size}B) {_short(value, 80)}"
    return f"{type(value).__name__}={_short(value, 40)}"


def _short(value: Any, limit: int) -> str:
    text = " ".join(str(value).split())
    return text if len(text) <= limit else text[:limit] + "…"


def _summarize_lines(lines: list[str], budget_chars: int) -> tuple[str, str]:
    total = len(lines)
    important = [
        (index + 1, line) for index, line in enumerate(lines) if _IMPORTANT_LINE_RE.search(line)
    ][:10]

    parts = [f"共 {total} 行；下面按「开头 / 关键行 / 结尾」摘要（非原文全文）"]
    parts.append("--- 开头 ---")
    parts.extend(lines[:3])
    if important:
        parts.append(f"--- 关键行（error/warn/失败，共命中 {len(important)} 条）---")
        parts.extend(f"[L{number}] {line}" for number, line in important)
    else:
        parts.append("--- 关键行：无 error/warn/失败 命中 ---")
    parts.append("--- 结尾 ---")
    parts.extend(lines[-3:])

    text = "\n".join(parts)
    if len(text) <= budget_chars:
        return text, CLIP_NONE
    return text[:budget_chars] + "\n…（摘要本身已截断）", CLIP_BYTE_CAP


def _summarize_paths(lines: list[str], budget_chars: int) -> tuple[str, str]:
    entries = [line.strip() for line in lines if line.strip()]
    directories: dict[str, int] = {}
    for path in entries:
        normalized = path.replace("\\", "/")
        top = normalized.rsplit("/", 1)[0] if "/" in normalized else "."
        directories[top] = directories.get(top, 0) + 1

    parts = [f"文件列表：共 {len(entries)} 项，分布在 {len(directories)} 个目录"]
    for directory, count in sorted(directories.items(), key=lambda item: -item[1])[:15]:
        parts.append(f"  - {directory}/: {count} 项")
    parts.append("前 5 项样例：")
    parts.extend(f"  {path}" for path in entries[:5])

    text = "\n".join(parts)
    if len(text) <= budget_chars:
        return text, CLIP_NONE
    return text[:budget_chars] + "\n…（摘要本身已截断）", CLIP_BYTE_CAP


def _looks_like_path_list(lines: list[str]) -> bool:
    sample = [line for line in lines if line.strip()][:20]
    if len(sample) < 8:
        return False
    hits = sum(1 for line in sample if _PATH_LINE_RE.match(line.strip()))
    return hits / len(sample) >= 0.8


def _head_tail(text: str, budget_chars: int) -> tuple[str, str]:
    if len(text) <= budget_chars:
        return text, CLIP_NONE
    head = text[: budget_chars // 2]
    tail = text[-(budget_chars // 2) :]
    dropped = len(text) - len(head) - len(tail)
    return f"{head}\n…（省略 {dropped} 字符）…\n{tail}", CLIP_HEAD_TAIL
