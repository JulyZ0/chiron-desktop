from __future__ import annotations

import http.client
import json
import logging
import os
import secrets
import subprocess
import sys
import threading

from app.isolation import elevated_protocol as proto
from app.isolation import win, win_token
from app.isolation.win_launch import LaunchResult

logger = logging.getLogger(__name__)

_ready: bool | None = None
_ready_reason = ""
_ready_until = 0.0
_READY_TTL_SECONDS = 10.0
_lock = threading.Lock()

_helper_protocol: int | None = None


def helper_protocol() -> int | None:
    return _helper_protocol


def reset_probe() -> None:
    global _ready, _ready_reason, _helper_protocol, _ready_until
    with _lock:
        _ready = None
        _ready_reason = ""
        _helper_protocol = None
        _ready_until = 0.0




def ensure_key() -> tuple[bytes | None, str]:
    existing = proto.read_key()
    if existing:
        return existing, ""
    key = secrets.token_bytes(proto.KEY_BYTES)
    warning = proto.write_key(key)
    if warning:
        logger.warning("helper 密钥写入告警: %s", warning)
    return proto.read_key() or key, warning




def _read_port() -> int:
    try:
        raw = proto.port_path().read_text(encoding="utf-8").strip()
        return int(raw)
    except (OSError, ValueError):
        return 0


def _ping(port: int, key: bytes, timeout: float) -> tuple[bool, bool, str]:
    global _helper_protocol
    conn = http.client.HTTPConnection(proto.LOOPBACK, port, timeout=timeout)
    try:
        conn.request(
            "GET",
            "/v1/ping",
            headers={proto.SIGNATURE_HEADER: proto.sign(key, b"")},
        )
        resp = conn.getresponse()
        body = resp.read()
        if resp.status != 200:
            return False, False, f"ping HTTP {resp.status}"
        data = json.loads(body)
        version = data.get("protocol")
        if not proto.compatible(version):
            return False, False, proto.incompatible_reason(version)
        _helper_protocol = int(version)
        note = proto.degrade_note(version)
        if note:
            logger.warning("%s", note)
        return True, bool(data.get("elevated")), ""
    except (OSError, ValueError) as exc:
        return False, False, f"{type(exc).__name__}: {exc}"
    finally:
        conn.close()


def available() -> tuple[bool, str]:
    global _ready, _ready_reason, _ready_until
    if not win.IS_WINDOWS:
        return False, "非 Windows 平台"
    import time

    if _ready and time.monotonic() < _ready_until:
        return True, ""

    key, _warn = ensure_key()
    if not key:
        return False, "无法建立 helper 共享密钥"

    port = _read_port()
    if not port:
        reason = "提权 helper 未启动（缺少端口文件）"
        with _lock:
            _ready = False
            _ready_until = 0.0
            _ready_reason = reason
        return False, reason

    ok, elevated, detail = _ping(port, key, proto.PING_TIMEOUT_SECONDS)
    if not ok:
        _clear_port_file(port)
        reason = f"提权 helper 无响应（{detail}）"
        with _lock:
            _ready = False
            _ready_until = 0.0
            _ready_reason = reason
        return False, reason
    if not elevated:
        reason = "提权 helper 已启动但未获得管理员权限（UAC 未同意）"
        with _lock:
            _ready = False
            _ready_until = 0.0
            _ready_reason = reason
        return False, reason

    with _lock:
        _ready = True
        _ready_reason = ""
        _ready_until = time.monotonic() + _READY_TTL_SECONDS
    return True, ""


def unavailable_reason() -> str:
    ok, reason = available()
    return "" if ok else (reason or _ready_reason or "提权 helper 不可用")


def _clear_port_file(expected_port: int | None = None) -> None:
    try:
        path = proto.port_path()
        if expected_port is not None:
            try:
                current = path.read_text(encoding="utf-8").strip()
            except OSError:
                return
            if current != str(expected_port):
                return
        path.unlink(missing_ok=True)
    except OSError:
        pass




def stop(timeout: float = 10.0) -> tuple[bool, str]:
    port = _read_port()
    if not port:
        reset_probe()
        return True, ""

    key, _warn = ensure_key()
    if not key:
        return False, "无法建立 helper 共享密钥"

    conn = http.client.HTTPConnection(proto.LOOPBACK, port, timeout=timeout)
    try:
        conn.request(
            "POST",
            "/v1/shutdown",
            body=b"",
            headers={
                "Content-Length": "0",
                proto.SIGNATURE_HEADER: proto.sign(key, b""),
            },
        )
        resp = conn.getresponse()
        raw = resp.read()
        if resp.status != 200:
            detail = raw[:200].decode("utf-8", errors="replace")
            return False, f"helper 拒绝退出（HTTP {resp.status}）：{detail}"
    except (OSError, ValueError) as exc:
        reset_probe()
        _clear_port_file()
        return True, f"helper 已不在运行（{type(exc).__name__}）"
    finally:
        conn.close()

    import time

    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if not _read_port():
            break
        time.sleep(0.2)

    reset_probe()
    _clear_port_file()
    return True, ""




def exec_payload(
    argv: list[str],
    *,
    cwd: str,
    env: dict[str, str],
    timeout: float,
    max_output: int,
) -> dict[str, object]:
    return {
        "protocol": proto.PROTOCOL_VERSION,
        "caller_pid": os.getpid(),
        "argv": list(argv),
        "cwd": cwd,
        "env": dict(env),
        "timeout": float(timeout),
        "max_output": int(max_output),
    }


def helper_exec(
    argv: list[str],
    *,
    cwd: str,
    env: dict[str, str],
    timeout: float,
    max_output: int,
) -> LaunchResult:
    key, _warn = ensure_key()
    if not key:
        return LaunchResult(None, "", "", "无法建立 helper 共享密钥", degrade_reason=proto.REASON_TOKEN_TARGET_UNAVAILABLE)
    port = _read_port()
    if not port:
        return LaunchResult(None, "", "", "提权 helper 未启动", degrade_reason=proto.REASON_TOKEN_TARGET_UNAVAILABLE)

    payload = json.dumps(
        exec_payload(argv, cwd=cwd, env=env, timeout=timeout, max_output=max_output),
        ensure_ascii=False,
        separators=(",", ":"),
    ).encode()
    signature = proto.sign(key, payload)

    client_timeout = min(timeout, 300.0) + 15.0
    conn = http.client.HTTPConnection(proto.LOOPBACK, port, timeout=client_timeout)
    try:
        conn.request(
            "POST",
            "/v1/exec",
            body=payload,
            headers={
                "Content-Type": "application/json",
                proto.SIGNATURE_HEADER: signature,
            },
        )
        resp = conn.getresponse()
        raw = resp.read()
        if resp.status != 200:
            detail = raw[:500].decode("utf-8", errors="replace")
            return LaunchResult(None, "", "", f"helper HTTP {resp.status}: {detail}")
        data = json.loads(raw)
    except (OSError, ValueError) as exc:
        reset_probe()
        return LaunchResult(None, "", "", f"helper 调用失败: {type(exc).__name__}: {exc}")
    finally:
        conn.close()

    degrade = str(data.get("degrade_reason") or "")
    if not degrade and (not data.get("token_target") or proto.degrade_note(_helper_protocol)):
        degrade = proto.REASON_TOKEN_TARGET_UNAVAILABLE
    if degrade:
        logger.warning(
            "受限进程未能降到调用方身份：%s（helper 协议 %s，target=%s，子进程 sid=%s）",
            degrade,
            _helper_protocol,
            data.get("token_target") or "未知",
            data.get("token_user_sid") or "未知",
        )
    else:
        worker_sid = str(data.get("token_user_sid") or "")
        own_sid = win_token.current_user_sid()
        if worker_sid and own_sid and worker_sid != own_sid:
            logger.warning(
                "受限进程的身份与调用方不一致：子进程 sid=%s，引擎 sid=%s（target=%s）",
                worker_sid,
                own_sid,
                data.get("token_target"),
            )

    return LaunchResult(
        exit_code=data.get("exit_code"),
        stdout=data.get("stdout") or "",
        stderr=data.get("stderr") or "",
        spawn_error=data.get("spawn_error") or "",
        token_target=str(data.get("token_target") or ""),
        token_user_sid=str(data.get("token_user_sid") or ""),
        token_elevated=bool(data.get("token_elevated")),
        degrade_reason=degrade,
    )




def helper_argv(parent_pid: int, state_dir: str | None = None) -> list[str]:
    argv = [
        sys.executable,
        "-m",
        "app.isolation.elevated_helper",
        f"--parent-pid={parent_pid}",
    ]
    if state_dir:
        argv.append(f"--state-dir={state_dir}")
    return argv


_WRITABLE_ENV_KEYS = ("TEMP", "TMP", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "HOMEDRIVE")


def helper_loading_dir_is_protected(working_dir: str) -> tuple[bool, str]:
    path = os.path.abspath(working_dir or "")
    if not path or not os.path.isdir(path):
        return False, f"提权 helper 的加载目录不存在：{working_dir!r}"

    lowered = path.lower()
    for key in _WRITABLE_ENV_KEYS:
        root = os.environ.get(key, "")
        if not root:
            continue
        root_low = os.path.abspath(root).lower()
        if root_low and (lowered == root_low or lowered.startswith(root_low + os.sep)):
            return (
                False,
                f"提权 helper 拒绝从用户可写目录加载代码（{key}={root}）："
                "请安装到受保护目录后重试",
            )

    drive, tail = os.path.splitdrive(lowered)
    if drive and tail.strip("\\/") == "":
        return False, f"提权 helper 拒绝从盘符根目录加载代码（{path}）"

    return True, ""


def spawn_elevated(parent_pid: int | None = None) -> tuple[bool, str, bool]:
    if not win.IS_WINDOWS:
        return False, "非 Windows 平台", False
    already, _why = available()
    if already:
        return True, "", False
    try:
        proto.port_path().unlink(missing_ok=True)
    except OSError:
        pass
    pid = parent_pid if parent_pid is not None else os.getpid()
    key, warn = ensure_key()
    if not key:
        return False, "无法建立 helper 共享密钥", False

    argv = helper_argv(pid, str(proto.helper_state_dir()))
    working_dir = os.path.dirname(
        os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
    )
    safe_dir, reason = helper_loading_dir_is_protected(working_dir)
    if not safe_dir:
        logger.warning("拒绝启动提权 helper：%s", reason)
        return False, reason, False
    parameters = subprocess.list2cmdline(argv[1:])

    try:
        import ctypes
        import ctypes.wintypes  # noqa: F401 — 不是自动导入的子模块

        shell32 = ctypes.WinDLL("shell32", use_last_error=True)
        shell32.ShellExecuteW.restype = ctypes.c_void_p
        shell32.ShellExecuteW.argtypes = [
            ctypes.wintypes.HWND,
            ctypes.wintypes.LPCWSTR,
            ctypes.wintypes.LPCWSTR,
            ctypes.wintypes.LPCWSTR,
            ctypes.wintypes.LPCWSTR,
            ctypes.c_int,
        ]
        result = shell32.ShellExecuteW(
            None, "runas", argv[0], parameters, working_dir, 0
        )
    except Exception as exc:  # noqa: BLE001 — 起不来要如实回传
        return False, f"启动提权 helper 失败: {type(exc).__name__}: {exc}", False

    code = int(result or 0)
    if code <= 32:
        cancelled = code == 5
        if not cancelled:
            try:
                cancelled = int(ctypes.get_last_error()) == 1223
            except Exception:  # noqa: BLE001 — 取不到 last error 就按"非取消"
                cancelled = False
        hint = "（用户取消了 UAC 授权）" if cancelled else ""
        return False, f"启动提权 helper 被拒绝，ShellExecuteW={code}{hint}", cancelled

    reset_probe()
    return True, "", False


def wait_ready(timeout: float = 20.0) -> tuple[bool, str]:
    import time

    deadline = time.monotonic() + timeout
    reason = ""
    while time.monotonic() < deadline:
        ok, why = available()
        if ok:
            return True, ""
        reason = why
        time.sleep(0.4)
    return False, reason or "提权 helper 启动超时"


__all__ = [
    "available",
    "ensure_key",
    "exec_payload",
    "helper_argv",
    "helper_loading_dir_is_protected",
    "helper_exec",
    "helper_protocol",
    "reset_probe",
    "spawn_elevated",
    "stop",
    "unavailable_reason",
    "wait_ready",
]
