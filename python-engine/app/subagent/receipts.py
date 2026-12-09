from __future__ import annotations

import os
from dataclasses import dataclass, field
from pathlib import Path

DEFAULT_MAX_SNAPSHOT_ENTRIES = 2000

DEFAULT_MAX_LISTED_PATHS = 12

RECEIPTS_MARKER = "[宿主观测收据]"

_SKIP_DIRS = frozenset({".git", "__pycache__", ".pytest_cache", ".mypy_cache", ".ruff_cache",
                        "node_modules", ".venv", "venv"})


@dataclass(frozen=True)
class WorkspaceSnapshot:

    entries: dict[str, tuple[int, int]] = field(default_factory=dict)
    truncated: bool = False

    def __bool__(self) -> bool:
        return bool(self.entries) or self.truncated


@dataclass(frozen=True)
class WorkspaceDiff:
    created: tuple[str, ...] = ()
    modified: tuple[str, ...] = ()
    removed: tuple[str, ...] = ()

    @property
    def is_empty(self) -> bool:
        return not (self.created or self.modified or self.removed)

    @property
    def total(self) -> int:
        return len(self.created) + len(self.modified) + len(self.removed)


@dataclass(frozen=True)
class ExecObservation:

    executions: int = 0
    failures: int = 0
    blocked: int = 0

    @property
    def is_empty(self) -> bool:
        return self.executions == 0 and self.failures == 0 and self.blocked == 0


@dataclass(frozen=True)
class HostReceipts:

    diff: WorkspaceDiff = field(default_factory=WorkspaceDiff)
    execs: ExecObservation = field(default_factory=ExecObservation)
    read_only: bool = False
    incomplete: bool = False

    @property
    def violations(self) -> tuple[str, ...]:
        if not self.read_only:
            return ()
        out = [f"created: {p}" for p in self.diff.created]
        out += [f"modified: {p}" for p in self.diff.modified]
        out += [f"removed: {p}" for p in self.diff.removed]
        return tuple(out)

    @property
    def should_report(self) -> bool:
        if self.violations:
            return True
        if not self.diff.is_empty or not self.execs.is_empty:
            return True
        return self.incomplete




def capture_workspace(
    root: Path | str, *, max_entries: int = DEFAULT_MAX_SNAPSHOT_ENTRIES
) -> WorkspaceSnapshot:
    base = Path(root)
    entries: dict[str, tuple[int, int]] = {}
    truncated = False
    if not base.is_dir():
        return WorkspaceSnapshot(entries={}, truncated=False)

    for dirpath, dirnames, filenames in os.walk(base, followlinks=False):
        dirnames[:] = [d for d in dirnames if d not in _SKIP_DIRS]
        for name in filenames:
            full = Path(dirpath) / name
            try:
                st = full.stat()
            except OSError:
                continue
            try:
                rel = full.relative_to(base).as_posix()
            except ValueError:
                continue
            entries[rel] = (st.st_size, st.st_mtime_ns)
            if len(entries) >= max_entries:
                truncated = True
                return WorkspaceSnapshot(entries=entries, truncated=truncated)
    return WorkspaceSnapshot(entries=entries, truncated=truncated)


def diff_workspace(before: WorkspaceSnapshot, after: WorkspaceSnapshot) -> WorkspaceDiff:
    b, a = before.entries, after.entries
    created = tuple(sorted(set(a) - set(b)))
    removed = tuple(sorted(set(b) - set(a)))
    modified = tuple(sorted(p for p in set(a) & set(b) if a[p] != b[p]))
    return WorkspaceDiff(created=created, modified=modified, removed=removed)




def build_receipts(
    *,
    before: WorkspaceSnapshot | None,
    after: WorkspaceSnapshot | None,
    execs: ExecObservation,
    read_only: bool,
) -> HostReceipts:
    if before is None or after is None:
        return HostReceipts(
            diff=WorkspaceDiff(), execs=execs, read_only=read_only, incomplete=True
        )
    return HostReceipts(
        diff=diff_workspace(before, after),
        execs=execs,
        read_only=read_only,
        incomplete=before.truncated or after.truncated,
    )


def _bounded(paths: tuple[str, ...], limit: int) -> str:
    shown = ", ".join(paths[:limit])
    if len(paths) > limit:
        shown += f" …（另有 {len(paths) - limit} 个）"
    return shown


def format_host_receipts(
    receipts: HostReceipts, *, max_listed: int = DEFAULT_MAX_LISTED_PATHS
) -> str:
    if not receipts.should_report:
        return ""

    lines: list[str] = [RECEIPTS_MARKER]
    d, e = receipts.diff, receipts.execs

    if receipts.violations:
        lines.append(
            f"⚠️ 违规：本次委派声明为**只读**，但工作区发生了变化（{len(receipts.violations)} 处）"
        )
        lines.append(f"  {_bounded(receipts.violations, max_listed)}")

    if d.created:
        lines.append(f"新建（{len(d.created)}）：{_bounded(d.created, max_listed)}")
    if d.modified:
        lines.append(f"修改（{len(d.modified)}）：{_bounded(d.modified, max_listed)}")
    if d.removed:
        lines.append(f"删除（{len(d.removed)}）：{_bounded(d.removed, max_listed)}")

    if not e.is_empty:
        detail = f"执行 {e.executions} 次"
        if e.failures:
            detail += f"，失败 {e.failures} 次"
        if e.blocked:
            detail += f"，被拦 {e.blocked} 次"
        lines.append(detail)

    if receipts.incomplete:
        lines.append("注：工作区快照**未看全**（条目数达上限），上面的清单可能不全。")
    lines.append(
        "注：以上是**宿主观测**（工作区差分与事件流），不是子 Agent 的自述；"
        "工作区为进程级共享，并发委派的改动在此无法区分来源。"
    )
    return "\n".join(lines)


def split_host_receipts(answer: str) -> tuple[str, str]:
    marker = f"\n{RECEIPTS_MARKER}"
    idx = answer.find(marker)
    if idx < 0:
        if answer.startswith(RECEIPTS_MARKER):
            return "", answer
        return answer, ""
    return answer[:idx].rstrip(), answer[idx + 1 :]


def append_host_receipts(answer: str, receipts: HostReceipts) -> str:
    block = format_host_receipts(receipts)
    if not block:
        return answer
    return f"{answer}\n\n{block}" if answer else block


__all__ = [
    "DEFAULT_MAX_LISTED_PATHS",
    "DEFAULT_MAX_SNAPSHOT_ENTRIES",
    "RECEIPTS_MARKER",
    "ExecObservation",
    "HostReceipts",
    "WorkspaceDiff",
    "WorkspaceSnapshot",
    "append_host_receipts",
    "build_receipts",
    "capture_workspace",
    "diff_workspace",
    "format_host_receipts",
    "split_host_receipts",
]
