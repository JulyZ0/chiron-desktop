from __future__ import annotations

import hashlib
import json
from collections import deque
from dataclasses import dataclass
from typing import Any

from app.agent.tool_policy import args_hash

REPEAT = "repeat"
NO_PROGRESS = "no_progress"
OSCILLATION = "oscillation"

WINDOW = 12

DEFAULT_REPEAT_THRESHOLD = 3
DEFAULT_NO_PROGRESS_THRESHOLD = 3
DEFAULT_OSCILLATION_THRESHOLD = 4


@dataclass
class LoopVerdict:

    kind: str = ""
    count: int = 0
    detail: str = ""

    @property
    def hit(self) -> bool:
        return bool(self.kind)

    def __bool__(self) -> bool:
        return self.hit


def _result_digest(result: Any) -> str:
    try:
        payload = json.dumps(result, ensure_ascii=False, sort_keys=True, default=str)
    except Exception:  # noqa: BLE001 - 不可序列化时退化为 str
        payload = str(result)
    return hashlib.sha256(payload.encode("utf-8")).hexdigest()[:32]


class LoopGuard:

    def __init__(
        self,
        *,
        repeat_threshold: int = DEFAULT_REPEAT_THRESHOLD,
        no_progress_threshold: int = DEFAULT_NO_PROGRESS_THRESHOLD,
        oscillation_threshold: int = DEFAULT_OSCILLATION_THRESHOLD,
    ) -> None:
        self._repeat_threshold = max(0, repeat_threshold)
        self._no_progress_threshold = max(0, no_progress_threshold)
        self._oscillation_threshold = max(0, oscillation_threshold)
        self._calls: deque[str] = deque(maxlen=WINDOW)
        self._results: deque[str] = deque(maxlen=WINDOW)


    def observe_call(self, tool_name: str, args: Any) -> LoopVerdict:
        if isinstance(args, str):
            try:
                args = json.loads(args)
            except Exception:  # noqa: BLE001 - 半截 JSON 按空参数（与栅栏的拒绝策略一致）
                args = {}
        self._calls.append(f"{tool_name}|{args_hash(tool_name, args)}")
        return self._detect_repeat() or self._detect_oscillation()

    def observe_result(self, result: Any) -> LoopVerdict:
        self._results.append(_result_digest(result))
        return self._detect_no_progress()

    def reset(self) -> None:
        self._calls.clear()
        self._results.clear()

    def configure(
        self,
        *,
        no_progress_threshold: int | None = None,
    ) -> None:
        if no_progress_threshold is not None:
            self._no_progress_threshold = max(0, int(no_progress_threshold))


    def _detect_repeat(self) -> LoopVerdict:
        n = self._repeat_threshold
        tail = list(self._calls)
        if n <= 0 or len(tail) < n:
            return LoopVerdict()
        recent = tail[-n:]
        if len(set(recent)) != 1:
            return LoopVerdict()
        name = recent[0].split("|", 1)[0]
        return LoopVerdict(
            REPEAT,
            count=n,
            detail=f"same call repeated {n} times in a row: {name}",
        )

    def _detect_no_progress(self) -> LoopVerdict:
        m = self._no_progress_threshold
        tail = list(self._results)
        if m <= 0 or len(tail) < m:
            return LoopVerdict()
        if len(set(tail[-m:])) != 1:
            return LoopVerdict()
        return LoopVerdict(
            NO_PROGRESS,
            count=m,
            detail=f"last {m} tool calls returned identical results (no new information)",
        )

    def _detect_oscillation(self) -> LoopVerdict:
        k = self._oscillation_threshold
        tail = list(self._calls)
        if k <= 0 or len(tail) < k:
            return LoopVerdict()
        recent = tail[-k:]
        if len(set(recent)) != 2:
            return LoopVerdict()
        if any(recent[i] == recent[i + 1] for i in range(len(recent) - 1)):
            return LoopVerdict()
        return LoopVerdict(
            OSCILLATION,
            count=k,
            detail=f"alternating between two calls for {k} steps without new information",
        )


LOOP_HINTS = {
    REPEAT: (
        "你正在重复同一次工具调用（连续 {count} 次）。若结果确实没有变化，请改变做法："
        "换一个工具或参数、或直接用已有信息作答；不要再次发同一个调用。"
    ),
    NO_PROGRESS: (
        "最近 {count} 次工具调用的结果完全相同，说明这条路没有带来新信息。"
        "请换一种方式获取所需信息，或基于现有信息直接给出结论。"
    ),
    OSCILLATION: (
        "你在两种工具调用之间来回切换了 {count} 次，没有任何进展。"
        "请停下来判断：缺的是信息还是判断？需要信息就换渠道，不需要就直接作答。"
    ),
}


def loop_hint(verdict: LoopVerdict) -> str:
    template = LOOP_HINTS.get(verdict.kind, "")
    if not template:
        return ""
    return template.format(count=verdict.count)
