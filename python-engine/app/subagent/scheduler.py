from __future__ import annotations

import asyncio
import logging
import os
import threading
from collections import deque
from collections.abc import Callable, Sequence
from dataclasses import dataclass, field, replace
from pathlib import Path
from weakref import WeakValueDictionary

logger = logging.getLogger(__name__)

DEFAULT_MAX_CONCURRENCY = 6
DEFAULT_MAX_WRITERS = 3
MAX_CONCURRENCY_LIMIT = 32

KIND_FILE = "file"
KIND_DIR = "dir"

_CONFLICT_RUNNING = (
    "write path is claimed by a running subagent; wait for it to finish "
    "or declare non-overlapping write_paths"
)
_CONFLICT_PARENT = "write path is claimed by a parent write in progress"


class WriteConflictError(RuntimeError):
    pass


def _noop() -> None:
    pass




@dataclass(frozen=True)
class WritePathSet:

    paths: tuple[str, ...] = ()
    kinds: tuple[str, ...] = ()
    whole_workspace: bool = False
    workspace_root: str = ""

    @property
    def empty(self) -> bool:
        return not self.whole_workspace and not self.paths

    def kind_at(self, index: int) -> str:
        if 0 <= index < len(self.kinds):
            return self.kinds[index]
        return KIND_FILE

    def describe(self) -> str:
        if self.whole_workspace:
            return f"whole-workspace({self.workspace_root or '-'})"
        return ", ".join(self.paths) if self.paths else "(none)"


def normalize_concurrency_limits(total: int, writers: int) -> tuple[int, int]:
    if total <= 0:
        total = DEFAULT_MAX_CONCURRENCY
    if writers <= 0:
        writers = DEFAULT_MAX_WRITERS
    total = min(total, MAX_CONCURRENCY_LIMIT)
    writers = min(writers, MAX_CONCURRENCY_LIMIT)
    return total, min(writers, total)


def normalize_write_paths(workspace_root: str, raw: Sequence[str] | None) -> WritePathSet:
    root = _normalize_root(workspace_root)
    entries = [str(e) for e in (raw or [])]
    if not entries:
        return WritePathSet()
    if not root:
        raise ValueError("write_paths requires a workspace root")

    paths: list[str] = []
    kinds: list[str] = []
    seen: set[str] = set()
    for i, entry in enumerate(entries):
        text = entry.strip()
        if not text:
            raise ValueError(f"write_paths[{i}]: path is required")
        if any(ch in text for ch in "*?["):
            raise ValueError(f"write_paths[{i}]: globs are not allowed ({text!r})")
        trailing_sep = text.endswith(("/", "\\"))
        body = text.rstrip("/\\") or text
        candidate = Path(body)
        if not candidate.is_absolute():
            candidate = Path(root) / body
        resolved = _resolve_for_claim(candidate)
        if not _within(root, resolved):
            raise ValueError(f"write_paths[{i}]: {text!r} is outside the workspace")
        key = _fold(resolved)
        if key in seen:
            continue
        seen.add(key)
        paths.append(resolved)
        kinds.append(KIND_DIR if (trailing_sep or _is_dir(resolved)) else KIND_FILE)
    return WritePathSet(paths=tuple(paths), kinds=tuple(kinds), workspace_root=root)


def whole_workspace_claim(workspace_root: str) -> WritePathSet:
    return WritePathSet(whole_workspace=True, workspace_root=_normalize_root(workspace_root))


def schedule_overlaps(a: WritePathSet, b: WritePathSet) -> bool:
    if a.empty or b.empty:
        return False
    if a.whole_workspace or b.whole_workspace:
        return claims_overlap(a, b)
    for i, pa in enumerate(a.paths):
        for j, pb in enumerate(b.paths):
            if not (_within(pa, pb) or _within(pb, pa)):
                continue
            if a.kind_at(i) == KIND_DIR and b.kind_at(j) == KIND_DIR:
                continue
            return True
    return False


def claims_overlap(a: WritePathSet, b: WritePathSet) -> bool:
    if a.empty or b.empty:
        return False
    if a.whole_workspace or b.whole_workspace:
        if not a.workspace_root or not b.workspace_root:
            return True
        return _within(a.workspace_root, b.workspace_root) or _within(b.workspace_root, a.workspace_root)
    for pa in a.paths:
        for pb in b.paths:
            if _within(pa, pb) or _within(pb, pa):
                return True
    return False




@dataclass(frozen=True)
class AcquireRequest:

    writer: bool = False
    write_paths: WritePathSet = field(default_factory=WritePathSet)
    nested: bool = False
    parent_claim_id: int = 0


@dataclass
class _LiveClaim:
    claim_id: int
    writer: bool
    paths: WritePathSet
    parent_claim_id: int = 0


@dataclass
class _ParentClaim:
    claim_id: int
    paths: WritePathSet


class _Waiter:
    __slots__ = ("req", "event", "claim_id")

    def __init__(self, req: AcquireRequest) -> None:
        self.req = req
        self.event = asyncio.Event()
        self.claim_id = 0




class WriteScheduler:

    def __init__(
        self,
        *,
        workspace_root: str = "",
        max_total: int = 0,
        max_writers: int = 0,
    ) -> None:
        self._workspace_root = _normalize_root(workspace_root)
        self._max_total, self._max_writers = normalize_concurrency_limits(max_total, max_writers)
        self._mu = threading.Lock()
        self._active_total = 0
        self._active_writers = 0
        self._active: list[_LiveClaim] = []
        self._parent_claims: list[_ParentClaim] = []
        self._waiters: deque[_Waiter] = deque()
        self._next_id = 0


    @property
    def limits(self) -> tuple[int, int]:
        return self._max_total, self._max_writers

    @property
    def workspace_root(self) -> str:
        return self._workspace_root

    def active_counts(self) -> tuple[int, int]:
        with self._mu:
            return self._active_total, self._active_writers

    def active_writer_claims(self) -> list[WritePathSet]:
        with self._mu:
            return [c.paths for c in self._active if c.writer]

    def pending_waiter_count(self) -> int:
        with self._mu:
            return len(self._waiters)

    def try_claim_write_paths(self, paths: WritePathSet) -> str | None:
        if paths.empty:
            return None
        with self._mu:
            return self._conflict_with_others_locked(0, paths)


    async def acquire(self, req: AcquireRequest) -> tuple[Callable[[], None], int]:
        effective = self._effective(req)
        with self._mu:
            ok, reason = self._can_start_incoming_locked(effective)
            if ok:
                claim_id = self._activate_locked(effective)
                return self._make_release(claim_id), claim_id
            if effective.nested:
                raise WriteConflictError(
                    f"{reason}; nested subagents fail fast instead of queueing "
                    "(the parent holds the slot they would wait for)"
                )
            waiter = _Waiter(effective)
            self._waiters.append(waiter)

        try:
            await waiter.event.wait()
        except asyncio.CancelledError:
            with self._mu:
                if waiter.claim_id:
                    self._deactivate_locked(waiter.claim_id)
                else:
                    self._remove_waiter_locked(waiter)
                self._pump_waiters_locked()
            raise
        return self._make_release(waiter.claim_id), waiter.claim_id

    def reserve_parent_write(self, paths: WritePathSet) -> tuple[Callable[[], None], int]:
        if paths.empty:
            return _noop, 0
        with self._mu:
            conflict = self._conflict_with_others_locked(0, paths)
            if conflict:
                raise WriteConflictError(conflict)
            self._next_id += 1
            claim_id = self._next_id
            self._parent_claims.append(_ParentClaim(claim_id=claim_id, paths=paths))
        return self._make_parent_release(claim_id), claim_id


    def _effective(self, req: AcquireRequest) -> AcquireRequest:
        if req.writer and req.write_paths.empty:
            return replace(req, write_paths=whole_workspace_claim(self._workspace_root))
        return req


    def _can_start_locked(self, req: AcquireRequest) -> tuple[bool, str]:
        if self._active_total >= self._max_total:
            return False, f"subagent concurrency limit reached ({self._active_total}/{self._max_total})"
        if not req.writer:
            return True, ""
        if self._active_writers >= self._max_writers:
            return False, f"writer concurrency limit reached ({self._active_writers}/{self._max_writers})"
        if req.write_paths.whole_workspace:
            for live in self._active:
                if live.writer:
                    return False, "whole-workspace claim conflicts with a running writer"
        for live in self._active:
            if schedule_overlaps(req.write_paths, live.paths):
                return False, _CONFLICT_RUNNING
        for parent in self._parent_claims:
            if parent.claim_id != req.parent_claim_id and schedule_overlaps(req.write_paths, parent.paths):
                return False, _CONFLICT_PARENT
        return True, ""

    def _can_start_incoming_locked(self, req: AcquireRequest) -> tuple[bool, str]:
        if req.writer and not self._holds_parent_claim_locked(req.parent_claim_id):
            for waiter in self._waiters:
                if waiter.req.writer and waiter.req.write_paths.whole_workspace:
                    return False, "a queued whole-workspace writer has priority"
        return self._can_start_locked(req)

    def _conflict_with_others_locked(self, skip_id: int, paths: WritePathSet) -> str | None:
        if paths.empty:
            return None
        caller_parent = 0
        if skip_id:
            for live in self._active:
                if live.claim_id == skip_id:
                    caller_parent = live.parent_claim_id
                    break
        for live in self._active:
            if live.claim_id == skip_id:
                continue
            if schedule_overlaps(live.paths, paths):
                return _CONFLICT_RUNNING
        for parent in self._parent_claims:
            if parent.claim_id != caller_parent and schedule_overlaps(parent.paths, paths):
                return _CONFLICT_PARENT
        return None

    def _holds_parent_claim_locked(self, claim_id: int) -> bool:
        if not claim_id:
            return False
        return any(parent.claim_id == claim_id for parent in self._parent_claims)


    def _activate_locked(self, req: AcquireRequest) -> int:
        self._active_total += 1
        self._next_id += 1
        claim_id = self._next_id
        if req.writer:
            self._active_writers += 1
        self._active.append(_LiveClaim(
            claim_id=claim_id,
            writer=req.writer,
            paths=req.write_paths,
            parent_claim_id=req.parent_claim_id,
        ))
        return claim_id

    def _deactivate_locked(self, claim_id: int) -> None:
        for i, live in enumerate(self._active):
            if live.claim_id != claim_id:
                continue
            del self._active[i]
            self._active_total = max(0, self._active_total - 1)
            if live.writer:
                self._active_writers = max(0, self._active_writers - 1)
            return

    def _make_release(self, claim_id: int) -> Callable[[], None]:
        released = False

        def release() -> None:
            nonlocal released
            if released:
                return
            released = True
            with self._mu:
                self._deactivate_locked(claim_id)
                self._pump_waiters_locked()

        return release

    def _make_parent_release(self, claim_id: int) -> Callable[[], None]:
        released = False

        def release() -> None:
            nonlocal released
            if released:
                return
            released = True
            with self._mu:
                self._parent_claims = [c for c in self._parent_claims if c.claim_id != claim_id]
                self._pump_waiters_locked()

        return release

    def _remove_waiter_locked(self, target: _Waiter) -> None:
        self._waiters = deque(w for w in self._waiters if w is not target)

    def _pump_waiters_locked(self) -> None:
        if not self._waiters:
            return
        remaining: deque[_Waiter] = deque()
        whole_writer_pending = False
        while self._waiters:
            waiter = self._waiters.popleft()
            req = waiter.req
            if (
                whole_writer_pending
                and req.writer
                and not self._holds_parent_claim_locked(req.parent_claim_id)
            ):
                remaining.append(waiter)
                continue
            ok, _reason = self._can_start_locked(req)
            if ok:
                waiter.claim_id = self._activate_locked(req)
                waiter.event.set()
                continue
            remaining.append(waiter)
            if req.writer and req.write_paths.whole_workspace:
                whole_writer_pending = True
        self._waiters = remaining




_schedulers: WeakValueDictionary[str, WriteScheduler] = WeakValueDictionary()


def get_scheduler(session_id: str, *, workspace_root: str = "") -> WriteScheduler | None:
    from app.config import settings

    if not bool(getattr(settings, "subagent_write_arbitration", False)):
        return None
    if not session_id:
        return None
    sched = _schedulers.get(session_id)
    if sched is None:
        sched = WriteScheduler(
            workspace_root=workspace_root,
            max_total=int(getattr(settings, "subagent_max_concurrency", 0) or 0),
            max_writers=int(getattr(settings, "subagent_max_writers", 0) or 0),
        )
        _schedulers[session_id] = sched
    return sched


def reset_schedulers() -> None:
    _schedulers.clear()




def _normalize_root(root: str) -> str:
    text = (root or "").strip()
    if not text:
        return ""
    return _resolve_for_claim(Path(text))


def _resolve_for_claim(path: Path) -> str:
    try:
        return str(path.resolve())
    except OSError:
        return str(path.absolute())


def _is_dir(path: str) -> bool:
    try:
        return Path(path).is_dir()
    except OSError:
        return False


def _fold(path: str) -> str:
    return os.path.normcase(os.path.normpath(path))


def _within(root: str, path: str) -> bool:
    if not root or not path:
        return False
    r, p = _fold(root), _fold(path)
    if r == p:
        return True
    return p.startswith(r.rstrip(os.sep) + os.sep)


__all__ = [
    "DEFAULT_MAX_CONCURRENCY",
    "DEFAULT_MAX_WRITERS",
    "MAX_CONCURRENCY_LIMIT",
    "AcquireRequest",
    "WriteConflictError",
    "WritePathSet",
    "WriteScheduler",
    "claims_overlap",
    "get_scheduler",
    "normalize_concurrency_limits",
    "normalize_write_paths",
    "reset_schedulers",
    "schedule_overlaps",
    "whole_workspace_claim",
]
