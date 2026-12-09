from __future__ import annotations

import ctypes
import os
import shutil
from dataclasses import dataclass, field
from functools import lru_cache
from pathlib import Path

TIGHT_FREE_BYTES = 8 * 1024 * 1024 * 1024

STRATEGY_SERIAL = "serial-copy"
STRATEGY_THREADED = "threaded-copy"
STRATEGY_CHECKOUT = "git-checkout"


@dataclass(frozen=True)
class VolumeInfo:

    root: str = ""
    fs: str = ""
    free_bytes: int = 0
    total_bytes: int = 0
    same_volume_as_source: bool = False
    cow: str = "none"
    projfs: bool = False
    notes: list[str] = field(default_factory=list)

    def as_dict(self) -> dict[str, object]:
        return {
            "root": self.root,
            "fs": self.fs,
            "free_bytes": self.free_bytes,
            "total_bytes": self.total_bytes,
            "same_volume_as_source": self.same_volume_as_source,
            "cow": self.cow,
            "projfs": self.projfs,
            "tight_free": 0 < self.free_bytes < TIGHT_FREE_BYTES,
            "notes": list(self.notes),
        }


def projfs_available() -> bool:
    if os.name != "nt":
        return False
    system_root = os.environ.get("SystemRoot") or r"C:\Windows"
    return Path(system_root, "System32", "ProjectedFSLib.dll").exists()


def _volume_mount_point(path: Path) -> str:
    if os.name != "nt":
        return "/"
    buffer = ctypes.create_unicode_buffer(261)
    fn = ctypes.windll.kernel32.GetVolumePathNameW
    if not fn(str(path), buffer, len(buffer)):
        return ""
    return buffer.value


def _volume_name(path: Path) -> str:
    if os.name != "nt":
        try:
            return f"dev:{os.stat(path).st_dev}"
        except OSError:
            return ""
    mount = _volume_mount_point(path)
    if not mount:
        return ""
    buffer = ctypes.create_unicode_buffer(261)
    fn = ctypes.windll.kernel32.GetVolumeNameForVolumeMountPointW
    if not fn(mount, buffer, len(buffer)):
        return ""
    return buffer.value.lower()


def _fs_name(path: Path) -> str:
    if os.name != "nt":
        return _posix_fs_name(path)
    mount = _volume_mount_point(path)
    if not mount:
        return ""
    fs_buffer = ctypes.create_unicode_buffer(64)
    fn = ctypes.windll.kernel32.GetVolumeInformationW
    ok = fn(
        mount,
        None,
        0,
        None,
        None,
        None,
        fs_buffer,
        len(fs_buffer),
    )
    return fs_buffer.value.lower() if ok else ""


def _posix_fs_name(path: Path) -> str:
    try:
        target = str(Path(path).resolve())
    except OSError:
        return "posix"
    mountinfo = Path("/proc/self/mountinfo")
    if not mountinfo.exists():
        return "posix"
    best_len = -1
    best_fs = ""
    try:
        with mountinfo.open("r", encoding="utf-8", errors="replace") as handle:
            for line in handle:
                fields = line.split()
                if len(fields) < 5 or "-" not in fields:
                    continue
                mount_point = fields[4]
                fstype = fields[fields.index("-") + 1] if fields.index("-") + 1 < len(fields) else ""
                if not fstype:
                    continue
                if target == mount_point or target.startswith(mount_point.rstrip("/") + "/"):
                    if len(mount_point) > best_len:
                        best_len = len(mount_point)
                        best_fs = fstype.lower()
    except OSError:
        return "posix"
    return best_fs or "posix"


def _existing_ancestor(path: Path) -> Path:
    current = path
    for _ in range(64):
        try:
            if current.exists():
                return current
        except OSError:
            pass
        parent = current.parent
        if parent == current:
            break
        current = parent
    return path


@lru_cache(maxsize=16)
def _probe_cached(root_str: str, source_str: str) -> VolumeInfo:
    root = Path(root_str)
    source = Path(source_str)
    probe_root = _existing_ancestor(root)
    probe_source = _existing_ancestor(source) if source_str else probe_root
    notes: list[str] = []
    try:
        usage = shutil.disk_usage(probe_root)
        free_bytes, total_bytes = usage.free, usage.total
    except OSError as exc:
        notes.append(f"disk usage unavailable: {exc}")
        free_bytes = total_bytes = 0

    fs = _fs_name(probe_root)
    root_volume = _volume_name(probe_root)
    same_volume = bool(root_volume) and root_volume == _volume_name(probe_source)
    cow = "none"
    if fs == "refs" and same_volume:
        cow = "block-clone"
    elif fs in {"btrfs", "xfs"} and same_volume:
        cow = "reflink"
    elif fs == "apfs" and same_volume:
        cow = "clonefile"

    if free_bytes and free_bytes < TIGHT_FREE_BYTES:
        notes.append(
            f"low free space on shadow volume ({free_bytes / 1024 / 1024 / 1024:.1f} GB): "
            "creation is slower on a nearly-full volume (measured 8.9s vs 3.4s for the same 88 MB tree)"
        )
    if not same_volume:
        notes.append("shadow root is on a different volume than the project; copy is required")
    projfs = projfs_available()
    if os.name == "nt":
        if not projfs:
            notes.append(
                "ProjFS is not available on this machine; the zero-copy strategy needs "
                "`Enable-WindowsOptionalFeature -Online -FeatureName Client-ProjFS`"
            )
    elif cow == "none":
        notes.append(
            "ProjFS is Windows-only and unavailable on this platform; zero-copy is off because "
            f"fs={fs or 'unknown'} with same_volume={same_volume} offers no reflink/clonefile support"
        )

    return VolumeInfo(
        root=str(root),
        fs=fs,
        free_bytes=free_bytes,
        total_bytes=total_bytes,
        same_volume_as_source=same_volume,
        cow=cow,
        projfs=projfs,
        notes=notes,
    )


def volume_info(root: Path, source: Path | None = None) -> VolumeInfo:
    try:
        key_root = str(Path(root).resolve())
    except OSError:
        key_root = str(root)
    try:
        key_source = str(Path(source).resolve()) if source else ""
    except OSError:
        key_source = ""
    try:
        return _probe_cached(key_root, key_source)
    except Exception:  # noqa: BLE001 — 探测是增强信息，不能拖垮创建
        return VolumeInfo(root=key_root, notes=["volume probe failed"])


def reset_cache() -> None:
    _probe_cached.cache_clear()


def choose_strategy(info: VolumeInfo) -> str:
    if info.free_bytes and info.free_bytes < TIGHT_FREE_BYTES:
        return STRATEGY_SERIAL
    return STRATEGY_SERIAL


__all__ = [
    "STRATEGY_CHECKOUT",
    "STRATEGY_SERIAL",
    "STRATEGY_THREADED",
    "TIGHT_FREE_BYTES",
    "VolumeInfo",
    "choose_strategy",
    "projfs_available",
    "reset_cache",
    "volume_info",
]
