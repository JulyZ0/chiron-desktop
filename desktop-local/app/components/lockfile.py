from __future__ import annotations

import os
import time
from pathlib import Path

if os.name == "nt":  # pragma: no cover —— 平台分支，两边各在一套 CI 上跑
    import msvcrt
else:  # pragma: no cover
    import fcntl

_LOCK_BYTES = 1

DEFAULT_LOCK_TIMEOUT = 30.0
_POLL_INTERVAL = 0.05


class LockTimeoutError(TimeoutError):
    pass


class ComponentDirLock:

    def __init__(self, path: Path, *, timeout: float = DEFAULT_LOCK_TIMEOUT) -> None:
        self.path = Path(path)
        self.timeout = timeout
        self._fd: int | None = None

    def acquire(self) -> None:
        self.path.parent.mkdir(parents=True, exist_ok=True)
        fd = os.open(str(self.path), os.O_RDWR | os.O_CREAT, 0o644)
        try:
            if os.fstat(fd).st_size < _LOCK_BYTES:
                os.write(fd, b"\0" * _LOCK_BYTES)
            deadline = time.monotonic() + self.timeout
            while True:
                try:
                    self._try_lock(fd)
                except OSError:
                    if time.monotonic() >= deadline:
                        raise LockTimeoutError(
                            f"在 {self.timeout}s 内没有拿到组件目录锁 {self.path}"
                            "（可能另一个 core 实例正在安装/卸载组件）"
                        ) from None
                    time.sleep(_POLL_INTERVAL)
                else:
                    self._fd = fd
                    return
        except BaseException:
            os.close(fd)
            raise

    def release(self) -> None:
        fd, self._fd = self._fd, None
        if fd is None:
            return
        try:
            self._unlock(fd)
        finally:
            os.close(fd)

    def __enter__(self) -> ComponentDirLock:
        self.acquire()
        return self

    def __exit__(self, *exc_info: object) -> None:
        self.release()

    @staticmethod
    def _try_lock(fd: int) -> None:
        if os.name == "nt":  # pragma: no cover
            os.lseek(fd, 0, os.SEEK_SET)
            msvcrt.locking(fd, msvcrt.LK_NBLCK, _LOCK_BYTES)
        else:  # pragma: no cover
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)

    @staticmethod
    def _unlock(fd: int) -> None:
        if os.name == "nt":  # pragma: no cover
            os.lseek(fd, 0, os.SEEK_SET)
            msvcrt.locking(fd, msvcrt.LK_UNLCK, _LOCK_BYTES)
        else:  # pragma: no cover
            fcntl.flock(fd, fcntl.LOCK_UN)
