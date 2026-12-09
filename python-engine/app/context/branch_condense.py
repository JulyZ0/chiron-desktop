from __future__ import annotations

import logging
from dataclasses import dataclass, field
from typing import Any

logger = logging.getLogger(__name__)

MIN_COMPRESSIBLE_MESSAGES = 3
DEFAULT_KEEP_TAIL = 4
SUMMARY_MAX_CHARS = 4000
PROMPT_MAX_CHARS = 24000
LLM_MAX_TOKENS = 1500

BRANCH_SUMMARY_PROMPT = """你是"会话裁剪压缩器"。下面给出一段对话历史（时间上更早的部分；
紧接着的最近几轮原文会被单独保留，不在你这里）。

请把它压缩成一份**能让人与模型无缝继续工作的核心上下文**：

必须逐字保留（不得改写、不得翻译）：
- 关键标识符：文件路径、函数/类名、命令、参数、错误码、ID、URL、配置项名
- 用户明确的目标、约束、禁忌与验收标准

必须保留（可用简短句）：
- 已经达成的事实与结论（改了什么、跑通了什么、指标是多少、有什么证据）
- 当前未解决的问题、失败尝试及其原因、下一步

可以丢弃：
- 寒暄与重复确认、探索过程的中间叙述、工具调用的原始输出（只留结论）

输出 Markdown，四段，某段为空则省略：

## 目标
## 已完成
## 关键事实
## 待办

只输出这份摘要本身，不要解释你在做什么。"""

FUTURE_PROMPT_SUFFIX = """

另外：这段历史**之后**还发生过一些对话（附在末尾，用 <后续> 包起来）。
请只额外补一句"后续走向"（≤80 字），用 `## 后续走向` 起一段 —— 不要把它混进上面四段。"""


@dataclass
class CondenseResult:

    summary: str = ""
    condensed: bool = False
    degraded: bool = False
    reason: str = ""
    source_messages: int = 0
    usage: dict[str, Any] = field(default_factory=dict)


def split_head_tail(
    messages: list[dict[str, Any]], keep_tail: int
) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    items = list(messages or [])
    if keep_tail <= 0:
        return items, []
    if keep_tail >= len(items):
        return [], items
    return items[:-keep_tail], items[-keep_tail:]


def render_messages(
    messages: list[dict[str, Any]], limit_chars: int = PROMPT_MAX_CHARS
) -> str:
    lines: list[str] = []
    for msg in messages or []:
        content = msg.get("content")
        if not isinstance(content, str) or not content.strip():
            continue
        lines.append("[{}] {}".format(msg.get("role", "user"), content.strip()))
    text = "\n".join(lines)
    if len(text) <= limit_chars:
        return text
    half = max(1, limit_chars // 2)
    return text[:half] + "\n…（中段省略）…\n" + text[-half:]


def extractive_summary(
    messages: list[dict[str, Any]], max_chars: int = SUMMARY_MAX_CHARS
) -> str:
    parts: list[str] = []
    for msg in messages or []:
        content = msg.get("content")
        if not isinstance(content, str) or not content.strip():
            continue
        first_line = content.strip().splitlines()[0][:200]
        parts.append("- [{}] {}".format(msg.get("role", "user"), first_line))
    body = "\n".join(parts) if parts else "- （无可提取内容）"
    return ("## 已完成（提取式降级摘要：模型不可用，按原话首行保留）\n" + body)[:max_chars]


def _usage_of(resp: Any) -> dict[str, Any]:
    usage = getattr(resp, "usage", None)
    if usage is None:
        return {}
    out: dict[str, Any] = {}
    for key in ("prompt_tokens", "completion_tokens", "total_tokens"):
        value = getattr(usage, key, None)
        if isinstance(value, int):
            out[key] = value
    return out


async def condense_messages(
    *,
    messages: list[dict[str, Any]],
    gateway: Any = None,
    keep_tail: int = DEFAULT_KEEP_TAIL,
    include_future: bool = False,
    future_messages: list[dict[str, Any]] | None = None,
) -> CondenseResult:
    head, _tail = split_head_tail(messages, keep_tail)
    result = CondenseResult(source_messages=len(head))
    if len(head) < MIN_COMPRESSIBLE_MESSAGES:
        result.reason = "compressible_too_small"
        return result
    result.condensed = True

    summary = ""
    use_future = bool(include_future and future_messages)
    if gateway is not None:
        system_prompt = BRANCH_SUMMARY_PROMPT + (FUTURE_PROMPT_SUFFIX if use_future else "")
        user_prompt = render_messages(head)
        if use_future:
            user_prompt += (
                "\n\n<后续>\n"
                + render_messages(future_messages or [])
                + "\n</后续>"
            )
        try:
            from app.config import settings

            resp = await gateway.chat(
                messages=[
                    {"role": "system", "content": system_prompt},
                    {"role": "user", "content": user_prompt},
                ],
                model=settings.default_model,
                max_tokens=LLM_MAX_TOKENS,
            )
            summary = (getattr(resp, "content", "") or "").strip()
            result.usage = _usage_of(resp)
        except Exception as exc:  # noqa: BLE001 - 任何 provider 异常都降级，分支不能因此失败
            logger.warning("branch condense LLM failed, falling back to extractive: %s", exc)
            summary = ""

    if not summary:
        summary = extractive_summary(head)
        result.degraded = True

    result.summary = summary[:SUMMARY_MAX_CHARS]
    return result
