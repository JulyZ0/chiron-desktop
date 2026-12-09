from __future__ import annotations

import argparse
import json
import logging
import os
import sys
import threading
import time
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any

logger = logging.getLogger("chiron.elevated_helper")

BIND_ADDRESS = "127.0.0.1"

MAX_TIMEOUT_SECONDS = 300.0
DEFAULT_TIMEOUT_SECONDS = 60.0

MAX_OUTPUT_BYTES = 1_000_000

_PARENT_POLL_SECONDS = 2.0


class CallerIdentity:

    __slots__ = ("creation_time", "elevated", "pid", "user_sid")

    def __init__(self, pid: int, user_sid: str, elevated: bool, creation_time: int | None) -> None:
        self.pid = pid
        self.user_sid = user_sid
        self.elevated = elevated
        self.creation_time = creation_time

    def as_dict(self) -> dict[str, Any]:
        return {"pid": self.pid, "user_sid": self.user_sid, "elevated": self.elevated}


_caller: CallerIdentity | None = None


def set_caller(identity: CallerIdentity | None) -> None:
    global _caller
    _caller = identity


def caller_identity() -> CallerIdentity | None:
    return _caller


def resolve_caller(pid: int) -> CallerIdentity | None:
    if pid <= 0:
        return None
    from app.isolation import win_token

    user_sid, elevated = win_token.process_identity(int(pid))
    if not user_sid:
        logger.warning("无法读取调用方 pid=%s 的令牌身份，受限进程将退回本助手令牌", pid)
        return None
    return CallerIdentity(
        pid=int(pid),
        user_sid=user_sid,
        elevated=elevated,
        creation_time=win_token.process_creation_time(int(pid)),
    )


def _parent_alive(pid: int) -> bool:
    if pid <= 0:
        return False
    try:
        import ctypes
        import ctypes.wintypes  # noqa: F401 — `ctypes.wintypes` 不是自动导入的子模块

        from app.isolation import win_token

        k32 = win_token._k32()  # noqa: SLF001 — 已配置好 argtypes
        handle = k32.OpenProcess(0x1000, False, pid)
        if not handle:
            return False
        try:
            code = ctypes.wintypes.DWORD()
            if not k32.GetExitCodeProcess(handle, ctypes.byref(code)):
                return False
            return code.value == 259
        finally:
            k32.CloseHandle(handle)
    except Exception:  # noqa: BLE001 — 判定失败按"已退出"（安全方向）
        return False


def _watch_parent(pid: int) -> None:
    while True:
        time.sleep(_PARENT_POLL_SECONDS)
        if not _parent_alive(pid):
            logger.warning("父进程 %s 已退出，提权 helper 随之结束", pid)
            os._exit(0)


class _Handler(BaseHTTPRequestHandler):

    shared_key: bytes = b""

    server_instance: Any = None

    server_version = "chiron-elevated-helper/1"
    def log_message(self, fmt: str, *args: Any) -> None:  # noqa: A003
        logger.debug("%s - %s", self.address_string(), fmt % args)


    def _authorized(self, body: bytes) -> bool:
        from app.isolation import elevated_protocol as proto

        provided = self.headers.get(proto.SIGNATURE_HEADER)
        if proto.verify(self.shared_key, body, provided):
            return True
        logger.warning(
            "拒绝未签名的 helper 请求: %s %s from %s",
            self.command,
            self.path,
            self.address_string(),
        )
        return False

    def _reply(self, status: HTTPStatus, payload: dict[str, Any]) -> None:
        data = json.dumps(payload, ensure_ascii=False).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)


    def do_GET(self) -> None:  # noqa: N802 — BaseHTTPRequestHandler 约定
        if self.path != "/v1/ping":
            self._reply(HTTPStatus.NOT_FOUND, {"error": "not found"})
            return
        if not self._authorized(b""):
            self._reply(HTTPStatus.UNAUTHORIZED, {"error": "unauthorized"})
            return
        from app.isolation import elevated_protocol as proto

        identity = _caller
        self._reply(
            HTTPStatus.OK,
            {
                "ok": True,
                "protocol": proto.PROTOCOL_VERSION,
                "elevated": _is_elevated(),
                "caller": identity.as_dict() if identity is not None else None,
            },
        )

    def do_POST(self) -> None:  # noqa: N802
        if self.path == "/v1/shutdown":
            from app.isolation import elevated_protocol as proto

            if not self._authorized(b""):
                self._reply(HTTPStatus.UNAUTHORIZED, {"error": "unauthorized"})
                return
            self._reply(HTTPStatus.OK, {"ok": True, "stopping": True})
            logger.info("收到签名 shutdown 请求，helper 即将退出")
            server = type(self).server_instance
            if server is not None:
                threading.Thread(target=server.shutdown, daemon=True).start()
            return

        if self.path != "/v1/exec":
            self._reply(HTTPStatus.NOT_FOUND, {"error": "not found"})
            return

        from app.isolation import elevated_protocol as proto

        length = int(self.headers.get("Content-Length") or 0)
        if length <= 0 or length > proto.MAX_FRAME_BYTES:
            self._reply(HTTPStatus.BAD_REQUEST, {"error": "bad content length"})
            return
        body = self.rfile.read(length)
        if not self._authorized(body):
            self._reply(HTTPStatus.UNAUTHORIZED, {"error": "unauthorized"})
            return

        try:
            request = json.loads(body)
        except ValueError:
            self._reply(HTTPStatus.BAD_REQUEST, {"error": "invalid json"})
            return

        try:
            payload = _handle_exec(request)
        except _BadRequestError as exc:
            self._reply(HTTPStatus.BAD_REQUEST, {"error": str(exc)})
            return
        except Exception as exc:  # noqa: BLE001 — helper 内部异常要如实回传
            logger.exception("helper 执行异常")
            self._reply(
                HTTPStatus.INTERNAL_SERVER_ERROR,
                {"error": f"{type(exc).__name__}: {exc}"},
            )
            return
        self._reply(HTTPStatus.OK, payload)


class _BadRequestError(Exception):
    pass


def _is_elevated() -> bool:
    try:
        from app.isolation import win_launch

        return bool(win_launch.is_admin())
    except Exception:  # noqa: BLE001
        return False


def _handle_exec(request: dict[str, Any]) -> dict[str, Any]:
    from app.isolation import elevated_protocol as proto
    from app.isolation import win_launch

    version = request.get("protocol")
    if version is not None and not proto.compatible(version):
        raise _BadRequestError(proto.incompatible_reason(version))

    argv = request.get("argv")
    if not isinstance(argv, list) or not argv:
        raise _BadRequestError("argv 必须是非空列表")
    if not all(isinstance(item, str) and item for item in argv):
        raise _BadRequestError("argv 的每一项都必须是非空字符串")

    cwd = request.get("cwd")
    if not isinstance(cwd, str) or not cwd:
        raise _BadRequestError("cwd 必须是非空字符串")
    if not os.path.isabs(cwd):
        raise _BadRequestError("cwd 必须是绝对路径")
    if not os.path.isdir(cwd):
        raise _BadRequestError(f"cwd 不存在或不是目录: {cwd}")

    env = request.get("env")
    if env is None:
        env = {}
    if not isinstance(env, dict):
        raise _BadRequestError("env 必须是对象")
    for key, value in env.items():
        if not isinstance(key, str) or not isinstance(value, str):
            raise _BadRequestError("env 的键和值都必须是字符串")

    timeout = request.get("timeout", DEFAULT_TIMEOUT_SECONDS)
    if not isinstance(timeout, (int, float)) or timeout != timeout:
        raise _BadRequestError("timeout 必须是数字")
    timeout = float(timeout)
    if timeout <= 0:
        raise _BadRequestError("timeout 必须为正")
    timeout = min(timeout, MAX_TIMEOUT_SECONDS)

    max_output = request.get("max_output", MAX_OUTPUT_BYTES)
    if not isinstance(max_output, int) or max_output <= 0:
        raise _BadRequestError("max_output 必须是正整数")
    max_output = min(max_output, MAX_OUTPUT_BYTES)

    identity = _caller
    requested_pid = request.get("caller_pid")
    if identity is not None and isinstance(requested_pid, int) and requested_pid != identity.pid:
        logger.info(
            "请求声明的 caller_pid=%s 与记录的调用方 pid=%s 不一致；身份仍按记录值",
            requested_pid,
            identity.pid,
        )
    if identity is None and requested_pid:
        logger.warning(
            "未记录调用方身份（本助手不是由引擎以 --parent-pid 启动）；"
            "本次请求的 caller_pid=%s 不被采信，受限进程将退回本助手令牌（%s）",
            requested_pid,
            proto.REASON_TOKEN_TARGET_UNAVAILABLE,
        )

    result = win_launch.launch_restricted(
        argv,
        cwd=cwd,
        env=env,
        timeout=timeout,
        max_output=max_output,
        target_pid=identity.pid if identity is not None else None,
        expect_creation_time=identity.creation_time if identity is not None else None,
    )
    return {
        "started": result.started,
        "spawn_error": result.spawn_error,
        "exit_code": result.exit_code,
        "stdout": result.stdout,
        "stderr": result.stderr,
        "protocol": proto.PROTOCOL_VERSION,
        "token_target": result.token_target,
        "token_user_sid": result.token_user_sid,
        "token_elevated": result.token_elevated,
        "degrade_reason": result.degrade_reason,
        "caller_user_sid": identity.user_sid if identity is not None else "",
    }


def serve(parent_pid: int, *, key: bytes | None = None) -> int:
    from app.isolation import elevated_protocol as proto

    shared_key = key if key is not None else proto.read_key()
    if not shared_key:
        sys.stderr.write(
            f"[helper] FATAL: 读不到共享密钥（{proto.key_path()}）；"
            "请先用引擎侧生成密钥再启动 helper\n"
        )
        return 2

    server = ThreadingHTTPServer((BIND_ADDRESS, 0), _Handler)
    server.daemon_threads = True
    _Handler.shared_key = shared_key
    _Handler.server_instance = server
    port = int(server.server_address[1])

    set_caller(resolve_caller(parent_pid))
    identity = _caller
    if identity is not None:
        logger.info(
            "调用方身份已记录: pid=%s sid=%s elevated=%s —— 受限进程将以该身份运行",
            identity.pid,
            identity.user_sid,
            identity.elevated,
        )
    else:
        logger.warning(
            "未能记录调用方身份（parent_pid=%s）；受限进程将退回本助手令牌，"
            "每次执行都会带 degrade_reason=%s",
            parent_pid,
            proto.REASON_TOKEN_TARGET_UNAVAILABLE,
        )

    from app.isolation import win_token

    priv_ok, priv_reason = win_token.enable_launch_privileges()
    if not priv_ok:
        logger.warning("受限启动特权未能在助手启动时启用（执行时会再次尝试）: %s", priv_reason)

    try:
        proto.port_path().parent.mkdir(parents=True, exist_ok=True)
        proto.port_path().write_text(str(port), encoding="utf-8")
    except OSError as exc:
        sys.stderr.write(f"[helper] FATAL: 写端口文件失败: {exc}\n")
        server.server_close()
        return 2

    logger.info(
        "提权 helper 已就绪: %s:%s (elevated=%s, parent=%s)",
        BIND_ADDRESS,
        port,
        _is_elevated(),
        parent_pid,
    )
    if not _is_elevated():
        logger.warning(
            "helper 未提权，restricted 档仍会 err=5 —— 请检查启动方式（UAC）"
        )

    if parent_pid > 0:
        threading.Thread(
            target=_watch_parent, args=(parent_pid,), daemon=True, name="parent-watch"
        ).start()

    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()
        try:
            proto.port_path().unlink(missing_ok=True)
        except OSError:
            pass
    return 0


def main(argv: list[str] | None = None) -> int:
    for stream in (sys.stdout, sys.stderr):
        reconfigure = getattr(stream, "reconfigure", None)
        if reconfigure is None:
            continue
        try:
            reconfigure(encoding="utf-8", errors="replace")
        except Exception:  # noqa: BLE001
            pass

    parser = argparse.ArgumentParser(
        prog="python -m app.isolation.elevated_helper",
        description="提权执行 helper：只做「用受限令牌起进程」",
    )
    parser.add_argument(
        "--parent-pid",
        type=int,
        default=0,
        help="引擎 pid；它退出后 helper 自动结束（0 表示不监视）",
    )
    parser.add_argument("--verbose", action="store_true", help="输出调试日志")
    parser.add_argument(
        "--state-dir",
        default="",
        help=(
            "密钥/端口文件所在目录。由引擎下发：标准用户走 UAC 时 helper 运行在"
            "另一个管理员账户下，其 LOCALAPPDATA 与引擎不同，不指定就会读不到密钥"
            "（注意：help 文本里不能出现裸的百分号，argparse 会把它当格式符解析）"
        ),
    )
    args = parser.parse_args(argv)

    from app.isolation import elevated_protocol as proto

    if args.state_dir:
        proto.set_state_dir(args.state_dir)

    logging.basicConfig(
        level=logging.DEBUG if args.verbose else logging.INFO,
        format="[helper] %(levelname)s %(message)s",
        stream=sys.stderr,
    )
    return serve(args.parent_pid)


if __name__ == "__main__":
    raise SystemExit(main())
