from __future__ import annotations

import ctypes
import ctypes.wintypes as wt
import logging
import os
import re
import sys
from dataclasses import dataclass
from typing import Any

logger = logging.getLogger(__name__)

IS_WINDOWS = sys.platform == "win32"

JOB_OBJECT_LIMIT_PROCESS_TIME = 0x00000002
JOB_OBJECT_LIMIT_ACTIVE_PROCESS = 0x00000008
JOB_OBJECT_LIMIT_PROCESS_MEMORY = 0x00000100
JOB_OBJECT_LIMIT_JOB_MEMORY = 0x00000200
JOB_OBJECT_LIMIT_DIE_ON_UNHANDLED_EXCEPTION = 0x00000400
JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE = 0x00002000
JobObjectExtendedLimitInformation = 9

PROCESS_SET_QUOTA = 0x0100
PROCESS_TERMINATE = 0x0001

TOKEN_QUERY = 0x0008
TOKEN_ADJUST_DEFAULT = 0x0080
TOKEN_DUPLICATE = 0x0002
TokenIntegrityLevel = 25

INTEGRITY_LOW = "S-1-16-4096"
INTEGRITY_MEDIUM = "S-1-16-8192"


@dataclass(frozen=True)
class ResourceLimits:

    memory_bytes: int = 512 * 1024 * 1024
    cpu_seconds: int = 60
    active_processes: int = 16

    def to_flags(self) -> tuple[int, JOBOBJECT_EXTENDED_LIMIT_INFORMATION]:
        flags = JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | JOB_OBJECT_LIMIT_DIE_ON_UNHANDLED_EXCEPTION
        info = JOBOBJECT_EXTENDED_LIMIT_INFORMATION()
        if self.memory_bytes:
            flags |= JOB_OBJECT_LIMIT_PROCESS_MEMORY | JOB_OBJECT_LIMIT_JOB_MEMORY
            info.ProcessMemoryLimit = self.memory_bytes
            info.JobMemoryLimit = self.memory_bytes
        if self.cpu_seconds:
            flags |= JOB_OBJECT_LIMIT_PROCESS_TIME
            info.BasicLimitInformation.PerProcessUserTimeLimit = int(self.cpu_seconds * 10_000_000)
        if self.active_processes:
            flags |= JOB_OBJECT_LIMIT_ACTIVE_PROCESS
            info.BasicLimitInformation.ActiveProcessLimit = self.active_processes
        info.BasicLimitInformation.LimitFlags = flags
        return flags, info


class _IO_COUNTERS(ctypes.Structure):  # noqa: N801 — 沿用 Windows SDK 原名，便于对照文档
    _fields_ = [
        ("ReadOperationCount", ctypes.c_ulonglong),
        ("WriteOperationCount", ctypes.c_ulonglong),
        ("OtherOperationCount", ctypes.c_ulonglong),
        ("ReadTransferCount", ctypes.c_ulonglong),
        ("WriteTransferCount", ctypes.c_ulonglong),
        ("OtherTransferCount", ctypes.c_ulonglong),
    ]


class _JOBOBJECT_BASIC_LIMIT_INFORMATION(ctypes.Structure):  # noqa: N801 — 沿用 Windows SDK 原名，便于对照文档
    _fields_ = [
        ("PerProcessUserTimeLimit", ctypes.c_int64),
        ("PerJobUserTimeLimit", ctypes.c_int64),
        ("LimitFlags", wt.DWORD),
        ("MinimumWorkingSetSize", ctypes.c_size_t),
        ("MaximumWorkingSetSize", ctypes.c_size_t),
        ("ActiveProcessLimit", wt.DWORD),
        ("Affinity", ctypes.c_size_t),
        ("PriorityClass", wt.DWORD),
        ("SchedulingClass", wt.DWORD),
    ]


class JOBOBJECT_EXTENDED_LIMIT_INFORMATION(ctypes.Structure):  # noqa: N801 — 沿用 Windows SDK 原名，便于对照文档
    _fields_ = [
        ("BasicLimitInformation", _JOBOBJECT_BASIC_LIMIT_INFORMATION),
        ("IoInfo", _IO_COUNTERS),
        ("ProcessMemoryLimit", ctypes.c_size_t),
        ("JobMemoryLimit", ctypes.c_size_t),
        ("PeakProcessMemoryUsed", ctypes.c_size_t),
        ("PeakJobMemoryUsed", ctypes.c_size_t),
    ]


class _SID_AND_ATTRIBUTES(ctypes.Structure):  # noqa: N801 — 沿用 Windows SDK 原名，便于对照文档
    _fields_ = [("Sid", ctypes.c_void_p), ("Attributes", wt.DWORD)]


class _TOKEN_MANDATORY_LABEL(ctypes.Structure):  # noqa: N801 — 沿用 Windows SDK 原名，便于对照文档
    _fields_ = [("Label", _SID_AND_ATTRIBUTES)]


def _load_dlls() -> tuple[Any, Any, Any] | None:
    if not IS_WINDOWS:
        return None
    try:
        k32 = ctypes.WinDLL("kernel32", use_last_error=True)
        advapi = ctypes.WinDLL("advapi32", use_last_error=True)
        userenv = ctypes.WinDLL("userenv", use_last_error=True)
    except OSError:  # pragma: no cover
        return None

    k32.GetCurrentProcess.restype = wt.HANDLE
    k32.GetCurrentProcess.argtypes = []
    k32.CreateJobObjectW.restype = wt.HANDLE
    k32.CreateJobObjectW.argtypes = [ctypes.c_void_p, wt.LPCWSTR]
    k32.SetInformationJobObject.restype = wt.BOOL
    k32.AssignProcessToJobObject.restype = wt.BOOL
    k32.AssignProcessToJobObject.argtypes = [wt.HANDLE, wt.HANDLE]
    k32.OpenProcess.restype = wt.HANDLE
    k32.OpenProcess.argtypes = [wt.DWORD, wt.BOOL, wt.DWORD]
    k32.CloseHandle.restype = wt.BOOL
    k32.CloseHandle.argtypes = [wt.HANDLE]

    advapi.OpenProcessToken.restype = wt.BOOL
    advapi.OpenProcessToken.argtypes = [wt.HANDLE, wt.DWORD, ctypes.POINTER(wt.HANDLE)]
    advapi.SetTokenInformation.restype = wt.BOOL
    advapi.ConvertStringSidToSidW.restype = wt.BOOL
    advapi.ConvertStringSidToSidW.argtypes = [wt.LPCWSTR, ctypes.POINTER(ctypes.c_void_p)]

    userenv.CreateAppContainerProfile.restype = ctypes.c_long
    userenv.DeleteAppContainerProfile.restype = ctypes.c_long
    userenv.DeleteAppContainerProfile.argtypes = [wt.LPCWSTR]
    return k32, advapi, userenv


_DLLS = _load_dlls()


class JobObject:

    def __init__(self, limits: ResourceLimits | None = None) -> None:
        self.limits = limits or ResourceLimits()
        self._handle: Any = None
        self.assigned: list[int] = []

    def __enter__(self) -> JobObject:
        self.open()
        return self

    def __exit__(self, *exc: object) -> None:
        self.close()

    def open(self) -> bool:
        if not IS_WINDOWS or _DLLS is None:
            return False
        k32 = _DLLS[0]
        handle = k32.CreateJobObjectW(None, None)
        if not handle:
            logger.warning("CreateJobObjectW failed: %s", ctypes.get_last_error())
            return False
        _, info = self.limits.to_flags()
        ok = k32.SetInformationJobObject(
            handle,
            JobObjectExtendedLimitInformation,
            ctypes.byref(info),
            ctypes.sizeof(info),
        )
        if not ok:
            logger.warning("SetInformationJobObject failed: %s", ctypes.get_last_error())
            k32.CloseHandle(handle)
            return False
        self._handle = handle
        return True

    def assign(self, pid: int) -> bool:
        if not self._handle or not IS_WINDOWS or _DLLS is None:
            return False
        k32 = _DLLS[0]
        hproc = k32.OpenProcess(PROCESS_SET_QUOTA | PROCESS_TERMINATE, False, pid)
        if not hproc:
            logger.debug("OpenProcess(%s) failed: %s", pid, ctypes.get_last_error())
            return False
        try:
            ok = bool(k32.AssignProcessToJobObject(self._handle, hproc))
            if ok:
                self.assigned.append(pid)
            else:
                logger.debug(
                    "AssignProcessToJobObject(%s) failed: %s", pid, ctypes.get_last_error()
                )
            return ok
        finally:
            k32.CloseHandle(hproc)

    def close(self) -> None:
        if self._handle and IS_WINDOWS and _DLLS is not None:
            _DLLS[0].CloseHandle(self._handle)
            self._handle = None

    def __del__(self) -> None:
        try:
            self.close()
        except Exception:  # noqa: BLE001 — 解释器关闭阶段不该因析构抛错
            pass


def set_integrity_level(sid_string: str = INTEGRITY_LOW) -> bool:
    if not IS_WINDOWS or _DLLS is None:
        return False
    k32, advapi, _ = _DLLS
    token = wt.HANDLE()
    if not advapi.OpenProcessToken(
        k32.GetCurrentProcess(), TOKEN_QUERY | TOKEN_ADJUST_DEFAULT, ctypes.byref(token)
    ):
        logger.warning("OpenProcessToken failed: %s", ctypes.get_last_error())
        return False
    try:
        sid = ctypes.c_void_p()
        if not advapi.ConvertStringSidToSidW(sid_string, ctypes.byref(sid)):
            logger.warning("ConvertStringSidToSidW failed: %s", ctypes.get_last_error())
            return False
        try:
            label = _TOKEN_MANDATORY_LABEL()
            label.Label.Sid = sid
            label.Label.Attributes = 0x00000020
            sid_len = 12
            ok = advapi.SetTokenInformation(
                token,
                TokenIntegrityLevel,
                ctypes.byref(label),
                ctypes.sizeof(label) + sid_len,
            )
            if not ok:
                logger.warning("SetTokenInformation failed: %s", ctypes.get_last_error())
            return bool(ok)
        finally:
            k32.LocalFree(sid) if hasattr(k32, "LocalFree") else None
    finally:
        k32.CloseHandle(token)


APP_CONTAINER_PREFIX = "chiron-sandbox-"


def appcontainer_name(suffix: str = "default") -> str:
    safe = "".join(ch for ch in suffix if ch.isalnum() or ch in "-_") or "default"
    return f"{APP_CONTAINER_PREFIX}{safe}"


def ensure_appcontainer(name: str) -> tuple[bool, str, str]:
    if not IS_WINDOWS or _DLLS is None:
        return False, "", "非 Windows 平台"
    _, advapi, userenv = _DLLS
    sid_ptr = ctypes.c_void_p()
    hr = userenv.CreateAppContainerProfile(name, name, name, None, 0, ctypes.byref(sid_ptr))
    code = hr & 0xFFFFFFFF
    if code == 0x800700B7:
        userenv.DeriveAppContainerSidFromAppContainerName.restype = ctypes.c_long
        userenv.DeriveAppContainerSidFromAppContainerName.argtypes = [
            wt.LPCWSTR,
            ctypes.POINTER(ctypes.c_void_p),
        ]
        hr2 = userenv.DeriveAppContainerSidFromAppContainerName(name, ctypes.byref(sid_ptr))
        if hr2 != 0:
            return False, "", f"DeriveSid hr=0x{hr2 & 0xFFFFFFFF:08X}"
    elif code != 0:
        return False, "", f"CreateAppContainerProfile hr=0x{code:08X}"

    advapi.ConvertSidToStringSidW.restype = wt.BOOL
    advapi.ConvertSidToStringSidW.argtypes = [ctypes.c_void_p, ctypes.POINTER(wt.LPWSTR)]
    out = wt.LPWSTR()
    if not advapi.ConvertSidToStringSidW(sid_ptr, ctypes.byref(out)):
        return False, "", "ConvertSidToStringSidW failed"
    return True, out.value or "", ""


def grant_appcontainer_path(sid: str, path: str, *, modify: bool = True) -> tuple[bool, str]:
    if not IS_WINDOWS:
        return False, "非 Windows 平台"
    if not sid:
        return False, "缺少包 SID"
    right = "(OI)(CI)(M)" if modify else "(OI)(CI)(RX)"
    try:
        import subprocess

        r = subprocess.run(
            ["icacls", path, "/grant", f"*{sid}:{right}"],
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=60,
        )
    except (OSError, subprocess.SubprocessError) as exc:
        return False, f"icacls 执行失败: {exc}"
    if r.returncode != 0:
        return False, f"icacls 返回 {r.returncode}: {(r.stdout or r.stderr).strip()[:200]}"
    return True, ""


def remove_appcontainer_path(sid: str, path: str) -> tuple[bool, str]:
    if not IS_WINDOWS or not sid:
        return False, "非 Windows 平台或缺少 SID"
    try:
        import subprocess

        r = subprocess.run(
            ["icacls", path, "/remove", f"*{sid}"],
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=60,
        )
    except (OSError, subprocess.SubprocessError) as exc:
        return False, f"icacls 执行失败: {exc}"
    return r.returncode == 0, (r.stdout or r.stderr).strip()[:200]


INTEGRITY_LABEL_LOW = "(OI)(CI)L"
INTEGRITY_LABEL_MEDIUM = "(OI)(CI)M"

_APPCONTAINER_SID_RE = re.compile(r"S-1-15-2(?:-\d+)+")


def remove_appcontainer_aces(path: str) -> tuple[bool, list[str], str]:
    if not IS_WINDOWS:
        return False, [], "非 Windows 平台"
    try:
        import subprocess

        listed = subprocess.run(
            ["icacls", path],
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=60,
        )
    except (OSError, subprocess.SubprocessError) as exc:
        return False, [], f"icacls 列举失败: {exc}"
    if listed.returncode != 0:
        return False, [], f"icacls 列举返回 {listed.returncode}"

    sids: list[str] = []
    for m in _APPCONTAINER_SID_RE.findall(listed.stdout or ""):
        if m not in sids:
            sids.append(m)
    if not sids:
        return True, [], ""

    for sid in sids:
        try:
            rm = subprocess.run(
                ["icacls", path, "/remove:g", f"*{sid}"],
                capture_output=True,
                text=True,
                encoding="utf-8",
                errors="replace",
                timeout=60,
            )
        except (OSError, subprocess.SubprocessError) as exc:
            return False, sids, f"icacls 移除 {sid} 失败: {exc}"
        if rm.returncode != 0:
            return False, sids, f"icacls 移除 {sid} 返回 {rm.returncode}: " + (
                (rm.stdout or rm.stderr).strip()[:200]
            )
    logger.info("removed stale AppContainer ACEs from %s: %s", path, sids)
    return True, sids, ""


def set_path_integrity(path: str, label: str = INTEGRITY_LABEL_LOW) -> tuple[bool, str]:
    if not IS_WINDOWS:
        return False, "非 Windows 平台"
    try:
        import subprocess

        r = subprocess.run(
            ["icacls", path, "/setintegritylevel", label],
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=60,
        )
    except (OSError, subprocess.SubprocessError) as exc:
        return False, f"icacls 执行失败: {exc}"
    if r.returncode != 0:
        return False, f"icacls 返回 {r.returncode}: {(r.stdout or r.stderr).strip()[:200]}"
    return True, ""


def current_user_principal() -> str:
    user = (os.environ.get("USERNAME") or "").strip()
    domain = (os.environ.get("USERDOMAIN") or "").strip()
    if user and domain:
        return f"{domain}\\{user}"
    return user


def grant_current_user_full_control(path: str) -> tuple[bool, str]:
    if not IS_WINDOWS:
        return False, "非 Windows 平台"
    principal = current_user_principal()
    if not principal:
        return False, "无法确定当前用户（USERNAME 为空）"
    try:
        import subprocess

        r = subprocess.run(
            ["icacls", path, "/grant:r", f"{principal}:(OI)(CI)F"],
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=60,
        )
    except (OSError, subprocess.SubprocessError) as exc:
        return False, f"icacls 授权失败: {exc}"
    if r.returncode != 0:
        return False, f"icacls 授权返回 {r.returncode}: {(r.stdout or r.stderr).strip()[:200]}"
    logger.info("工作区 %s 已给 %s 授完全控制（仅为可写完整性标签）", path, principal)
    return True, ""


def delete_appcontainer(name: str) -> tuple[bool, str]:
    if not IS_WINDOWS or _DLLS is None:
        return False, "非 Windows 平台"
    _, _, userenv = _DLLS
    hr = userenv.DeleteAppContainerProfile(name)
    code = hr & 0xFFFFFFFF
    if code in (0, 0x80070002):
        return True, ""
    return False, f"hr=0x{code:08X}"


def capability_report() -> dict[str, Any]:
    report: dict[str, Any] = {
        "platform": sys.platform,
        "is_windows": IS_WINDOWS,
        "dlls_loaded": _DLLS is not None,
        "job_object": False,
        "low_integrity": False,
        "appcontainer": False,
        "appcontainer_sid": "",
        "notes": [],
    }
    if not IS_WINDOWS:
        report["notes"].append("非 Windows：使用 POSIX setrlimit 路径")
        return report
    if _DLLS is None:
        report["notes"].append("无法加载 kernel32/advapi32/userenv")
        return report

    job = JobObject()
    report["job_object"] = job.open()
    job.close()

    k32, advapi, _ = _DLLS
    token = wt.HANDLE()
    if advapi.OpenProcessToken(
        k32.GetCurrentProcess(), TOKEN_QUERY | TOKEN_ADJUST_DEFAULT, ctypes.byref(token)
    ):
        report["low_integrity"] = True
        k32.CloseHandle(token)
    else:
        report["notes"].append(f"OpenProcessToken 失败: {ctypes.get_last_error()}")

    probe_name = appcontainer_name("probe")
    ok, sid, err = ensure_appcontainer(probe_name)
    report["appcontainer"] = ok
    report["appcontainer_sid"] = sid
    if ok:
        delete_appcontainer(probe_name)
    elif err:
        report["notes"].append(f"AppContainer: {err}")

    return report


__all__ = [
    "APP_CONTAINER_PREFIX",
    "INTEGRITY_LOW",
    "INTEGRITY_MEDIUM",
    "IS_WINDOWS",
    "JobObject",
    "ResourceLimits",
    "appcontainer_name",
    "capability_report",
    "delete_appcontainer",
    "ensure_appcontainer",
    "grant_appcontainer_path",
    "remove_appcontainer_path",
    "set_integrity_level",
]
