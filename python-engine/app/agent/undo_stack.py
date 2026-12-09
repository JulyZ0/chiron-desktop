from __future__ import annotations

import base64
import logging
import time
from dataclasses import asdict, dataclass
from pathlib import Path

logger = logging.getLogger(__name__)

MAX_SNAPSHOTS = 20
TTL_SECONDS = 24 * 60 * 60
MAX_SNAPSHOT_BYTES = 256 * 1024

SUBAGENT_SESSION_PREFIX = "sub:"


def lineage_sessions(session_id: str) -> list[str]:
    session_id = str(session_id or "")
    if not session_id.startswith(SUBAGENT_SESSION_PREFIX):
        return []
    body = session_id[len(SUBAGENT_SESSION_PREFIX) :]
    parent, sep, _run = body.rpartition(":")
    if not sep or not parent:
        return []
    return [parent, *lineage_sessions(parent)]


def _fingerprint(snapshot: Snapshot) -> str:
    return "\x1f".join(
        [
            snapshot.path,
            f"{float(snapshot.at):.6f}",
            snapshot.tool,
            "1" if snapshot.existed else "0",
            snapshot.content_b64 or snapshot.content,
        ]
    )


@dataclass
class Snapshot:

    path: str
    existed: bool
    content: str

    tool: str
    at: float
    content_b64: str = ""

    def describe(self) -> str:
        size = len(self.content.encode("utf-8"))
        return f"{self.tool} 前的 {self.path}" + (f"（{size} 字节）" if self.existed else "（此前不存在）")


def _key(session_id: str) -> str:
    from app.redis_keys import rkey

    return rkey(f"undo:{session_id or 'nosession'}")


async def push(session_id: str, snapshot: Snapshot) -> bool:
    ok = await _push_one(session_id, snapshot)
    for ancestor in lineage_sessions(session_id):
        mirrored = await _push_one(ancestor, snapshot)
        ok = ok or mirrored
    return ok


async def _push_one(session_id: str, snapshot: Snapshot) -> bool:
    try:
        from app.redis_client import get_redis

        redis = await get_redis()
        if redis is None:
            return False
        key = _key(session_id)
        if await _already_present(redis, key, snapshot):
            return True
        import json

        await redis.lpush(key, json.dumps(asdict(snapshot), ensure_ascii=False))
        await redis.ltrim(key, 0, MAX_SNAPSHOTS - 1)
        await redis.expire(key, TTL_SECONDS)
        return True
    except Exception as e:  # noqa: BLE001 - 快照失败不该阻断写入本身
        logger.warning("undo snapshot push failed: %s", e)
        return False


async def _already_present(redis: object, key: str, snapshot: Snapshot) -> bool:
    try:
        items = await redis.lrange(key, 0, MAX_SNAPSHOTS - 1)  # type: ignore[attr-defined]
    except Exception as e:  # noqa: BLE001 - 查不到就当没有（宁可多存一条，也不能丢快照）
        logger.warning("undo snapshot dedupe lookup failed (%s): %s", key, e)
        return False
    want = _fingerprint(snapshot)
    for raw in items or []:
        existing = _decode(raw)
        if existing is not None and _fingerprint(existing) == want:
            return True
    return False


async def discard(session_id: str, target: str, *, at: float | None = None) -> int:
    removed = 0
    for sid in [session_id, *lineage_sessions(session_id)]:
        if await _discard_one(sid, target, at=at):
            removed += 1
    return removed


async def _discard_one(session_id: str, target: str, *, at: float | None) -> bool:
    try:
        from app.redis_client import get_redis

        redis = await get_redis()
        if redis is None:
            return False
        key = _key(session_id)
        items = await redis.lrange(key, 0, MAX_SNAPSHOTS - 1)
        for raw in items or []:
            snapshot = _decode(raw)
            if snapshot is None or not _same_target(snapshot.path, target):
                continue
            if at is not None and abs(snapshot.at - float(at)) > 1e-6:
                continue
            raw_text = raw.decode("utf-8", "replace") if isinstance(raw, bytes) else raw
            return bool(await redis.lrem(key, 1, raw_text))
        return False
    except Exception as e:  # noqa: BLE001 - 摘不掉只是少一条清理，不该影响调用方
        logger.warning("undo snapshot discard failed (%s): %s", target, e)
        return False


def _same_target(snapshot_path: str, target: str) -> bool:
    if snapshot_path == target:
        return True
    try:
        candidate = Path(target)
        if not candidate.is_absolute():
            from app.tools.sandbox import workspace_dir

            candidate = Path(workspace_dir()) / candidate
        return Path(snapshot_path).resolve() == candidate.resolve()
    except Exception:  # noqa: BLE001 - 比不出来就当不同（宁可多留一条，也不能误删别人的快照）
        return False


async def pop(session_id: str) -> Snapshot | None:
    try:
        from app.redis_client import get_redis

        redis = await get_redis()
        if redis is None:
            return None
        raw = await redis.lpop(_key(session_id))
    except Exception as e:  # noqa: BLE001
        logger.warning("undo snapshot pop failed: %s", e)
        return None
    if raw is None:
        return None
    return _decode(raw)


async def pop_and_restore(session_id: str) -> tuple[str | None, Snapshot | None]:
    snapshot = await pop(session_id)
    if snapshot is None:
        return None, None
    message = restore(snapshot)
    if message.startswith("failed") or message.startswith("refused"):
        requeued = await push(session_id, snapshot)
        suffix = "（已放回撤销栈，可重试）" if requeued else "（快照已丢失，无法重试）"
        return message + suffix, snapshot
    return message, snapshot


def _snapshot_bytes(snapshot: Snapshot) -> bytes:
    if snapshot.content_b64:
        try:
            return base64.b64decode(snapshot.content_b64.encode("ascii"))
        except Exception as e:  # noqa: BLE001 - 坏快照按文本兜底，但要说清
            logger.warning("undo snapshot base64 decode failed (%s): %s", snapshot.path, e)
    return snapshot.content.encode("utf-8")


def _write_no_follow(path: Path, data: bytes) -> None:
    import os

    flags = os.O_WRONLY | os.O_CREAT | os.O_TRUNC
    nofollow = getattr(os, "O_NOFOLLOW", 0)
    if nofollow:
        fd = os.open(path, flags | nofollow, 0o600)
        try:
            os.write(fd, data)
        finally:
            os.close(fd)
        return

    if path.is_symlink():
        raise OSError(f"refusing to write through a symlink: {path}")
    if path.exists():
        path.unlink()
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_BINARY", 0), 0o600)
    try:
        os.write(fd, data)
    finally:
        os.close(fd)


async def peek(session_id: str, limit: int = 10) -> list[Snapshot]:
    try:
        from app.redis_client import get_redis

        redis = await get_redis()
        if redis is None:
            return []
        items = await redis.lrange(_key(session_id), 0, max(0, limit - 1))
    except Exception as e:  # noqa: BLE001
        logger.warning("undo snapshot peek failed: %s", e)
        return []
    out: list[Snapshot] = []
    for raw in items or []:
        snapshot = _decode(raw)
        if snapshot is not None:
            out.append(snapshot)
    return out


def _decode(raw: object) -> Snapshot | None:
    import json

    if isinstance(raw, (bytes, bytearray)):
        raw = raw.decode("utf-8", "replace")
    try:
        data = json.loads(str(raw))
    except Exception:  # noqa: BLE001 - 快照损坏按"无快照"处理
        return None
    if not isinstance(data, dict) or not data.get("path"):
        return None
    return Snapshot(
        path=str(data.get("path", "")),
        existed=bool(data.get("existed", False)),
        content=str(data.get("content", "")),
        tool=str(data.get("tool", "")),
        at=float(data.get("at", 0.0)),
        content_b64=str(data.get("content_b64", "") or ""),
    )


def restore(snapshot: Snapshot) -> str:
    from app.tools.sandbox import workspace_dir

    path = Path(snapshot.path)
    try:
        base = workspace_dir().resolve()
        if not path.resolve().is_relative_to(base):
            return f"refused: {path} is outside the workspace"
    except Exception as e:  # noqa: BLE001 - 校验不可完成时不冒险
        return f"refused: cannot verify workspace boundary ({e})"

    raw = _snapshot_bytes(snapshot)

    try:
        if snapshot.existed:
            path.parent.mkdir(parents=True, exist_ok=True)
            _write_no_follow(path, raw)
            return f"restored {path}（{len(raw)} 字节）"
        if path.exists():
            path.unlink()
            return f"removed {path}（它是那次写入新建的）"
        return f"{path} 已不存在（无需处理）"
    except Exception as e:  # noqa: BLE001
        logger.warning("undo restore failed (%s): %s", path, e)
        return f"failed to restore {path}: {e}"


async def snapshot_before_write(session_id: str, target: Path, tool: str) -> str:
    try:
        if not target.exists():
            ok = await push(
                session_id, Snapshot(path=str(target), existed=False, content="", tool=tool, at=time.time())
            )
            return "" if ok else "this write will NOT be undoable (snapshot store unavailable)"
        raw = target.read_bytes()
        if len(raw) > MAX_SNAPSHOT_BYTES:
            return (
                f"this write will NOT be undoable: existing file exceeds "
                f"{MAX_SNAPSHOT_BYTES // 1024}KB snapshot limit"
            )
        ok = await push(
            session_id,
            Snapshot(
                path=str(target),
                existed=True,
                content_b64=base64.b64encode(raw).decode("ascii"),
                content=raw.decode("utf-8", errors="replace"),
                tool=tool,
                at=time.time(),
            ),
        )
        return "" if ok else "this write will NOT be undoable (snapshot store unavailable)"
    except Exception as e:  # noqa: BLE001 - 快照失败不该阻断写入
        logger.warning("undo snapshot failed (%s): %s", target, e)
        return f"this write will NOT be undoable ({e})"
