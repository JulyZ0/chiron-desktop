from __future__ import annotations

import asyncio
import logging
import time
from collections import deque
from collections.abc import Awaitable, Callable
from dataclasses import dataclass, field
from typing import Any

logger = logging.getLogger(__name__)

EV_STARTED = "subagent.started"
EV_STATUS = "subagent.status"
EV_REASONING = "subagent.reasoning"
EV_TEXT = "subagent.text"
EV_NOTICE = "subagent.notice"
EV_APPROVAL = "subagent.approval"
EV_ASK = "subagent.ask"
EV_DONE = "subagent.done"
EV_TOOL_CALL = "subagent.tool_call"
EV_TOOL_RESULT = "subagent.tool_result"

PREVIEW_EVENTS = frozenset({EV_STATUS, EV_REASONING, EV_TEXT, EV_NOTICE})
TERMINAL_EVENTS = frozenset({EV_STARTED, EV_DONE})
IMPORTANT_EVENTS = frozenset({
    EV_STARTED, EV_DONE, EV_APPROVAL, EV_ASK, EV_TOOL_CALL, EV_TOOL_RESULT,
})

ST_QUEUED = "queued"
ST_RUNNING = "running"
ST_REASONING = "reasoning"
ST_RESPONDING = "responding"
ST_TOOL = "tool"
ST_RETRYING = "retrying"
ST_COMPLETED = "completed"
ST_FAILED = "failed"
ST_CANCELLED = "cancelled"

DEFAULT_QUEUE_MAXSIZE = 256
DEFAULT_MERGE_WINDOW = 0.25
DEFAULT_PER_RUN_BUDGET = 20
DEFAULT_BUFFER_BYTES = 8 * 1024
DEFAULT_DELIVER_QUEUE = 1024


def _redact_export(text: str) -> str:
    if not text:
        return text
    try:
        from app.subagent.redact import redact_text

        redacted, _hits = redact_text(text)
        return redacted
    except Exception:  # noqa: BLE001
        return text




@dataclass
class SubagentEvent:

    type: str
    run_id: str
    session_id: str = ""
    parent_run_id: str = ""
    depth: int = 1
    profile: str = ""
    status: str = ""
    content: str = ""
    truncated: bool = False
    usage: dict[str, Any] = field(default_factory=dict)
    summary: str = ""
    tool_call_id: str = ""
    tool_name: str = ""
    tool_arguments: str = ""
    options: list[str] = field(default_factory=list)
    allow_free_text: bool = True
    error: str = ""
    dropped: dict[str, int] = field(default_factory=dict)
    ts: float = field(default_factory=time.time)

    def to_payload(self) -> dict[str, Any]:
        payload: dict[str, Any] = {
            "type": self.type,
            "run_id": self.run_id,
            "depth": self.depth,
        }
        if self.session_id:
            payload["session_id"] = self.session_id
        if self.parent_run_id:
            payload["parent_run_id"] = self.parent_run_id
        if self.profile:
            payload["profile"] = self.profile
        if self.status:
            payload["status"] = self.status
        if self.content:
            payload["content"] = _redact_export(self.content)
        if self.truncated:
            payload["truncated"] = True
        if self.usage:
            payload["usage"] = self.usage
        if self.summary:
            payload["summary"] = self.summary
        if self.tool_call_id:
            payload["tool_call_id"] = self.tool_call_id
        if self.tool_name:
            payload["tool_name"] = self.tool_name
        if self.tool_arguments:
            payload["tool_arguments"] = _redact_export(self.tool_arguments)
        if self.type == EV_ASK:
            payload["question"] = self.content
            payload["options"] = list(self.options)
            payload["allow_free_text"] = self.allow_free_text
        if self.error:
            payload["error"] = _redact_export(self.error)
        if self.dropped:
            payload["dropped"] = dict(self.dropped)
        return payload


def _count_drop(kind: str) -> None:
    try:
        from app.observability.metrics import SUBAGENT_EVENTS_DROPPED

        SUBAGENT_EVENTS_DROPPED.labels(kind=kind).inc()
    except Exception:  # noqa: BLE001
        return


class EventSink:

    def __init__(
        self,
        *,
        session_id: str = "",
        maxsize: int = DEFAULT_QUEUE_MAXSIZE,
        merge_window: float = DEFAULT_MERGE_WINDOW,
        per_run_budget: int = DEFAULT_PER_RUN_BUDGET,
        buffer_bytes: int = DEFAULT_BUFFER_BYTES,
        clock: Callable[[], float] = time.monotonic,
    ):
        self._session_id = session_id
        self._queue: deque[SubagentEvent] = deque()
        self._maxsize = maxsize
        self._merge_window = merge_window
        self._budget = per_run_budget
        self._buffer_bytes = buffer_bytes
        self._clock = clock
        self._pending: dict[tuple[str, str], dict[str, Any]] = {}
        self._budget_state: dict[str, list[float]] = {}
        self.dropped = 0
        self._deliverers: list[Callable[[dict[str, Any]], Awaitable[None]]] = []
        self._deliver_queue: asyncio.Queue[dict[str, Any]] = asyncio.Queue(maxsize=DEFAULT_DELIVER_QUEUE)
        self._deliver_task: asyncio.Task[Any] | None = None
        self.delivery_dropped = 0


    def emit_started(self, *, run_id: str, parent_run_id: str = "", depth: int = 1, profile: str = "") -> None:
        self._push(SubagentEvent(type=EV_STARTED, run_id=run_id, parent_run_id=parent_run_id,
                                 depth=depth, profile=profile, status=ST_RUNNING))

    def emit_progress(
        self,
        *,
        run_id: str,
        channel: str,
        content: str = "",
        status: str = "",
        parent_run_id: str = "",
        depth: int = 1,
        profile: str = "",
    ) -> None:
        if not content and channel in (EV_REASONING, EV_TEXT, EV_NOTICE):
            return
        key = (run_id, channel)
        if content:
            key = (run_id, channel)
            entry = self._pending.get(key)
            if entry is None:
                text, truncated = content, False
                if len(text.encode("utf-8", "ignore")) > self._buffer_bytes:
                    text = _tail_bytes(text, self._buffer_bytes)
                    truncated = True
                self._pending[key] = {
                    "text": text,
                    "ts": self._clock(),
                    "truncated": truncated,
                    "parent_run_id": parent_run_id,
                    "depth": depth,
                    "profile": profile,
                }
            else:
                entry["text"] += content
                if len(entry["text"].encode("utf-8", "ignore")) > self._buffer_bytes:
                    entry["text"] = _tail_bytes(entry["text"], self._buffer_bytes)
                    entry["truncated"] = True
                if parent_run_id:
                    entry["parent_run_id"] = parent_run_id
                if depth:
                    entry["depth"] = depth
                if profile:
                    entry["profile"] = profile
            return
        self._push(SubagentEvent(type=channel, run_id=run_id, parent_run_id=parent_run_id,
                                 depth=depth, profile=profile, status=status))

    def emit_approval(
        self,
        *,
        run_id: str,
        tool_call_id: str,
        tool_name: str = "",
        tool_arguments: str = "",
        content: str = "",
        parent_run_id: str = "",
        depth: int = 1,
        profile: str = "",
    ) -> None:
        if not tool_call_id:
            logger.warning(
                "subagent %s: approval event without tool_call_id dropped", run_id
            )
            return
        self._push(SubagentEvent(
            type=EV_APPROVAL,
            run_id=run_id,
            parent_run_id=parent_run_id,
            depth=depth,
            profile=profile,
            content=content,
            status=ST_RUNNING,
            tool_call_id=tool_call_id,
            tool_name=tool_name,
            tool_arguments=tool_arguments,
        ))

    def emit_ask(
        self,
        *,
        run_id: str,
        tool_call_id: str,
        question: str,
        options: list[str] | None = None,
        allow_free_text: bool = True,
        parent_run_id: str = "",
        depth: int = 1,
        profile: str = "",
    ) -> None:
        if not tool_call_id:
            logger.warning("subagent %s: ask event without tool_call_id dropped", run_id)
            return
        self._push(SubagentEvent(
            type=EV_ASK,
            run_id=run_id,
            parent_run_id=parent_run_id,
            depth=depth,
            profile=profile,
            content=question or "",
            status=ST_RUNNING,
            tool_call_id=tool_call_id,
            options=[str(o) for o in (options or []) if str(o).strip()],
            allow_free_text=bool(allow_free_text),
        ))

    def emit_tool_call(
        self,
        *,
        run_id: str,
        tool_call_id: str,
        tool_name: str,
        tool_arguments: str = "",
        parent_run_id: str = "",
        depth: int = 1,
        profile: str = "",
    ) -> None:
        if not tool_call_id:
            logger.debug("subagent %s: tool_call without tool_call_id skipped", run_id)
            return
        self._push(SubagentEvent(
            type=EV_TOOL_CALL,
            run_id=run_id,
            parent_run_id=parent_run_id,
            depth=depth,
            profile=profile,
            status=ST_TOOL,
            tool_call_id=tool_call_id,
            tool_name=tool_name or "",
            tool_arguments=tool_arguments or "",
        ))

    def emit_tool_result(
        self,
        *,
        run_id: str,
        tool_call_id: str,
        tool_name: str = "",
        content: str = "",
        error: str = "",
        parent_run_id: str = "",
        depth: int = 1,
        profile: str = "",
    ) -> None:
        if not tool_call_id:
            logger.debug("subagent %s: tool_result without tool_call_id skipped", run_id)
            return
        text = content or ""
        truncated = False
        if len(text.encode("utf-8", "ignore")) > self._buffer_bytes:
            text = _tail_bytes_head(text, self._buffer_bytes)
            truncated = True
        self._push(SubagentEvent(
            type=EV_TOOL_RESULT,
            run_id=run_id,
            parent_run_id=parent_run_id,
            depth=depth,
            profile=profile,
            status=ST_TOOL,
            content=text,
            truncated=truncated,
            tool_call_id=tool_call_id,
            tool_name=tool_name or "",
            error=(error or "")[:500],
        ))

    def emit_done(
        self,
        *,
        run_id: str,
        status: str,
        parent_run_id: str = "",
        depth: int = 1,        profile: str = "",
        usage: dict[str, Any] | None = None,
        summary: str = "",
    ) -> None:
        self._flush_pending(run_id, force=True)
        self._push(
            SubagentEvent(
                type=EV_DONE,
                run_id=run_id,
                parent_run_id=parent_run_id,
                depth=depth,
                profile=profile,
                status=status,
                usage=usage or {},
                summary=summary,
                dropped=self.stats(),
            ),
            terminal=True,
        )


    def attach_persistent(self, deliver: Callable[[dict[str, Any]], Awaitable[None]]) -> None:
        self._deliverers.append(deliver)
        if self._deliver_task is None:
            self._deliver_task = asyncio.create_task(self._flush_deliveries())

    async def _flush_deliveries(self) -> None:
        while True:
            payload = await self._deliver_queue.get()
            for deliver in list(self._deliverers):
                try:
                    await deliver(payload)
                except Exception as exc:  # noqa: BLE001 - 投递失败不能影响子 Agent
                    logger.warning("subagent event delivery failed: %s", str(exc)[:200])

    def _fanout(self, event: SubagentEvent) -> None:
        if not self._deliverers:
            return
        try:
            self._deliver_queue.put_nowait(event.to_payload())
        except asyncio.QueueFull:
            self.delivery_dropped += 1
            _count_drop("delivery")


    def drain(self) -> list[SubagentEvent]:
        self._flush_pending()
        out: list[SubagentEvent] = []
        while self._queue:
            out.append(self._queue.popleft())
        return out

    def stats(self) -> dict[str, int]:
        return {
            "dropped": int(self.dropped),
            "delivery_dropped": int(self.delivery_dropped),
            "pending": len(self._queue),
        }

    def pending_count(self) -> int:
        return len(self._queue)


    def _push(self, event: SubagentEvent, *, terminal: bool = False) -> None:
        if not event.session_id:
            event.session_id = self._session_id
        important = terminal or event.type in IMPORTANT_EVENTS
        if not important:
            if not self._consume_budget(event.run_id):
                self.dropped += 1
                _count_drop("preview")
                return
        if len(self._queue) >= self._maxsize:
            self._drop_oldest_preview()
            if not important:
                self.dropped += 1
                _count_drop("preview")
                return
        self._queue.append(event)
        self._fanout(event)

    def _drop_oldest_preview(self) -> None:
        for i, event in enumerate(self._queue):
            if event.type not in IMPORTANT_EVENTS:
                del self._queue[i]
                return
        if self._queue:
            self._queue.popleft()

    def _flush_pending(self, run_id: str | None = None, *, force: bool = False) -> None:
        now = self._clock()
        for (rid, channel), entry in list(self._pending.items()):
            if run_id is not None and rid != run_id:
                continue
            if not force and (now - entry["ts"]) < self._merge_window:
                continue
            if entry["text"] or entry["truncated"]:
                self._push(SubagentEvent(
                    type=channel,
                    run_id=rid,
                    parent_run_id=entry["parent_run_id"],
                    depth=entry["depth"],
                    profile=entry["profile"],
                    content=entry["text"],
                    truncated=entry["truncated"],
                ))
            self._pending.pop((rid, channel), None)

    def _consume_budget(self, run_id: str) -> bool:
        now = self._clock()
        state = self._budget_state.get(run_id)
        if state is None or now - state[0] >= 1.0:
            self._budget_state[run_id] = [now, 1]
            return True
        if state[1] >= self._budget:
            return False
        state[1] += 1
        return True


def _tail_bytes(text: str, limit: int) -> str:
    encoded = text.encode("utf-8", "ignore")
    if len(encoded) <= limit:
        return text
    return encoded[-limit:].decode("utf-8", "ignore")


def _tail_bytes_head(text: str, limit: int) -> str:
    encoded = text.encode("utf-8", "ignore")
    if len(encoded) <= limit:
        return text
    return encoded[:limit].decode("utf-8", "ignore")


def get_event_sink() -> EventSink | None:
    from app.tools.context import get_tool_context

    sink: EventSink | None = get_tool_context("event_sink")
    return sink
