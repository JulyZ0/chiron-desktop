from __future__ import annotations

import hashlib
from collections.abc import Iterable, Sequence
from dataclasses import dataclass
from enum import StrEnum


class Verdict(StrEnum):

    CONTINUE = "continue"
    NUDGE = "nudge"
    SUGGEST_STOP = "suggest_stop"


DEFAULT_NUDGE_AFTER = 2

DEFAULT_STOP_AFTER = 4


@dataclass(frozen=True)
class Sample:

    turn_id: str = ""
    turn_status: str = ""
    content_digest: str = ""
    tool_digest: str = ""
    message_count: int = 0

    @property
    def usable(self) -> bool:
        return bool(self.turn_id) and self.turn_status == "running" and bool(self.content_digest)


@dataclass(frozen=True)
class Assessment:

    verdict: Verdict = Verdict.CONTINUE
    stalled: int = 0
    reason: str = ""


def digest(parts: Iterable[str]) -> str:
    joined = "\x00".join(str(p).strip() for p in parts)
    return hashlib.sha256(joined.encode("utf-8")).hexdigest()[:32]


def _stalled_tail(usable: Sequence[Sample]) -> int:
    if not usable:
        return 0
    tail = usable[-1]
    count = 1
    for prev in reversed(usable[:-1]):
        if (
            prev.content_digest == tail.content_digest
            and prev.tool_digest == tail.tool_digest
            and prev.message_count == tail.message_count
        ):
            count += 1
        else:
            break
    return count


def assess(
    samples: Sequence[Sample],
    *,
    nudge_after: int = DEFAULT_NUDGE_AFTER,
    stop_after: int = DEFAULT_STOP_AFTER,
) -> Assessment:
    if nudge_after <= 0 and stop_after <= 0:
        return Assessment(Verdict.CONTINUE, 0, "watchdog thresholds disabled")

    usable = [s for s in samples if s.usable]
    if len(usable) < 2:
        return Assessment(Verdict.CONTINUE, 0, "insufficient samples")

    stalled = _stalled_tail(usable)
    if stop_after > 0 and stalled >= stop_after:
        return Assessment(
            Verdict.SUGGEST_STOP,
            stalled,
            f"{stalled} consecutive samples with no new content or tool calls",
        )
    if nudge_after > 0 and stalled >= nudge_after:
        return Assessment(
            Verdict.NUDGE,
            stalled,
            f"{stalled} consecutive samples with no new content or tool calls",
        )
    return Assessment(Verdict.CONTINUE, stalled, "")


NUDGE_MESSAGE = (
    "【进度检查】最近 {stalled} 次采样里，你的回复内容和工具调用都没有变化，"
    "看上去没有向目标推进。请先判断当前卡在哪一步：缺信息就换渠道获取，"
    "缺判断就直接给出结论或说明阻塞点；不要重复已经证明无效的做法。"
)


def nudge_text(assessment: Assessment) -> str:
    if assessment.verdict is not Verdict.NUDGE:
        return ""
    return NUDGE_MESSAGE.format(stalled=assessment.stalled)
