from __future__ import annotations

import asyncio
import ctypes
import ctypes.wintypes as wt
import logging
import os
import shutil
import subprocess
import threading
import time
from dataclasses import dataclass
from typing import Any, TypedDict, cast

from app.isolation import win, win_token

logger = logging.getLogger(__name__)



CREATE_UNICODE_ENVIRONMENT = 0x0000_0400
STARTF_USESTDHANDLES = 0x0000_0100
CREATE_NO_WINDOW = 0x0800_0000
HANDLE_FLAG_INHERIT = 0x0000_0001
INFINITE = 0xFFFF_FFFF
WAIT_OBJECT_0 = 0
STILL_ACTIVE = 259
INVALID_HANDLE_VALUE = ctypes.c_void_p(-1).value

ERROR_ACCESS_DENIED = 5

EXTENDED_STARTUPINFO_PRESENT = 0x0008_0000

PROC_THREAD_ATTRIBUTE_SECURITY_CAPABILITIES = 0x0002_0009

DESKTOP_ALL_ACCESS = 0x000F_01FF
READ_CONTROL = 0x0002_0000
SYNCHRONIZE = 0x0010_0000
PROCESS_TERMINATE = 0x0001


class _SECURITY_ATTRIBUTES(ctypes.Structure):  # noqa: N801 — 沿用 Windows SDK 原名
    _fields_ = [
        ("nLength", wt.DWORD),
        ("lpSecurityDescriptor", ctypes.c_void_p),
        ("bInheritHandle", wt.BOOL),
    ]


class _STARTUPINFOEXW(ctypes.Structure):  # noqa: N801 — 沿用 Windows SDK 原名

    _fields_ = [
        ("StartupInfo", win_token._STARTUPINFOW),  # noqa: SLF001 — 同一套 SDL 定义
        ("lpAttributeList", ctypes.c_void_p),
    ]


class _SECURITY_CAPABILITIES(ctypes.Structure):  # noqa: N801 — 沿用 Windows SDK 原名

    _fields_ = [
        ("AppContainerSid", ctypes.c_void_p),
        ("Capabilities", ctypes.c_void_p),
        ("CapabilityCount", wt.DWORD),
        ("Reserved", wt.DWORD),
    ]


@dataclass(frozen=True)
class LaunchResult:

    exit_code: int | None
    stdout: str
    stderr: str
    spawn_error: str = ""
    token_target: str = ""
    token_user_sid: str = ""
    token_elevated: bool = False
    degrade_reason: str = ""

    @property
    def started(self) -> bool:
        return self.spawn_error == ""


class _LaunchMeta(TypedDict):

    token_target: str
    token_user_sid: str
    token_elevated: bool
    degrade_reason: str


@dataclass
class _Spawned:

    pi: Any
    out_r: Any
    err_r: Any
    stdin_write: Any
    k32: Any


def _k32() -> Any:
    lib = ctypes.WinDLL("kernel32", use_last_error=True)
    lib.CreatePipe.restype = wt.BOOL
    lib.CreatePipe.argtypes = [
        ctypes.POINTER(wt.HANDLE),
        ctypes.POINTER(wt.HANDLE),
        ctypes.POINTER(_SECURITY_ATTRIBUTES),
        wt.DWORD,
    ]
    lib.SetHandleInformation.restype = wt.BOOL
    lib.SetHandleInformation.argtypes = [wt.HANDLE, wt.DWORD, wt.DWORD]
    lib.ReadFile.restype = wt.BOOL
    lib.ReadFile.argtypes = [
        wt.HANDLE,
        ctypes.c_void_p,
        wt.DWORD,
        ctypes.POINTER(wt.DWORD),
        ctypes.c_void_p,
    ]
    lib.WriteFile.restype = wt.BOOL
    lib.WriteFile.argtypes = [
        wt.HANDLE,
        ctypes.c_void_p,
        wt.DWORD,
        ctypes.POINTER(wt.DWORD),
        ctypes.c_void_p,
    ]
    lib.TerminateProcess.restype = wt.BOOL
    lib.TerminateProcess.argtypes = [wt.HANDLE, wt.UINT]
    lib.LocalFree.restype = ctypes.c_void_p
    lib.LocalFree.argtypes = [ctypes.c_void_p]
    lib.InitializeProcThreadAttributeList.restype = wt.BOOL
    lib.InitializeProcThreadAttributeList.argtypes = [
        ctypes.c_void_p,
        wt.DWORD,
        wt.DWORD,
        ctypes.POINTER(ctypes.c_size_t),
    ]
    lib.UpdateProcThreadAttribute.restype = wt.BOOL
    lib.UpdateProcThreadAttribute.argtypes = [
        ctypes.c_void_p,
        wt.DWORD,
        ctypes.c_size_t,
        ctypes.c_void_p,
        ctypes.c_size_t,
        ctypes.c_void_p,
        ctypes.c_void_p,
    ]
    lib.DeleteProcThreadAttributeList.restype = None
    lib.DeleteProcThreadAttributeList.argtypes = [ctypes.c_void_p]
    lib.CreateProcessW.restype = wt.BOOL
    lib.CreateProcessW.argtypes = [
        wt.LPCWSTR,
        wt.LPWSTR,
        ctypes.c_void_p,
        ctypes.c_void_p,
        wt.BOOL,
        wt.DWORD,
        ctypes.c_void_p,
        wt.LPCWSTR,
        ctypes.c_void_p,
        ctypes.c_void_p,
    ]
    lib.GetExitCodeProcess.restype = wt.BOOL
    lib.GetExitCodeProcess.argtypes = [wt.HANDLE, ctypes.POINTER(wt.DWORD)]
    lib.WaitForSingleObject.restype = wt.DWORD
    lib.WaitForSingleObject.argtypes = [wt.HANDLE, wt.DWORD]
    lib.CloseHandle.restype = wt.BOOL
    lib.CloseHandle.argtypes = [wt.HANDLE]
    return lib


def _user32() -> Any:
    lib = ctypes.WinDLL("user32", use_last_error=True)
    lib.CreateDesktopW.restype = wt.HANDLE
    lib.CreateDesktopW.argtypes = [
        wt.LPCWSTR,
        wt.LPCWSTR,
        ctypes.c_void_p,
        wt.DWORD,
        wt.DWORD,
        ctypes.c_void_p,
    ]
    lib.OpenDesktopW.restype = wt.HANDLE
    lib.OpenDesktopW.argtypes = [wt.LPCWSTR, wt.DWORD, wt.BOOL, wt.DWORD]
    lib.CloseDesktop.restype = wt.BOOL
    lib.CloseDesktop.argtypes = [wt.HANDLE]
    return lib


def _advapi() -> Any:
    lib = ctypes.WinDLL("advapi32", use_last_error=True)
    lib.ConvertStringSecurityDescriptorToSecurityDescriptorW.restype = wt.BOOL
    lib.ConvertStringSecurityDescriptorToSecurityDescriptorW.argtypes = [
        wt.LPCWSTR,
        wt.DWORD,
        ctypes.POINTER(ctypes.c_void_p),
        ctypes.POINTER(wt.DWORD),
    ]
    lib.ConvertStringSidToSidW.restype = wt.BOOL
    lib.ConvertStringSidToSidW.argtypes = [wt.LPCWSTR, ctypes.POINTER(ctypes.c_void_p)]
    return lib



_DESKTOP_SDDL_TEMPLATE = "D:(A;;GA;;;{user}){extra}(A;;GA;;;S-1-0-0)(A;;GA;;;SY)(A;;GA;;;BA)"

_desktop_handle: Any = None
_desktop_error: str = ""
_desktop_name: str = win_token.DESKTOP_NAME
_desktop_sids: set[str] = set()


def _desktop_sddl(extra_user_sid: str = "") -> str:
    user = win_token.current_user_sid()
    if not user:
        return ""
    extra = ""
    if extra_user_sid and extra_user_sid != user:
        extra = f"(A;;GA;;;{extra_user_sid})"
    return _DESKTOP_SDDL_TEMPLATE.format(user=user, extra=extra)


def _create_or_open_desktop(name: str, sddl: str) -> tuple[Any, str]:
    k32, adv, u32 = _k32(), _advapi(), _user32()
    sd = ctypes.c_void_p()
    if not adv.ConvertStringSecurityDescriptorToSecurityDescriptorW(
        sddl, 1, ctypes.byref(sd), None
    ):
        return None, f"SDDL 转换失败 err={ctypes.get_last_error()}"

    sa = _SECURITY_ATTRIBUTES(
        nLength=ctypes.sizeof(_SECURITY_ATTRIBUTES),
        lpSecurityDescriptor=sd,
        bInheritHandle=False,
    )
    try:
        handle = u32.CreateDesktopW(name, None, None, 0, DESKTOP_ALL_ACCESS, ctypes.byref(sa))
        err = ctypes.get_last_error()
    finally:
        k32.LocalFree(sd)

    if handle:
        return handle, ""

    create_err = err
    ctypes.set_last_error(0)
    handle = u32.OpenDesktopW(name, 0, False, DESKTOP_ALL_ACCESS)
    open_err = ctypes.get_last_error()
    if handle:
        logger.info("复用已存在的独立桌面: %s", name)
        return handle, ""
    return None, (
        f"桌面 {name} 既无法创建（err={create_err}）也无法打开（err={open_err}）；"
        "多半是旧进程残留了同名桌面且 DACL 不含当前用户，重启该进程后再试"
    )


def ensure_desktop(extra_user_sid: str = "") -> tuple[bool, str]:
    global _desktop_handle, _desktop_error, _desktop_name
    if not win.IS_WINDOWS:
        return False, "not windows"
    if _desktop_handle:
        if extra_user_sid and extra_user_sid not in _desktop_sids:
            logger.warning(
                "独立桌面 %s 的 DACL 不含 SID %s（桌面先于该身份创建），"
                "以该身份运行的子进程可能无法打开桌面",
                _desktop_name,
                extra_user_sid,
            )
        return True, ""
    if _desktop_error:
        return False, _desktop_error

    sddl = _desktop_sddl(extra_user_sid)
    if not sddl:
        _desktop_error = "无法取得当前用户 SID，拒绝创建权限不明的桌面"
        logger.warning("ensure_desktop: %s", _desktop_error)
        return False, _desktop_error

    base = win_token.DESKTOP_NAME
    candidates = [base, f"{base}-{os.getpid()}"]
    errors: list[str] = []
    first_error = ""
    for name in candidates:
        handle, err = _create_or_open_desktop(name, sddl)
        if handle:
            _desktop_handle = handle
            _desktop_name = name
            if extra_user_sid:
                _desktop_sids.add(extra_user_sid)
            if first_error:
                logger.warning(
                    "独立桌面 %s 不可用（%s），改用 %s", base, first_error, name
                )
            logger.info("独立桌面已就绪: %s", name)
            return True, ""
        errors.append(err)
        if not first_error:
            first_error = err

    _desktop_error = "；".join(errors)
    logger.warning("ensure_desktop: %s", _desktop_error)
    return False, _desktop_error


def desktop_name() -> str:
    return _desktop_name


def desktop_ready() -> bool:
    return ensure_desktop()[0]



def build_env_block(env: dict[str, str]) -> bytes:
    seen: dict[str, str] = {}
    for key, value in env.items():
        seen[key.upper()] = f"{key}={value}"
    body = "\0".join(seen[k] for k in sorted(seen))
    return (body + "\0\0").encode("utf-16-le")



def launch_restricted(
    argv: list[str],
    *,
    cwd: str,
    env: dict[str, str],
    timeout: float = 60.0,
    max_output: int = 1_000_000,
    target_pid: int | None = None,
    expect_creation_time: int | None = None,
) -> LaunchResult:
    if is_admin():
        return _launch_restricted_local(
            argv,
            cwd=cwd,
            env=env,
            timeout=timeout,
            max_output=max_output,
            target_pid=target_pid,
            expect_creation_time=expect_creation_time,
        )

    helper_result = _via_helper(argv, cwd=cwd, env=env, timeout=timeout, max_output=max_output)
    if helper_result is not None:
        return helper_result

    return _launch_restricted_local(
        argv,
        cwd=cwd,
        env=env,
        timeout=timeout,
        max_output=max_output,
        target_pid=target_pid,
        expect_creation_time=expect_creation_time,
    )


def _via_helper(
    argv: list[str],
    *,
    cwd: str,
    env: dict[str, str],
    timeout: float,
    max_output: int,
) -> LaunchResult | None:
    ok, reason = helper_available()
    if not ok:
        logger.debug("restricted 不走 helper: %s", reason)
        return None
    client = _helper_client()
    if client is None:
        return None
    result = client.helper_exec(
        argv, cwd=cwd, env=env, timeout=timeout, max_output=max_output
    )
    return cast(LaunchResult | None, result)


def helper_available() -> tuple[bool, str]:
    client = _helper_client()
    if client is None:
        return False, "helper 客户端不可用"
    try:
        return cast(tuple[bool, str], client.available())
    except Exception as exc:  # noqa: BLE001 — 探测异常按"不可用"（fail-closed）
        return False, f"helper 探测异常: {type(exc).__name__}: {exc}"


def _helper_client() -> Any:
    try:
        from app.isolation import elevated_client

        return elevated_client
    except Exception as exc:  # noqa: BLE001
        logger.debug("helper 客户端导入失败: %s", exc)
        return None


def helper_start(parent_pid: int | None = None) -> tuple[bool, str, bool]:
    client = _helper_client()
    if client is None:
        return False, "helper 客户端不可用", False

    ok, reason, cancelled = client.spawn_elevated(parent_pid)
    if not ok:
        return False, reason, cancelled

    ready, wait_reason = client.wait_ready()
    if not ready:
        return (
            False,
            f"提权助手已启动但未就绪（{wait_reason or '未知原因'}）。"
            "请在 UAC 窗口里用**当前登录账户**允许一次；若窗口里输入的是其他管理员账户，"
            "助手会以该账户身份运行，可能读不到本机的共享密钥与端口文件。"
            "另外请检查安全软件是否拦截了提权进程。",
            False,
        )

    reset_probe()
    return True, "", False


def helper_stop() -> tuple[bool, str]:
    client = _helper_client()
    if client is None:
        return False, "helper 客户端不可用"
    ok, reason = client.stop()
    reset_probe()
    return ok, reason


def helper_status() -> dict[str, Any]:
    ok, reason = helper_available()
    return {
        "available": ok,
        "detail": "" if ok else (reason or "提权助手不可用"),
        "engine_elevated": is_admin(),
        "supported": bool(win.IS_WINDOWS),
    }


def _restricted_token_for(
    target_pid: int | None, expect_creation_time: int | None
) -> tuple[win_token.TargetToken, str]:
    target = win_token.restricted_token_for_caller(
        target_pid, expect_creation_time=expect_creation_time
    )
    if target.token is None:
        return target, f"受限令牌无法创建（{target.detail or '未知原因'}）"
    if target.reason:
        logger.warning(
            "受限进程未能降到调用方身份（pid=%s）：%s —— %s；"
            "限制性 SID 仍生效，但用户身份是本进程（%s）",
            target_pid,
            target.reason,
            target.detail or "原因未给出",
            target.user_sid or "未知",
        )
    return target, ""


def _ensure_launch_privileges() -> str:
    ok, reason = win_token.enable_launch_privileges()
    return "" if ok else reason


def _spawn_error_with_hint(err: int) -> str:
    if err == ERROR_ACCESS_DENIED:
        return (
            "CreateProcessAsUserW 失败 err=5（拒绝访问）—— 通常是当前进程令牌未**启用** "
            "SeAssignPrimaryTokenPrivilege / SeIncreaseQuotaPrivilege（持有 ≠ 启用），"
            "或被安全软件拦截了提权建进程"
        )
    return f"CreateProcessAsUserW 失败 err={err}"


def _launch_restricted_local(
    argv: list[str],
    *,
    cwd: str,
    env: dict[str, str],
    timeout: float,
    max_output: int,
    target_pid: int | None = None,
    expect_creation_time: int | None = None,
) -> LaunchResult:
    if not win.IS_WINDOWS:
        return LaunchResult(None, "", "", "not windows")
    if not argv:
        return LaunchResult(None, "", "", "empty argv")

    target, terr = _restricted_token_for(target_pid, expect_creation_time)
    if target.token is None:
        return LaunchResult(None, "", "", terr, degrade_reason=target.reason)
    token = target.token
    meta: _LaunchMeta = {
        "token_target": target.source,
        "token_user_sid": target.user_sid,
        "token_elevated": target.elevated,
        "degrade_reason": target.reason,
    }

    desktop_extra = target.user_sid if target.source == "caller" else ""
    ok, derr = ensure_desktop(desktop_extra)
    if not ok:
        win_token._k32().CloseHandle(token)  # noqa: SLF001
        return LaunchResult(None, "", "", f"独立桌面不可用: {derr}", **meta)

    priv_err = _ensure_launch_privileges()
    if priv_err:
        win_token._k32().CloseHandle(token)  # noqa: SLF001
        return LaunchResult(None, "", "", priv_err, **meta)

    k32, adv = _k32(), _advapi()
    sa = _SECURITY_ATTRIBUTES(
        nLength=ctypes.sizeof(_SECURITY_ATTRIBUTES),
        lpSecurityDescriptor=None,
        bInheritHandle=True,
    )
    out_r, out_w = wt.HANDLE(), wt.HANDLE()
    err_r, err_w = wt.HANDLE(), wt.HANDLE()
    pi = win_token._PROCESS_INFORMATION()  # noqa: SLF001
    env_block = build_env_block(env)
    env_buf = ctypes.create_string_buffer(env_block, len(env_block))
    cmdline = ctypes.create_unicode_buffer(subprocess.list2cmdline(argv))

    try:
        if not k32.CreatePipe(ctypes.byref(out_r), ctypes.byref(out_w), ctypes.byref(sa), 0):
            return LaunchResult(None, "", "", f"CreatePipe(stdout) 失败 err={ctypes.get_last_error()}")
        if not k32.CreatePipe(ctypes.byref(err_r), ctypes.byref(err_w), ctypes.byref(sa), 0):
            return LaunchResult(None, "", "", f"CreatePipe(stderr) 失败 err={ctypes.get_last_error()}")
        k32.SetHandleInformation(out_r, HANDLE_FLAG_INHERIT, 0)
        k32.SetHandleInformation(err_r, HANDLE_FLAG_INHERIT, 0)

        si = win_token._STARTUPINFOW()  # noqa: SLF001
        si.cb = ctypes.sizeof(win_token._STARTUPINFOW)  # noqa: SLF001
        si.dwFlags = STARTF_USESTDHANDLES
        si.hStdInput = wt.HANDLE()
        si.hStdOutput = out_w
        si.hStdError = err_w
        si.lpDesktop = f"WinSta0\\{_desktop_name}"

        started = adv.CreateProcessAsUserW(
            token,
            None,
            ctypes.cast(cmdline, wt.LPWSTR),
            ctypes.byref(sa),
            None,
            True,
            CREATE_UNICODE_ENVIRONMENT | CREATE_NO_WINDOW,
            ctypes.cast(env_buf, ctypes.c_void_p),
            cwd,
            ctypes.byref(si),
            ctypes.byref(pi),
        )
        if not started:
            return LaunchResult(
                None,
                "",
                "",
                _spawn_error_with_hint(ctypes.get_last_error()),
                **meta,
            )

        child_sid, child_elevated = win_token.process_identity(int(pi.dwProcessId))
        if child_sid:
            meta["token_user_sid"] = child_sid
            meta["token_elevated"] = child_elevated
        if win_token.is_administrator_identity(meta["token_user_sid"], meta["token_elevated"]):
            logger.warning(
                "受限进程以管理员身份运行（pid=%s sid=%s elevated=%s target=%s）："
                "限制性 SID 只约束写访问，读权限与用户身份仍是管理员",
                int(pi.dwProcessId),
                meta["token_user_sid"],
                meta["token_elevated"],
                meta["token_target"],
            )

        k32.CloseHandle(out_w)
        out_w = wt.HANDLE()
        k32.CloseHandle(err_w)
        err_w = wt.HANDLE()

        stdout, stderr = _drain_both(out_r, err_r, max_output)

        wait_ms = INFINITE if timeout <= 0 else int(timeout * 1000)
        waited = k32.WaitForSingleObject(pi.hProcess, wait_ms)
        if waited != WAIT_OBJECT_0:
            k32.TerminateProcess(pi.hProcess, 124)
            k32.WaitForSingleObject(pi.hProcess, 5000)
            return LaunchResult(124, stdout, stderr, **meta)

        code = wt.DWORD()
        k32.GetExitCodeProcess(pi.hProcess, ctypes.byref(code))
        return LaunchResult(int(code.value), stdout, stderr, **meta)
    except Exception as exc:  # noqa: BLE001 — 任何异常都按"起不来"处理
        logger.warning("launch_restricted 异常", exc_info=True)
        return LaunchResult(None, "", "", f"launch_restricted 异常: {exc}", **meta)
    finally:
        for handle in (out_w, err_w, out_r, err_r, pi.hProcess, pi.hThread, token):
            if handle:
                try:
                    k32.CloseHandle(handle)
                except Exception:  # noqa: BLE001
                    pass



_APPCONTAINER_SYSTEM_ENV = (
    "SYSTEMDRIVE",
    "WINDIR",
    "SYSTEMROOT",
    "ALLUSERSPROFILE",
    "PUBLIC",
    "COMPUTERNAME",
    "USERNAME",
    "OS",
    "NUMBER_OF_PROCESSORS",
)

_APPCONTAINER_USER_ENV = ("USERPROFILE", "APPDATA", "LOCALAPPDATA", "HOME")


def appcontainer_env(env: dict[str, str], *, cwd: str) -> dict[str, str]:
    merged = dict(env)
    for key in _APPCONTAINER_SYSTEM_ENV:
        if not merged.get(key):
            host_value = os.environ.get(key)
            if host_value:
                merged[key] = host_value
    for key in _APPCONTAINER_USER_ENV:
        merged[key] = cwd
    merged["TEMP"] = cwd
    merged["TMP"] = cwd
    return merged


def _make_attribute_list(sid_string: str) -> tuple[Any, Any, str]:
    k32, adv = _k32(), _advapi()
    psid = ctypes.c_void_p()
    if not adv.ConvertStringSidToSidW(sid_string, ctypes.byref(psid)):
        return None, None, f"ConvertStringSidToSidW 失败 err={ctypes.get_last_error()}"

    caps = _SECURITY_CAPABILITIES(
        AppContainerSid=ctypes.cast(psid, ctypes.c_void_p),
        Capabilities=None,
        CapabilityCount=0,
        Reserved=0,
    )

    size = ctypes.c_size_t(0)
    k32.InitializeProcThreadAttributeList(None, 1, 0, ctypes.byref(size))
    if size.value == 0:
        k32.LocalFree(psid)
        return None, None, "InitializeProcThreadAttributeList 未给出缓冲区大小"
    buf = ctypes.create_string_buffer(size.value)
    alist = ctypes.cast(buf, ctypes.c_void_p)
    if not k32.InitializeProcThreadAttributeList(alist, 1, 0, ctypes.byref(size)):
        k32.LocalFree(psid)
        return None, None, f"InitializeProcThreadAttributeList 失败 err={ctypes.get_last_error()}"
    if not k32.UpdateProcThreadAttribute(
        alist,
        0,
        PROC_THREAD_ATTRIBUTE_SECURITY_CAPABILITIES,
        ctypes.byref(caps),
        ctypes.sizeof(caps),
        None,
        None,
    ):
        err = ctypes.get_last_error()
        k32.DeleteProcThreadAttributeList(alist)
        k32.LocalFree(psid)
        return None, None, f"UpdateProcThreadAttribute 失败 err={err}"
    buf._caps = caps  # type: ignore[attr-defined]
    buf._psid = psid  # type: ignore[attr-defined]
    return alist, psid, ""


def _spawn_appcontainer(
    argv: list[str],
    *,
    cwd: str,
    env: dict[str, str],
    with_stdin: bool,
) -> tuple[_Spawned | None, str]:
    if not win.IS_WINDOWS:
        return None, "not windows"
    if not argv:
        return None, "empty argv"

    ok, sid, err = win.ensure_appcontainer(win.appcontainer_name("default"))
    if not ok:
        return None, f"AppContainer profile 创建失败: {err}"
    granted, gerr = win.grant_appcontainer_path(sid, cwd)
    if not granted:
        return None, f"工作区授权给包 SID 失败: {gerr}"

    alist, psid, aerr = _make_attribute_list(sid)
    if alist is None:
        return None, aerr

    k32 = _k32()
    sa = _SECURITY_ATTRIBUTES(
        nLength=ctypes.sizeof(_SECURITY_ATTRIBUTES),
        lpSecurityDescriptor=None,
        bInheritHandle=True,
    )
    out_r, out_w = wt.HANDLE(), wt.HANDLE()
    err_r, err_w = wt.HANDLE(), wt.HANDLE()
    in_r, in_w = wt.HANDLE(), wt.HANDLE()
    pi = win_token._PROCESS_INFORMATION()  # noqa: SLF001
    env_block = build_env_block(env)
    env_buf = ctypes.create_string_buffer(env_block, len(env_block))
    cmdline = ctypes.create_unicode_buffer(subprocess.list2cmdline(argv))

    try:
        for label, pair in (("stdout", (out_r, out_w)), ("stderr", (err_r, err_w))):
            if not k32.CreatePipe(
                ctypes.byref(pair[0]), ctypes.byref(pair[1]), ctypes.byref(sa), 0
            ):
                return None, f"CreatePipe({label}) 失败 err={ctypes.get_last_error()}"
        if with_stdin and not k32.CreatePipe(
            ctypes.byref(in_r), ctypes.byref(in_w), ctypes.byref(sa), 0
        ):
            return None, f"CreatePipe(stdin) 失败 err={ctypes.get_last_error()}"
        for handle in (out_r, err_r, in_w):
            if handle:
                k32.SetHandleInformation(handle, HANDLE_FLAG_INHERIT, 0)

        si = _STARTUPINFOEXW()
        si.StartupInfo.cb = ctypes.sizeof(_STARTUPINFOEXW)
        si.StartupInfo.dwFlags = STARTF_USESTDHANDLES
        si.StartupInfo.hStdInput = in_r if with_stdin else wt.HANDLE()
        si.StartupInfo.hStdOutput = out_w
        si.StartupInfo.hStdError = err_w
        si.lpAttributeList = alist

        started = k32.CreateProcessW(
            None,
            ctypes.cast(cmdline, wt.LPWSTR),
            ctypes.byref(sa),
            None,
            True,
            EXTENDED_STARTUPINFO_PRESENT | CREATE_UNICODE_ENVIRONMENT | CREATE_NO_WINDOW,
            ctypes.cast(env_buf, ctypes.c_void_p),
            cwd,
            ctypes.byref(si),
            ctypes.byref(pi),
        )
        if not started:
            return None, f"CreateProcessW(AppContainer) 失败 err={ctypes.get_last_error()}"
    except Exception as exc:  # noqa: BLE001 — 任何异常都按"起不来"处理
        logger.warning("_spawn_appcontainer 异常", exc_info=True)
        return None, f"_spawn_appcontainer 异常: {exc}"
    finally:
        k32.DeleteProcThreadAttributeList(alist)
        if psid:
            k32.LocalFree(psid)
        for handle in (out_w, err_w, in_r):
            if handle:
                try:
                    k32.CloseHandle(handle)
                except Exception:  # noqa: BLE001
                    pass

    return (
        _Spawned(
            pi=pi,
            out_r=out_r,
            err_r=err_r,
            stdin_write=in_w if with_stdin else None,
            k32=k32,
        ),
        "",
    )


def launch_appcontainer(
    argv: list[str],
    *,
    cwd: str,
    env: dict[str, str],
    timeout: float = 60.0,
    max_output: int = 1_000_000,
) -> LaunchResult:
    spawned, serr = _spawn_appcontainer(
        argv, cwd=cwd, env=appcontainer_env(env, cwd=cwd), with_stdin=False
    )
    if spawned is None:
        return LaunchResult(None, "", "", serr)

    k32, pi = spawned.k32, spawned.pi
    try:
        stdout = _drain(spawned.out_r, max_output)
        stderr = _drain(spawned.err_r, max_output)
        wait_ms = INFINITE if timeout <= 0 else int(timeout * 1000)
        if k32.WaitForSingleObject(pi.hProcess, wait_ms) != WAIT_OBJECT_0:
            k32.TerminateProcess(pi.hProcess, 124)
            k32.WaitForSingleObject(pi.hProcess, 5000)
            return LaunchResult(124, stdout, stderr)
        code = wt.DWORD()
        k32.GetExitCodeProcess(pi.hProcess, ctypes.byref(code))
        return LaunchResult(int(code.value), stdout, stderr)
    finally:
        for handle in (spawned.out_r, spawned.err_r, pi.hProcess, pi.hThread):
            if handle:
                try:
                    k32.CloseHandle(handle)
                except Exception:  # noqa: BLE001
                    pass


def open_appcontainer_session(
    argv: list[str],
    *,
    cwd: str,
    env: dict[str, str],
) -> tuple[RestrictedSession | None, str]:
    spawned, serr = _spawn_appcontainer(
        argv, cwd=cwd, env=appcontainer_env(env, cwd=cwd), with_stdin=True
    )
    if spawned is None:
        return None, serr

    session = RestrictedSession(
        pid=int(spawned.pi.dwProcessId),
        hprocess=spawned.pi.hProcess,
        hthread=spawned.pi.hThread,
        stdin_write=spawned.stdin_write,
        k32=spawned.k32,
    )
    for handle, sink in (
        (spawned.out_r, session._out_chunks),  # noqa: SLF001
        (spawned.err_r, session._err_chunks),  # noqa: SLF001
    ):
        threading.Thread(
            target=session._pump,  # noqa: SLF001
            args=(handle, sink),
            daemon=True,
            name=f"appcontainer-pump-{session.pid}",
        ).start()
    logger.info("AppContainer 常驻进程已启动: pid=%s", session.pid)
    return session, ""


def appcontainer_smoke_test() -> tuple[bool, str]:
    comspec = os.environ.get("COMSPEC") or shutil.which("cmd.exe") or r"C:\Windows\System32\cmd.exe"
    workdir = os.path.join(
        os.environ.get("TEMP", r"C:\Windows\Temp"), "chiron-appcontainer-probe"
    )
    try:
        os.makedirs(workdir, exist_ok=True)
    except OSError as exc:
        return False, f"无法创建探测目录: {exc}"

    result = launch_appcontainer(
        [comspec, "/d", "/c", "echo ok&&echo bad 1>&2"],
        cwd=workdir,
        env={"SystemRoot": os.environ.get("SystemRoot", r"C:\Windows")},
        timeout=20,
    )
    if not result.started:
        return False, result.spawn_error
    if result.exit_code != 0:
        return False, f"exit={result.exit_code} stderr={result.stderr.strip()[:200]}"
    if "ok" not in result.stdout:
        return False, f"stdout 未收到预期输出: {result.stdout!r}"
    return True, ""


_appcontainer_ok: bool | None = None
_appcontainer_error = ""


def appcontainer_exec_ready() -> bool:
    global _appcontainer_ok, _appcontainer_error
    if _appcontainer_ok is None:
        ok, err = appcontainer_smoke_test()
        _appcontainer_ok = ok
        _appcontainer_error = err
        if not ok:
            logger.warning("appcontainer 执行层冒烟测试失败: %s", err)
    return bool(_appcontainer_ok)


def appcontainer_exec_error() -> str:
    return _appcontainer_error


def _drain_both(out_handle: Any, err_handle: Any, max_output: int) -> tuple[str, str]:
    import threading

    results: dict[str, str] = {}
    errors: dict[str, BaseException] = {}

    def _read(name: str, handle: Any) -> None:
        try:
            results[name] = _drain(handle, max_output)
        except BaseException as exc:  # noqa: BLE001 - 线程里不能让异常消失
            errors[name] = exc

    threads = [
        threading.Thread(target=_read, args=("stdout", out_handle), daemon=True),
        threading.Thread(target=_read, args=("stderr", err_handle), daemon=True),
    ]
    for t in threads:
        t.start()
    for t in threads:
        t.join()

    if errors:
        first = next(iter(errors.values()))
        raise first
    return results.get("stdout", ""), results.get("stderr", "")


def _drain(handle: Any, max_output: int) -> str:
    chunks: list[bytes] = []
    total = 0
    buf = ctypes.create_string_buffer(65536)
    read = wt.DWORD()
    while total < max_output:
        if not _k32().ReadFile(
            handle, buf, len(buf), ctypes.byref(read), None
        ):
            break
        if read.value == 0:
            break
        chunks.append(buf.raw[: read.value])
        total += read.value
    return b"".join(chunks).decode("utf-8", errors="replace")




class RestrictedStdin:

    def __init__(self, session: RestrictedSession) -> None:
        self._session = session

    def write(self, data: bytes | str) -> None:
        payload = data.encode("utf-8") if isinstance(data, str) else data
        written = self._session.write(payload)
        if written <= 0:
            raise BrokenPipeError("受限进程 stdin 已关闭")

    async def drain(self) -> None:
        return None

    def flush(self) -> None:
        return None


class RestrictedSession:

    def __init__(
        self,
        *,
        pid: int,
        hprocess: Any,
        hthread: Any,
        stdin_write: Any,
        k32: Any,
    ) -> None:
        self.pid = pid
        self._hprocess = hprocess
        self._hthread = hthread
        self._stdin_write = stdin_write
        self._k32 = k32
        self._exit_code: int | None = None
        self._closed = False
        self._lock = threading.Lock()
        self._out_chunks: list[bytes] = []
        self._err_chunks: list[bytes] = []
        self.stdin = RestrictedStdin(self)

    def _pump(self, handle: Any, sink: list[bytes]) -> None:
        buf = ctypes.create_string_buffer(65536)
        read = wt.DWORD()
        kept = 0
        while True:
            ok = self._k32.ReadFile(handle, buf, len(buf), ctypes.byref(read), None)
            if not ok or read.value == 0:
                break
            chunk = buf.raw[: read.value]
            with self._lock:
                if kept < _PERSISTENT_OUTPUT_CAP:
                    sink.append(chunk)
                    kept += len(chunk)
        try:
            self._k32.CloseHandle(handle)
        except Exception:  # noqa: BLE001
            pass

    def take_stream(self, which: str) -> str:
        with self._lock:
            sink = self._out_chunks if which == "out" else self._err_chunks
            data = b"".join(sink)
            sink.clear()
        return data.decode("utf-8", errors="replace")

    def take_output(self) -> tuple[str, str]:
        with self._lock:
            out = b"".join(self._out_chunks)
            err = b"".join(self._err_chunks)
            self._out_chunks.clear()
            self._err_chunks.clear()
        return out.decode("utf-8", errors="replace"), err.decode("utf-8", errors="replace")

    def write(self, data: bytes) -> int:
        if self._closed or not self._stdin_write:
            return 0
        written = wt.DWORD()
        ok = self._k32.WriteFile(
            self._stdin_write,
            data,
            len(data),
            ctypes.byref(written),
            None,
        )
        if not ok:
            return 0
        return int(written.value)

    def poll(self) -> int | None:
        if self._exit_code is not None:
            return self._exit_code
        if self._k32.WaitForSingleObject(self._hprocess, 0) != WAIT_OBJECT_0:
            return None
        code = wt.DWORD()
        if self._k32.GetExitCodeProcess(self._hprocess, ctypes.byref(code)):
            self._exit_code = int(code.value)
        else:
            self._exit_code = -1
        return self._exit_code

    @property
    def returncode(self) -> int | None:
        return self.poll()

    def terminate(self, code: int = 1) -> None:
        if self.poll() is None:
            try:
                self._k32.TerminateProcess(self._hprocess, code)
            except Exception:  # noqa: BLE001
                pass
        self._exit_code = code if self._exit_code is None else self._exit_code

    def kill(self) -> None:
        self.terminate(1)

    async def wait(self, timeout: float = 5.0) -> int:
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            code = self.poll()
            if code is not None:
                return code
            await asyncio.sleep(0.02)
        self.terminate(124)
        return self._exit_code if self._exit_code is not None else 124

    def wait_sync(self, timeout: float | None = None) -> int:
        deadline = None if timeout is None else time.monotonic() + timeout
        while True:
            code = self.poll()
            if code is not None:
                return code
            if deadline is not None and time.monotonic() >= deadline:
                self.terminate(124)
                return self._exit_code if self._exit_code is not None else 124
            time.sleep(0.02)

    def close(self) -> None:
        if self._closed:
            return
        self._closed = True
        for handle in (self._stdin_write, self._hprocess, self._hthread):
            if handle:
                try:
                    self._k32.CloseHandle(handle)
                except Exception:  # noqa: BLE001
                    pass
        self._stdin_write = wt.HANDLE()
        self._hprocess = wt.HANDLE()
        self._hthread = wt.HANDLE()


_PERSISTENT_OUTPUT_CAP = 4 * 1024 * 1024


def open_restricted_session(
    argv: list[str],
    *,
    cwd: str,
    env: dict[str, str],
) -> tuple[RestrictedSession | None, str]:
    if not win.IS_WINDOWS:
        return None, "not windows"
    if not argv:
        return None, "empty argv"

    if not is_admin():
        helper_ok, _helper_reason = helper_available()
        if helper_ok:
            return None, (
                "常驻受限会话需要在引擎进程内直接建进程（CreateProcessAsUserW 需要 "
                "SeIncreaseQuotaPrivilege），而提权 helper 只提供一次性执行；"
                "引擎当前未提权"
            )

    made = win_token.create_restricted_token()
    if made is None:
        return None, "受限令牌无法创建"
    token, _sid = made

    ok, derr = ensure_desktop()
    if not ok:
        win_token._k32().CloseHandle(token)  # noqa: SLF001
        return None, f"独立桌面不可用: {derr}"

    priv_err = _ensure_launch_privileges()
    if priv_err:
        win_token._k32().CloseHandle(token)  # noqa: SLF001
        return None, priv_err

    k32, adv = _k32(), _advapi()
    sa = _SECURITY_ATTRIBUTES(
        nLength=ctypes.sizeof(_SECURITY_ATTRIBUTES),
        lpSecurityDescriptor=None,
        bInheritHandle=True,
    )
    in_r, in_w = wt.HANDLE(), wt.HANDLE()
    out_r, out_w = wt.HANDLE(), wt.HANDLE()
    err_r, err_w = wt.HANDLE(), wt.HANDLE()
    pi = win_token._PROCESS_INFORMATION()  # noqa: SLF001
    env_block = build_env_block(env)
    env_buf = ctypes.create_string_buffer(env_block, len(env_block))
    cmdline = ctypes.create_unicode_buffer(subprocess.list2cmdline(argv))

    try:
        for name, pair in (("stdin", (in_r, in_w)), ("stdout", (out_r, out_w)), ("stderr", (err_r, err_w))):
            if not k32.CreatePipe(
                ctypes.byref(pair[0]), ctypes.byref(pair[1]), ctypes.byref(sa), 0
            ):
                return None, f"CreatePipe({name}) 失败 err={ctypes.get_last_error()}"
        for h in (in_w, out_r, err_r):
            k32.SetHandleInformation(h, HANDLE_FLAG_INHERIT, 0)

        si = win_token._STARTUPINFOW()  # noqa: SLF001
        si.cb = ctypes.sizeof(win_token._STARTUPINFOW)  # noqa: SLF001
        si.dwFlags = STARTF_USESTDHANDLES
        si.hStdInput = in_r
        si.hStdOutput = out_w
        si.hStdError = err_w
        si.lpDesktop = f"WinSta0\\{_desktop_name}"

        started = adv.CreateProcessAsUserW(
            token,
            None,
            ctypes.cast(cmdline, wt.LPWSTR),
            ctypes.byref(sa),
            None,
            True,
            CREATE_UNICODE_ENVIRONMENT | CREATE_NO_WINDOW,
            ctypes.cast(env_buf, ctypes.c_void_p),
            cwd,
            ctypes.byref(si),
            ctypes.byref(pi),
        )
        if not started:
            return None, _spawn_error_with_hint(ctypes.get_last_error())
    except Exception as exc:  # noqa: BLE001 — 任何异常都按"起不来"处理
        logger.warning("open_restricted_session 异常", exc_info=True)
        return None, f"open_restricted_session 异常: {exc}"
    finally:
        try:
            k32.CloseHandle(token)
        except Exception:  # noqa: BLE001
            pass
        for h in (in_r, out_w, err_w):
            if h:
                try:
                    k32.CloseHandle(h)
                except Exception:  # noqa: BLE001
                    pass

    session = RestrictedSession(
        pid=int(pi.dwProcessId),
        hprocess=pi.hProcess,
        hthread=pi.hThread,
        stdin_write=in_w,
        k32=k32,
    )
    for handle, sink in ((out_r, session._out_chunks), (err_r, session._err_chunks)):  # noqa: SLF001
        threading.Thread(
            target=session._pump,  # noqa: SLF001
            args=(handle, sink),
            daemon=True,
            name=f"restricted-pump-{session.pid}",
        ).start()

    logger.info("受限常驻进程已启动: pid=%s", session.pid)
    return session, ""




def smoke_test() -> tuple[bool, str]:
    comspec = os.environ.get("COMSPEC", r"C:\Windows\System32\cmd.exe")
    result = launch_restricted(
        [comspec, "/d", "/c", "echo ok&&echo bad 1>&2"],
        cwd=r"C:\Windows",
        env={"PATH": r"C:\Windows\System32", "SystemRoot": r"C:\Windows"},
        timeout=20,
    )
    if not result.started:
        return False, result.spawn_error
    if result.exit_code != 0:
        return False, f"exit={result.exit_code} stderr={result.stderr.strip()[:200]}"
    if "ok" not in result.stdout:
        return False, f"stdout 未收到预期输出: {result.stdout!r}"
    return True, ""


_smoke_ok: bool | None = None
_smoke_error = ""

_TOKEN_ELEVATION = 20


def is_admin() -> bool:
    if not win.IS_WINDOWS:
        return False
    try:
        k32 = win_token._k32()  # noqa: SLF001 — 已配置 OpenProcessToken 的 argtypes
        adv = win_token._advapi()  # noqa: SLF001
        token = wt.HANDLE()
        if not k32.OpenProcessToken(
            k32.GetCurrentProcess(), 0x0008, ctypes.byref(token)
        ):
            return False
        try:
            elevated = wt.DWORD()
            size = wt.DWORD()
            if not adv.GetTokenInformation(
                token,
                _TOKEN_ELEVATION,
                ctypes.byref(elevated),
                ctypes.sizeof(elevated),
                ctypes.byref(size),
            ):
                return False
            return bool(elevated.value)
        finally:
            k32.CloseHandle(token)
    except Exception:  # noqa: BLE001 — 判定失败按"未提权"处理（fail-closed）
        return False

def exec_ready() -> bool:
    global _smoke_ok, _smoke_error
    if _smoke_ok is None:
        ok, err = smoke_test()
        _smoke_ok = ok
        _smoke_error = err
        if not ok:
            logger.warning("restricted 执行层冒烟测试失败: %s", err)
    return bool(_smoke_ok)


def exec_error() -> str:
    return _smoke_error


def reset_probe() -> None:
    global _smoke_ok, _smoke_error, _desktop_handle, _desktop_error, _desktop_name
    global _appcontainer_ok, _appcontainer_error, _desktop_sids
    _smoke_ok = None
    _smoke_error = ""
    _desktop_handle = None
    _desktop_error = ""
    _desktop_name = win_token.DESKTOP_NAME
    _desktop_sids = set()
    _appcontainer_ok = None
    _appcontainer_error = ""
    client = _helper_client()
    if client is not None:
        try:
            client.reset_probe()
        except Exception as exc:  # noqa: BLE001 — 复位失败不应让整个探测失效
            logger.debug("reset helper probe failed: %s", exc)


__all__ = [
    "LaunchResult",
    "RestrictedSession",
    "appcontainer_env",
    "appcontainer_exec_error",
    "appcontainer_exec_ready",
    "appcontainer_smoke_test",
    "build_env_block",
    "desktop_name",
    "desktop_ready",
    "ensure_desktop",
    "exec_error",
    "exec_ready",
    "helper_available",
    "helper_start",
    "helper_status",
    "helper_stop",
    "is_admin",
    "launch_appcontainer",
    "launch_restricted",
    "open_appcontainer_session",
    "open_restricted_session",
    "reset_probe",
    "smoke_test",
]
