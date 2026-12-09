from __future__ import annotations

import asyncio
import logging
import time
from collections.abc import Awaitable, Callable
from typing import Any

from app.memory.layers import EntryChannel, SessionMeta

logger = logging.getLogger(__name__)


IDLE_TTL = 15 * 60


class SessionMetaStore:

    def __init__(self) -> None:
        self._store: dict[str, SessionMeta] = {}
        self._cleanup_task: asyncio.Task[None] | None = None


    def create(
        self,
        session_id: str,
        tenant_id: int,
        user_id: str,
        entry_channel: EntryChannel = "web",
        mode: str = "agent",
    ) -> SessionMeta:
        if session_id in self._store:
            logger.warning("Session %s already exists, overwriting", session_id)

        now = time.time()
        meta = SessionMeta(
            session_id=session_id,
            tenant_id=tenant_id,
            user_id=user_id,
            entry_channel=entry_channel,
            mode=mode,
            started_at=now,
            last_active_at=now,
        )
        self._store[session_id] = meta
        logger.debug(
            "Created session meta for %s (user=%s, tenant=%s)",
            session_id,
            user_id,
            tenant_id,
        )
        return meta

    def get(self, session_id: str) -> SessionMeta | None:
        meta = self._store.get(session_id)
        if meta is None:
            return None

        if time.time() - meta.last_active_at > IDLE_TTL:
            logger.info(
                "Session %s expired (idle > %d min)", session_id, IDLE_TTL // 60
            )
            self.delete(session_id)
            return None

        return meta

    def update(self, session_id: str, **kwargs: Any) -> SessionMeta | None:
        meta = self._store.get(session_id)
        if meta is None:
            logger.warning("Session %s not found for update", session_id)
            return None

        for key, value in kwargs.items():
            if hasattr(meta, key):
                setattr(meta, key, value)
            else:
                logger.warning("SessionMeta has no attribute '%s', skipping", key)

        meta.last_active_at = time.time()
        return meta

    def delete(self, session_id: str) -> bool:
        if session_id in self._store:
            del self._store[session_id]
            logger.debug("Deleted session meta for %s", session_id)
            return True
        return False


    def get_all(self) -> list[SessionMeta]:
        self._cleanup_expired()
        return list(self._store.values())

    def count(self) -> int:
        self._cleanup_expired()
        return len(self._store)


    def _expired_sessions(self) -> list[str]:
        now = time.time()
        return [
            sid
            for sid, meta in self._store.items()
            if now - meta.last_active_at > IDLE_TTL
        ]

    def _cleanup_expired(self) -> int:
        expired = self._expired_sessions()
        for sid in expired:
            logger.debug("Cleaning up expired session %s", sid)
            del self._store[sid]

        if expired:
            logger.info("Cleaned up %d expired sessions", len(expired))
        return len(expired)

    async def start_periodic_cleanup(
        self,
        interval: int = 60,
        *,
        on_expired: Callable[[str], Awaitable[None]] | None = None,
    ) -> None:
        if self._cleanup_task is not None and not self._cleanup_task.done():
            logger.warning("Periodic cleanup task already running")
            return

        async def _cleanup_loop() -> None:
            logger.info("Starting periodic cleanup (every %d seconds)", interval)
            try:
                while True:
                    await asyncio.sleep(interval)
                    expired = self._expired_sessions()
                    for sid in expired:
                        if on_expired is None:
                            continue
                        try:
                            await on_expired(sid)
                        except Exception as e:  # noqa: BLE001 — 一个会话通知失败不该拖垮清理
                            logger.warning("on_expired(%s) failed: %s", sid, e)
                    for sid in expired:
                        self._store.pop(sid, None)
                    if expired:
                        logger.info("Cleaned up %d expired sessions", len(expired))
            except asyncio.CancelledError:
                logger.info("Periodic cleanup task cancelled")
            except Exception as e:
                logger.error("Periodic cleanup task failed: %s", e)

        self._cleanup_task = asyncio.create_task(_cleanup_loop())

    async def stop_periodic_cleanup(self) -> None:
        if self._cleanup_task is not None and not self._cleanup_task.done():
            self._cleanup_task.cancel()
            try:
                await self._cleanup_task
            except asyncio.CancelledError:
                pass
            self._cleanup_task = None
            logger.info("Periodic cleanup task stopped")

    def clear(self) -> None:
        self._store.clear()
        logger.info("Session meta store cleared")
