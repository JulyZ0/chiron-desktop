from __future__ import annotations

from typing import Any

_HEADER = "## 本轮是宿主自动续跑"


def _as_int(value: Any) -> int:
    if isinstance(value, bool):
        return 0
    if isinstance(value, int):
        return value if value > 0 else 0
    if isinstance(value, float) and value.is_integer():
        return int(value) if value > 0 else 0
    return 0


def render_goal_context(raw: Any) -> str:
    if raw is None or raw is False:
        return ""
    if isinstance(raw, dict):
        if not raw:
            return ""
    elif raw is not True:
        return ""

    meta = raw if isinstance(raw, dict) else {}
    lines = [
        _HEADER,
        "这不是用户的新提问，而是宿主在你上一段没做完之后自动接上的下一段。"
        "用户那句话仍然是这一整条任务的目标，你不需要重新确认需求，也不要把它当成新话题。",
    ]

    round_no = _as_int(meta.get("round"))
    if round_no:
        lines.append(f"这是同一条任务的第 {round_no} 个续跑段。")

    axis = meta.get("budget_axis")
    if isinstance(axis, str) and axis.strip():
        lines.append(
            f"上一段是因为 `{axis.strip()}` 这一档额度用完而中止的 —— 那不是失败，"
            "已完成的改动与工具结果都已保存。新的一段同样有额度上限，所以请优先收尾，"
            "不要重做已完成的部分，也不要为了确认状态而重读整个仓库。"
        )

    pending = _as_int(meta.get("pending"))
    if pending:
        lines.append(
            f"任务清单上还有 {pending} 项没有完成。宿主已把具体欠项写在用户消息里："
            "照着那份清单推进，每完成一项就把它的 status 改成 completed。"
        )

    lines.append(
        "如果这一段的额度再次用完，宿主还会接下一段 —— 你只要如实说明做到哪一步、"
        "还差什么，不需要为中止道歉，也不要假装任务已经完成。"
    )
    return "\n".join(lines)
