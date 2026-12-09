from __future__ import annotations

import ctypes
import ctypes.wintypes as wt
import logging
import os
import subprocess
from dataclasses import dataclass
from typing import Any

from app.isolation import win as _win_mod

win = _win_mod

logger = logging.getLogger(__name__)

SYNTHETIC_SID = "S-1-0-0"

WIN_NULL_SID = 0
WIN_WORLD_SID = 1

DISABLE_MAX_PRIVILEGE = 0x1
WRITE_RESTRICTED = 0x8

SE_GROUP_ENABLED = 0x4

TOKEN_LOGON_SID = 28

TOKEN_USER = 1

TOKEN_ELEVATION = 20

TOKEN_DUPLICATE = 0x0002
TOKEN_ASSIGN_PRIMARY = 0x0001

PROCESS_QUERY_LIMITED_INFORMATION = 0x1000

TOKEN_QUERY = 0x0008
TOKEN_ADJUST_PRIVILEGES = 0x0020

SE_PRIVILEGE_ENABLED = 0x0000_0002

ERROR_NOT_ALL_ASSIGNED = 1300

SE_ASSIGN_PRIMARY_TOKEN_NAME = "SeAssignPrimaryTokenPrivilege"
SE_INCREASE_QUOTA_NAME = "SeIncreaseQuotaPrivilege"

SE_TCB_NAME = "SeTcbPrivilege"

LAUNCH_PRIVILEGES = (SE_ASSIGN_PRIMARY_TOKEN_NAME, SE_INCREASE_QUOTA_NAME)

TOKEN_TARGET_UNAVAILABLE = "token_target_unavailable"

_LOCAL_FREE = None

DESKTOP_NAME = "ChironSandbox"

def exec_ready() -> bool:
    if not win.IS_WINDOWS:
        return False
    from app.isolation import win_launch

    return win_launch.exec_ready()


def exec_unavailable_reason() -> str:
    if not win.IS_WINDOWS:
        return "非 Windows 平台"
    from app.isolation import win_launch

    if win_launch.exec_ready():
        return ""
    detail = win_launch.exec_error()

    helper_ok, helper_reason = win_launch.helper_available()
    if not helper_ok:
        return (
            f"受限令牌执行层不可用（{detail or '未知原因'}）；"
            f"提权 helper 不可用（{helper_reason or '未启动'}）——"
            "请在设置页启用「受限令牌执行助手」（会请求一次管理员授权）"
        )
    return f"受限令牌执行层不可用（{detail or '未知原因'}）"



_PRIVILEGE_ERRORS: dict[str, str] = {}


def privilege_error(name: str) -> str:
    return _PRIVILEGE_ERRORS.get(name, "")


def _enable_privilege(name: str) -> bool:
    _PRIVILEGE_ERRORS.pop(name, None)
    if not win.IS_WINDOWS:
        _PRIVILEGE_ERRORS[name] = f"启用 {name} 失败：非 Windows 平台"
        return False
    adv = _advapi()
    k32 = _k32()
    if adv is None or k32 is None:
        _PRIVILEGE_ERRORS[name] = f"启用 {name} 失败：advapi32/kernel32 不可加载"
        return False

    token = wt.HANDLE()
    if not k32.OpenProcessToken(
        k32.GetCurrentProcess(),
        TOKEN_QUERY | TOKEN_ADJUST_PRIVILEGES,
        ctypes.byref(token),
    ):
        err = ctypes.get_last_error()
        _PRIVILEGE_ERRORS[name] = f"OpenProcessToken 失败 err={err}（无法调整 {name}）"
        return False
    try:
        luid = _LUID()
        if not adv.LookupPrivilegeValueW(None, name, ctypes.byref(luid)):
            err = ctypes.get_last_error()
            _PRIVILEGE_ERRORS[name] = (
                f"LookupPrivilegeValueW({name}) 失败 err={err}：本机安全策略里没有该特权"
            )
            return False

        state = _TOKEN_PRIVILEGES()
        state.PrivilegeCount = 1
        state.Privileges[0].Luid = luid
        state.Privileges[0].Attributes = SE_PRIVILEGE_ENABLED

        if not adv.AdjustTokenPrivileges(token, False, ctypes.byref(state), 0, None, None):
            err = ctypes.get_last_error()
            _PRIVILEGE_ERRORS[name] = f"AdjustTokenPrivileges({name}) 返回失败 err={err}"
            return False
        err = ctypes.get_last_error()
        if err == ERROR_NOT_ALL_ASSIGNED:
            _PRIVILEGE_ERRORS[name] = (
                f"AdjustTokenPrivileges({name}) 未生效 err={err}"
                "（当前进程令牌不含该特权：引擎/助手未提权，或被安全策略移除）"
            )
            return False
        return True
    except Exception as exc:  # noqa: BLE001 — 任何异常都按"没启用"处理（fail-closed）
        _PRIVILEGE_ERRORS[name] = f"启用 {name} 异常: {type(exc).__name__}: {exc}"
        return False
    finally:
        try:
            k32.CloseHandle(token)
        except Exception:  # noqa: BLE001
            pass


def enable_launch_privileges() -> tuple[bool, str]:
    enabled: list[str] = []
    failed: list[str] = []
    for name in LAUNCH_PRIVILEGES:
        if _enable_privilege(name):
            enabled.append(name)
        else:
            failed.append(privilege_error(name) or f"{name} 启用失败（原因未给出）")
    if not failed:
        logger.info("已启用 %s", "/".join(enabled))
        return True, ""
    reason = "受限启动所需特权未能启用：" + "；".join(failed)
    logger.warning("%s", reason)
    return False, reason


class _LUID(ctypes.Structure):
    _fields_ = [("LowPart", wt.DWORD), ("HighPart", wt.LONG)]


class _FILETIME(ctypes.Structure):  # noqa: N801 — 沿用 Windows SDK 原名

    _fields_ = [("dwLowDateTime", wt.DWORD), ("dwHighDateTime", wt.DWORD)]

    def as_int(self) -> int:
        return (int(self.dwHighDateTime) << 32) | int(self.dwLowDateTime)


class _TOKEN_GROUPS(ctypes.Structure):  # noqa: N801 — 沿用 Windows SDK 原名，便于对照文档
    _fields_ = [
        ("GroupCount", wt.DWORD),
        ("Groups", win._SID_AND_ATTRIBUTES * 1),  # noqa: SLF001 — 变长尾部，按 1 声明后手动索引
    ]


class _LUID_AND_ATTRIBUTES(ctypes.Structure):  # noqa: N801 — 沿用 Windows SDK 原名

    _fields_ = [("Luid", _LUID), ("Attributes", wt.DWORD)]


class _TOKEN_PRIVILEGES(ctypes.Structure):  # noqa: N801 — 沿用 Windows SDK 原名

    _fields_ = [
        ("PrivilegeCount", wt.DWORD),
        ("Privileges", _LUID_AND_ATTRIBUTES * 1),
    ]


class _STARTUPINFOW(ctypes.Structure):
    _fields_ = [
        ("cb", wt.DWORD),
        ("lpReserved", wt.LPWSTR),
        ("lpDesktop", wt.LPWSTR),
        ("lpTitle", wt.LPWSTR),
        ("dwX", wt.DWORD),
        ("dwY", wt.DWORD),
        ("dwXSize", wt.DWORD),
        ("dwYSize", wt.DWORD),
        ("dwXCountChars", wt.DWORD),
        ("dwYCountChars", wt.DWORD),
        ("dwFillAttribute", wt.DWORD),
        ("dwFlags", wt.DWORD),
        ("wShowWindow", wt.WORD),
        ("cbReserved2", wt.WORD),
        ("lpReserved2", ctypes.c_void_p),
        ("hStdInput", wt.HANDLE),
        ("hStdOutput", wt.HANDLE),
        ("hStdError", wt.HANDLE),
    ]


class _PROCESS_INFORMATION(ctypes.Structure):  # noqa: N801 — 沿用 Windows SDK 原名
    _fields_ = [
        ("hProcess", wt.HANDLE),
        ("hThread", wt.HANDLE),
        ("dwProcessId", wt.DWORD),
        ("dwThreadId", wt.DWORD),
    ]


def _advapi() -> Any:
    try:
        lib = ctypes.WinDLL("advapi32", use_last_error=True)
    except OSError:  # pragma: no cover - 仅非 Windows
        return None
    lib.CreateWellKnownSid.restype = wt.BOOL
    lib.CreateWellKnownSid.argtypes = [
        wt.DWORD,
        ctypes.c_void_p,
        ctypes.c_void_p,
        ctypes.POINTER(wt.DWORD),
    ]
    lib.CreateRestrictedToken.restype = wt.BOOL
    lib.CreateRestrictedToken.argtypes = [
        wt.HANDLE,
        wt.DWORD,
        wt.DWORD,
        ctypes.c_void_p,
        wt.DWORD,
        ctypes.c_void_p,
        wt.DWORD,
        ctypes.c_void_p,
        ctypes.POINTER(wt.HANDLE),
    ]
    lib.GetTokenInformation.restype = wt.BOOL
    lib.GetTokenInformation.argtypes = [
        wt.HANDLE,
        ctypes.c_int,
        ctypes.c_void_p,
        wt.DWORD,
        ctypes.POINTER(wt.DWORD),
    ]
    lib.ConvertSidToStringSidW.restype = wt.BOOL
    lib.ConvertSidToStringSidW.argtypes = [
        ctypes.c_void_p,
        ctypes.POINTER(wt.LPWSTR),
    ]
    lib.CreateProcessAsUserW.restype = wt.BOOL
    lib.CreateProcessAsUserW.argtypes = [
        wt.HANDLE,
        wt.LPCWSTR,
        wt.LPWSTR,
        ctypes.c_void_p,
        ctypes.c_void_p,
        wt.BOOL,
        wt.DWORD,
        ctypes.c_void_p,
        wt.LPCWSTR,
        ctypes.POINTER(_STARTUPINFOW),
        ctypes.POINTER(_PROCESS_INFORMATION),
    ]
    lib.LookupPrivilegeValueW.restype = wt.BOOL
    lib.LookupPrivilegeValueW.argtypes = [
        wt.LPCWSTR,
        wt.LPCWSTR,
        ctypes.POINTER(_LUID),
    ]
    lib.AdjustTokenPrivileges.restype = wt.BOOL
    lib.AdjustTokenPrivileges.argtypes = [
        wt.HANDLE,
        wt.BOOL,
        ctypes.POINTER(_TOKEN_PRIVILEGES),
        wt.DWORD,
        ctypes.c_void_p,
        ctypes.c_void_p,
    ]
    return lib


def _k32() -> Any:
    lib = ctypes.WinDLL("kernel32", use_last_error=True)
    lib.OpenProcessToken.restype = wt.BOOL
    lib.OpenProcessToken.argtypes = [wt.HANDLE, wt.DWORD, ctypes.POINTER(wt.HANDLE)]
    lib.GetCurrentProcess.restype = wt.HANDLE
    lib.CloseHandle.restype = wt.BOOL
    lib.CloseHandle.argtypes = [wt.HANDLE]
    lib.WaitForSingleObject.restype = wt.DWORD
    lib.WaitForSingleObject.argtypes = [wt.HANDLE, wt.DWORD]
    lib.GetExitCodeProcess.restype = wt.BOOL
    lib.GetExitCodeProcess.argtypes = [wt.HANDLE, ctypes.POINTER(wt.DWORD)]
    lib.LocalFree.restype = ctypes.c_void_p
    lib.LocalFree.argtypes = [ctypes.c_void_p]
    lib.OpenProcess.restype = wt.HANDLE
    lib.OpenProcess.argtypes = [wt.DWORD, wt.BOOL, wt.DWORD]
    lib.GetProcessTimes.restype = wt.BOOL
    lib.GetProcessTimes.argtypes = [
        wt.HANDLE,
        ctypes.POINTER(_FILETIME),
        ctypes.POINTER(_FILETIME),
        ctypes.POINTER(_FILETIME),
        ctypes.POINTER(_FILETIME),
    ]
    return lib


def _well_known_sid(sid_type: int) -> bytes | None:
    adv = _advapi()
    if adv is None:
        return None
    size = wt.DWORD(68)
    buf = ctypes.create_string_buffer(size.value)
    if not adv.CreateWellKnownSid(sid_type, None, buf, ctypes.byref(size)):
        logger.debug("CreateWellKnownSid(%s) failed err=%s", sid_type, ctypes.get_last_error())
        return None
    return buf.raw[: size.value]


def _sid_to_string(sid_ptr: int) -> str:
    adv = _advapi()
    k32 = _k32()
    if adv is None or k32 is None or not sid_ptr:
        return ""
    out = wt.LPWSTR()
    if not adv.ConvertSidToStringSidW(ctypes.c_void_p(sid_ptr), ctypes.byref(out)):
        return ""
    try:
        return out.value or ""
    finally:
        k32.LocalFree(ctypes.cast(out, ctypes.c_void_p))


def token_user_sid(handle: Any) -> str:
    adv = _advapi()
    if adv is None or not handle:
        return ""
    try:
        need = wt.DWORD(0)
        adv.GetTokenInformation(handle, TOKEN_USER, None, 0, ctypes.byref(need))
        if need.value == 0:
            return ""
        buf = ctypes.create_string_buffer(need.value)
        if not adv.GetTokenInformation(handle, TOKEN_USER, buf, need.value, ctypes.byref(need)):
            return ""
        sid_ptr = ctypes.cast(buf, ctypes.POINTER(win._SID_AND_ATTRIBUTES)).contents.Sid  # noqa: SLF001
        return _sid_to_string(int(sid_ptr or 0))
    except Exception:  # noqa: BLE001 — 读不到就是"身份未知"，由调用方按不可用处理
        logger.debug("token_user_sid failed", exc_info=True)
        return ""


def token_elevated(handle: Any) -> bool:
    adv = _advapi()
    if adv is None or not handle:
        return False
    try:
        value = wt.DWORD()
        size = wt.DWORD()
        if not adv.GetTokenInformation(
            handle,
            TOKEN_ELEVATION,
            ctypes.byref(value),
            ctypes.sizeof(value),
            ctypes.byref(size),
        ):
            return False
        return bool(value.value)
    except Exception:  # noqa: BLE001
        return False


def is_administrator_identity(user_sid: str, elevated: bool = False) -> bool:
    if elevated:
        return True
    return user_sid.endswith("-500")


def process_identity(pid: int) -> tuple[str, bool]:
    k32 = _k32()
    if k32 is None or pid <= 0:
        return "", False
    handle = k32.OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, False, int(pid))
    if not handle:
        logger.debug("process_identity: OpenProcess(%s) 失败 err=%s", pid, ctypes.get_last_error())
        return "", False
    try:
        token = wt.HANDLE()
        if not k32.OpenProcessToken(handle, win.TOKEN_QUERY, ctypes.byref(token)):
            return "", False
        try:
            return token_user_sid(token), token_elevated(token)
        finally:
            k32.CloseHandle(token)
    finally:
        k32.CloseHandle(handle)


def process_creation_time(pid: int) -> int | None:
    k32 = _k32()
    if k32 is None or pid <= 0:
        return None
    handle = k32.OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, False, int(pid))
    if not handle:
        return None
    try:
        created, exited, kernel, user = _FILETIME(), _FILETIME(), _FILETIME(), _FILETIME()
        if not k32.GetProcessTimes(
            handle,
            ctypes.byref(created),
            ctypes.byref(exited),
            ctypes.byref(kernel),
            ctypes.byref(user),
        ):
            return None
        return created.as_int()
    finally:
        k32.CloseHandle(handle)


def open_process_token(pid: int, access: int | None = None) -> tuple[Any, str]:
    k32 = _k32()
    if k32 is None:
        return None, "kernel32 不可用"
    if pid <= 0:
        return None, "pid 无效"
    wanted = (
        win.TOKEN_QUERY | TOKEN_DUPLICATE | TOKEN_ASSIGN_PRIMARY if access is None else access
    )
    handle = k32.OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, False, int(pid))
    if not handle:
        return None, f"OpenProcess(pid={pid}) 失败 err={ctypes.get_last_error()}"
    try:
        token = wt.HANDLE()
        if not k32.OpenProcessToken(handle, wanted, ctypes.byref(token)):
            return None, f"OpenProcessToken(pid={pid}) 失败 err={ctypes.get_last_error()}"
        return token, ""
    finally:
        k32.CloseHandle(handle)


def current_user_sid() -> str:
    adv = _advapi()
    k32 = _k32()
    if adv is None or k32 is None:
        return ""
    own = wt.HANDLE()
    if not k32.OpenProcessToken(
        k32.GetCurrentProcess(), win.TOKEN_QUERY, ctypes.byref(own)
    ):
        logger.debug("current_user_sid: OpenProcessToken failed err=%s", ctypes.get_last_error())
        return ""
    try:
        return token_user_sid(own)
    finally:
        k32.CloseHandle(own)


def _logon_sid(token: Any) -> tuple[bytes | None, str]:
    adv = _advapi()
    if adv is None:
        return None, ""
    need = wt.DWORD(0)
    adv.GetTokenInformation(token, TOKEN_LOGON_SID, None, 0, ctypes.byref(need))
    if need.value == 0:
        return None, ""
    buf = ctypes.create_string_buffer(need.value)
    if not adv.GetTokenInformation(token, TOKEN_LOGON_SID, buf, need, ctypes.byref(need)):
        return None, ""
    groups = ctypes.cast(buf, ctypes.POINTER(_TOKEN_GROUPS)).contents
    if groups.GroupCount < 1:
        return None, ""
    sid_ptr = groups.Groups[0].Sid
    if not sid_ptr:
        return None, ""
    text = _sid_to_string(int(sid_ptr))
    if not text:
        return None, ""
    head = ctypes.string_at(sid_ptr, 8)
    length = 8 + 4 * head[1]
    return ctypes.string_at(sid_ptr, length), text


def create_restricted_token_from(source: Any | None = None) -> tuple[Any, str] | None:
    adv, k32 = _advapi(), _k32()
    if adv is None or k32 is None or not win.IS_WINDOWS:
        return None

    own: Any = None
    if source is None:
        own = wt.HANDLE()
        if not k32.OpenProcessToken(
            k32.GetCurrentProcess(), win.TOKEN_QUERY | win.TOKEN_DUPLICATE, ctypes.byref(own)
        ):
            logger.debug("OpenProcessToken failed err=%s", ctypes.get_last_error())
            return None
        source = own

    try:
        logon_bytes, logon_text = _logon_sid(source)
        everyone = _well_known_sid(WIN_WORLD_SID)
        synthetic = _well_known_sid(WIN_NULL_SID)
        if not everyone or not synthetic:
            return None
        if not logon_bytes:
            logger.info("win_token: logon SID unavailable, restricted token not created")
            return None

        bufs = [
            ctypes.create_string_buffer(everyone),
            ctypes.create_string_buffer(logon_bytes),
            ctypes.create_string_buffer(synthetic),
        ]
        arr = (win._SID_AND_ATTRIBUTES * len(bufs))()  # noqa: SLF001
        for i, b in enumerate(bufs):
            arr[i].Sid = ctypes.cast(b, ctypes.c_void_p)
            arr[i].Attributes = 0

        new = wt.HANDLE()
        ok = adv.CreateRestrictedToken(
            source,
            WRITE_RESTRICTED | DISABLE_MAX_PRIVILEGE,
            0,
            None,
            0,
            None,
            len(bufs),
            ctypes.cast(arr, ctypes.c_void_p),
            ctypes.byref(new),
        )
        if not ok:
            logger.info("CreateRestrictedToken failed err=%s", ctypes.get_last_error())
            return None
        logger.debug("restricted token created (logon=%s)", logon_text)
        return new, SYNTHETIC_SID
    except Exception:  # noqa: BLE001 — 任何异常都按"机制不可用"
        logger.warning("create_restricted_token unexpected error", exc_info=True)
        return None
    finally:
        if own is not None and own:
            k32.CloseHandle(own)


def create_restricted_token() -> tuple[Any, str] | None:
    return create_restricted_token_from(None)


@dataclass(frozen=True)
class TargetToken:

    token: Any = None
    user_sid: str = ""
    elevated: bool = False
    source: str = "self"
    reason: str = ""
    detail: str = ""


def _self_target(reason: str = "", detail: str = "", token: Any = None) -> TargetToken:
    sid, elevated = ("", False)
    if token:
        sid, elevated = token_user_sid(token), token_elevated(token)
    return TargetToken(
        token=token,
        user_sid=sid,
        elevated=elevated,
        source="self",
        reason=reason,
        detail=detail,
    )


def restricted_token_for_caller(
    pid: int | None, *, expect_creation_time: int | None = None
) -> TargetToken:
    if pid is None or pid <= 0 or int(pid) == os.getpid():
        made = create_restricted_token_from(None)
        if made is None:
            return TargetToken(detail="无法基于本进程令牌创建受限令牌")
        return _self_target(token=made[0])

    handle, detail = open_process_token(int(pid))
    if handle is None:
        logger.warning(
            "无法打开调用方令牌（pid=%s）：%s —— 退回本进程令牌（%s）",
            pid,
            detail,
            TOKEN_TARGET_UNAVAILABLE,
        )
        made = create_restricted_token_from(None)
        return _self_target(TOKEN_TARGET_UNAVAILABLE, detail, made[0] if made else None)

    try:
        if expect_creation_time is not None:
            actual = process_creation_time(int(pid))
            if actual is None or actual != expect_creation_time:
                detail = f"调用方 pid={pid} 的创建时间不匹配（可能已被复用）"
                logger.warning("%s —— 退回本进程令牌（%s）", detail, TOKEN_TARGET_UNAVAILABLE)
                made = create_restricted_token_from(None)
                return _self_target(TOKEN_TARGET_UNAVAILABLE, detail, made[0] if made else None)

        sid, elevated = token_user_sid(handle), token_elevated(handle)
        made = create_restricted_token_from(handle)
        if made is None:
            detail = f"无法基于调用方令牌创建受限令牌（pid={pid}）"
            logger.warning("%s —— 退回本进程令牌（%s）", detail, TOKEN_TARGET_UNAVAILABLE)
            fallback = create_restricted_token_from(None)
            return _self_target(TOKEN_TARGET_UNAVAILABLE, detail, fallback[0] if fallback else None)
        return TargetToken(
            token=made[0],
            user_sid=sid,
            elevated=elevated,
            source="caller",
            reason="",
            detail="",
        )
    finally:
        k32 = _k32()
        if k32 is not None:
            k32.CloseHandle(handle)


def probe() -> bool:
    made = create_restricted_token()
    if made is None:
        return False
    token, _ = made
    _k32().CloseHandle(token)
    return True


def desktop_isolation_ready() -> bool:
    if not win.IS_WINDOWS:
        return False
    from app.isolation import win_launch

    return win_launch.desktop_ready()




def grant_path(path: str, sid: str = SYNTHETIC_SID, *, modify: bool = True) -> tuple[bool, str]:
    if not win.IS_WINDOWS:
        return False, "not windows"
    perm = "(OI)(CI)M" if modify else "(OI)(CI)R"
    try:
        proc = subprocess.run(
            ["icacls", path, "/grant", f"*{sid}:{perm}"],
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=30,
            check=False,
        )
    except (OSError, subprocess.SubprocessError) as exc:
        return False, str(exc)
    if proc.returncode != 0:
        return False, (proc.stderr or proc.stdout or "").strip()
    return True, ""


def revoke_path(path: str, sid: str = SYNTHETIC_SID) -> tuple[bool, str]:
    if not win.IS_WINDOWS:
        return False, "not windows"
    try:
        proc = subprocess.run(
            ["icacls", path, "/remove", f"*{sid}"],
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=30,
            check=False,
        )
    except (OSError, subprocess.SubprocessError) as exc:
        return False, str(exc)
    if proc.returncode != 0:
        msg = (proc.stderr or proc.stdout or "").strip()
        if "0 successfully processed" in msg or "找不到" in msg:
            return True, ""
        return False, msg
    return True, ""


def grant_report(paths: list[str]) -> dict[str, Any]:
    return {
        "synthetic_sid": SYNTHETIC_SID,
        "paths": list(paths),
        "desktop_isolation": desktop_isolation_ready(),
    }


__all__ = [
    "DESKTOP_NAME",
    "LAUNCH_PRIVILEGES",
    "SE_ASSIGN_PRIMARY_TOKEN_NAME",
    "SE_INCREASE_QUOTA_NAME",
    "SE_TCB_NAME",
    "SYNTHETIC_SID",
    "TOKEN_TARGET_UNAVAILABLE",
    "TargetToken",
    "create_restricted_token",
    "create_restricted_token_from",
    "current_user_sid",
    "desktop_isolation_ready",
    "enable_launch_privileges",
    "grant_path",
    "grant_report",
    "is_administrator_identity",
    "open_process_token",
    "privilege_error",
    "probe",
    "process_creation_time",
    "process_identity",
    "restricted_token_for_caller",
    "revoke_path",
    "token_elevated",
    "token_user_sid",
]
