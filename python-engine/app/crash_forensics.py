from __future__ import annotations

import json
import logging
import os
import sys
import tempfile
import threading
import time
import traceback
from collections import deque
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

logger = logging.getLogger(__name__)

EVENT_TAIL = 20
EVENT_BUFFER = 200
_FIELD_LIMIT = 160
_SESSION_LIMIT = 120

KEY_ENV_NAMES = (
    "APP_SECRET",
    "POSTGRES_DSN",
    "DATABASE_URL",
    "REDIS_URL",
    "INTERNAL_TOKEN",
    "JWT_SECRET",
    "LLM_API_KEY",
    "OPENAI_API_KEY",
    "ANTHROPIC_API_KEY",
    "LOG_DIR",
    "DATA_DIR",
    "CHIRON_DATA_DIR",
    "GATEWAY_INTERNAL_URL",
    "KNOWLEDGE_SERVICE_URL",
    "SANDBOX_BACKEND",
    "SANDBOX_ROOT",
    "CHIRON_RESOURCES_DIR",
    "HTTP_HOST",
    "HTTP_PORT",
    "DEGRADED_MODE",
    "OTEL_ENDPOINT",
)

_REDACT_HINTS = ("secret", "token", "password", "passwd", "apikey", "api_key", "dsn")


_installed = False
_start_monotonic = time.monotonic()
_crash_dir: Path | None = None
_faulthandler_file: Any = None
_lock = threading.Lock()
_signal_handlers: dict[int, Any] = {}

_events: deque[dict[str, str]] = deque(maxlen=EVENT_BUFFER)

_active_runs: dict[str, str] = {}

_exit_state: dict[str, Any] = {"reason": "atexit", "code": None, "signal": None}
_exit_written = False




def crash_log_dir() -> Path:
    global _crash_dir
    if _crash_dir is not None:
        return _crash_dir

    override = os.environ.get("CHIRON_CRASH_LOG_DIR", "").strip()
    if override:
        return Path(override)

    log_dir = ""
    data_dir = ""
    try:
        from app.config import settings as _settings

        log_dir = str(getattr(_settings, "log_dir", "") or "").strip()
        data_dir = str(getattr(_settings, "data_dir", "") or "").strip()
    except Exception:  # pragma: no cover — 配置坏了也要能取证
        log_dir = data_dir = ""

    if log_dir:
        return Path(log_dir)
    if data_dir:
        return Path(data_dir) / "logs"
    base = os.environ.get("LOCALAPPDATA", "").strip()
    if base:
        return Path(base) / "chiron" / "logs"
    return Path.home() / ".local" / "share" / "chiron" / "logs"


def _ensure_dir() -> Path:
    d = crash_log_dir()
    d.mkdir(parents=True, exist_ok=True)
    return d




def _atomic_write(path: Path, text: str) -> bool:
    tmp_name = ""
    try:
        path.parent.mkdir(parents=True, exist_ok=True)
        fd, tmp_name = tempfile.mkstemp(
            prefix=".engine-crash-", suffix=".tmp", dir=str(path.parent)
        )
        with os.fdopen(fd, "w", encoding="utf-8", errors="replace", newline="\n") as fh:
            fh.write(text)
            fh.flush()
            os.fsync(fh.fileno())
        os.replace(tmp_name, path)
        tmp_name = ""
        return True
    except Exception:  # pragma: no cover — 磁盘满/权限/杀软锁文件
        logger.warning("crash report write failed: %s", path, exc_info=True)
        return False
    finally:
        if tmp_name:
            try:
                os.unlink(tmp_name)
            except OSError:
                pass




def _redact(key: str, value: Any) -> str:
    lowered = key.lower()
    if any(hint in lowered for hint in _REDACT_HINTS):
        return "<redacted>"
    text = str(value)
    if len(text) > _FIELD_LIMIT:
        text = text[:_FIELD_LIMIT] + "…"
    return text.replace("\r", " ").replace("\n", " ")


def record_event(kind: str, **fields: Any) -> None:
    try:
        parts = [f"{k}={_redact(k, v)}" for k, v in fields.items() if v is not None]
        line = f"{datetime.now(UTC).isoformat(timespec='milliseconds')} {kind}"
        if parts:
            line += " " + " ".join(parts)
        with _lock:
            _events.append({"line": line})
    except Exception:  # pragma: no cover — 取证不能影响业务路径
        pass


def set_active_run(session_id: str, run_token: str = "") -> None:
    try:
        sid = str(session_id or "").strip()
        if not sid:
            return
        with _lock:
            _active_runs[sid] = str(run_token or "")
    except Exception:  # pragma: no cover
        pass


def clear_active_run(session_id: str) -> None:
    try:
        with _lock:
            _active_runs.pop(str(session_id or "").strip(), None)
    except Exception:  # pragma: no cover
        pass


def _active_scope() -> list[str]:
    seen: dict[str, str] = {}
    try:
        main_mod = sys.modules.get("app.main")
        runtimes = getattr(main_mod, "_ACTIVE_RUNTIMES", None) if main_mod else None
        if isinstance(runtimes, dict):
            for sid, value in list(runtimes.items())[:50]:
                token = ""
                if isinstance(value, tuple) and len(value) >= 3:
                    token = str(value[2] or "")[:8]
                seen[str(sid)] = token
    except Exception:  # pragma: no cover
        pass
    try:
        with _lock:
            for sid, token in list(_active_runs.items())[:50]:
                seen.setdefault(sid, str(token or "")[:8])
    except Exception:  # pragma: no cover
        pass
    return [f"session={sid} run={token or '-'}" for sid, token in seen.items()]




def _safe_getenv_names() -> tuple[list[str], list[str]]:
    present: list[str] = []
    missing: list[str] = []
    for name in KEY_ENV_NAMES:
        if os.environ.get(name):
            present.append(name)
        else:
            missing.append(name)
    return present, missing


def _safe_argv0() -> str:
    try:
        return Path(sys.argv[0] or "").name or "-"
    except Exception:  # pragma: no cover
        return "-"


def build_report(kind: str, *, code: Any = None, signal_name: str = "", tb_text: str = "") -> str:
    lines: list[str] = [
        "=== Chiron python-engine crash report ===",
        f"time: {datetime.now(UTC).isoformat(timespec='seconds')}",
        f"pid: {os.getpid()}",
        f"exit-type: {kind}",
        f"exit-code: {code if code is not None else '-'}",
        f"signal: {signal_name or '-'}",
        f"uptime-s: {round(time.monotonic() - _start_monotonic, 3)}",
        f"python: {sys.version.splitlines()[0] if sys.version else '-'}",
        f"platform: {sys.platform}",
        f"argv0: {_safe_argv0()}",
    ]
    try:
        present, missing = _safe_getenv_names()
        lines.append("env-set(names-only): " + (", ".join(present) if present else "-"))
        lines.append("env-unset(names-only): " + (", ".join(missing) if missing else "-"))
    except Exception:  # pragma: no cover
        lines.append("env-set(names-only): -")

    try:
        scope = _active_scope()
        lines.append("active-runs: " + ("; ".join(scope) if scope else "-"))
    except Exception:  # pragma: no cover
        lines.append("active-runs: -")

    lines.append(f"--- last {EVENT_TAIL} events ---")
    try:
        with _lock:
            tail = list(_events)[-EVENT_TAIL:]
        if tail:
            lines.extend(item.get("line", "")[:_FIELD_LIMIT * 2] for item in tail)
        else:
            lines.append("-")
    except Exception:  # pragma: no cover
        lines.append("-")

    if tb_text:
        lines.append("--- traceback ---")
        lines.append(tb_text.rstrip("\n"))
    lines.append("=== end ===")
    return "\n".join(lines) + "\n"


def write_report(kind: str, *, code: Any = None, signal_name: str = "", tb_text: str = "") -> str:
    try:
        d = _ensure_dir()
        stamp = datetime.now().strftime("%Y%m%dT%H%M%S")
        path = d / f"engine-crash-{stamp}.log"
        if path.exists():
            path = d / f"engine-crash-{stamp}-{os.getpid()}.log"
        text = build_report(kind, code=code, signal_name=signal_name, tb_text=tb_text)
        if not _atomic_write(path, text):
            return ""
        logger.error("engine crash report written: %s (type=%s)", path, kind)
        return str(path)
    except Exception:  # pragma: no cover
        return ""




def _format_tb(exc_type: Any, exc_value: Any, exc_tb: Any) -> str:
    try:
        return "".join(traceback.format_exception(exc_type, exc_value, exc_tb))
    except Exception:  # pragma: no cover
        return ""


def _install_excepthook() -> None:
    prev = sys.excepthook

    def hook(exc_type: Any, exc_value: Any, exc_tb: Any) -> None:
        try:
            if not issubclass(exc_type, KeyboardInterrupt):
                write_report(
                    "uncaught-exception",
                    tb_text=_format_tb(exc_type, exc_value, exc_tb),
                )
        except Exception:  # pragma: no cover
            pass
        try:
            if prev is not None and prev is not hook:
                prev(exc_type, exc_value, exc_tb)
        except Exception:  # pragma: no cover
            pass

    sys.excepthook = hook


def _install_thread_hook() -> None:
    if not hasattr(threading, "excepthook"):
        return
    prev = threading.excepthook

    def hook(args: Any) -> None:
        try:
            exc_type = getattr(args, "exc_type", None)
            if exc_type is not None and not issubclass(exc_type, (SystemExit, KeyboardInterrupt)):
                write_report(
                    "thread-uncaught",
                    tb_text=_format_tb(
                        exc_type,
                        getattr(args, "exc_value", None),
                        getattr(args, "exc_traceback", None),
                    )
                    + f"thread: {getattr(args, 'thread', None)}\n",
                )
        except Exception:  # pragma: no cover
            pass
        try:
            if prev is not None and prev is not hook:
                prev(args)
        except Exception:  # pragma: no cover
            pass

    threading.excepthook = hook


def install_asyncio_hook(loop: Any = None) -> bool:
    import asyncio

    if loop is None:
        try:
            loop = asyncio.get_running_loop()
        except Exception:
            try:
                loop = asyncio.get_event_loop()
            except Exception:
                return False

    try:
        prev = loop.get_exception_handler()

        def handler(inner_loop: Any, context: dict[str, Any]) -> None:
            try:
                exc = context.get("exception")
                if exc is not None and not isinstance(exc, (SystemExit, KeyboardInterrupt)):
                    write_report(
                        "asyncio-unhandled",
                        tb_text="".join(
                            traceback.format_exception(type(exc), exc, exc.__traceback__)
                        )
                        + f"loop-message: {context.get('message', '')}\n",
                    )
            except Exception:  # pragma: no cover
                pass
            try:
                if callable(prev):
                    prev(inner_loop, context)
            except Exception:  # pragma: no cover
                pass

        loop.set_exception_handler(handler)
        return True
    except Exception:  # pragma: no cover
        return False


def install_signal_handlers() -> None:
    try:
        import signal
    except Exception:  # pragma: no cover
        return

    for name in ("SIGTERM", "SIGINT", "SIGBREAK"):
        sig = getattr(signal, name, None)
        if sig is None:
            continue
        try:
            prev = signal.getsignal(sig)
        except Exception:  # pragma: no cover
            continue
        if prev is _signal_handlers.get(int(sig)):
            continue

        def handler(signum: int, frame: Any, _prev: Any = prev, _name: str = name) -> None:
            _exit_state.update(
                {
                    "reason": f"signal:{_name}",
                    "code": int(signum),
                    "signal": _name,
                }
            )
            if callable(_prev):
                _prev(signum, frame)
                return
            raise SystemExit(128 + int(signum))

        try:
            signal.signal(sig, handler)
            _signal_handlers[int(sig)] = handler
        except Exception:  # pragma: no cover — 非主线程 / 平台不支持
            continue


def _install_faulthandler() -> None:
    global _faulthandler_file
    try:
        import faulthandler

        d = _ensure_dir()
        path = d / "engine-faulthandler.log"
        fh = path.open("a", encoding="utf-8", errors="replace", buffering=1)
        fh.write(
            f"--- boot {datetime.now(UTC).isoformat(timespec='seconds')} "
            f"pid={os.getpid()} python={sys.version.split()[0]} ---\n"
        )
        fh.flush()
        faulthandler.enable(file=fh, all_threads=True)
        _faulthandler_file = fh
    except Exception:  # pragma: no cover — 只读目录等
        logger.warning("faulthandler install failed", exc_info=True)


def _install_atexit() -> None:
    import atexit

    def _on_exit() -> None:
        global _exit_written
        if _exit_written:
            return
        _exit_written = True
        try:
            d = _ensure_dir()
            record = {
                "ts": datetime.now(UTC).isoformat(timespec="seconds"),
                "pid": os.getpid(),
                "reason": _exit_state.get("reason") or "atexit",
                "code": _exit_state.get("code"),
                "signal": _exit_state.get("signal"),
                "uptime_s": round(time.monotonic() - _start_monotonic, 3),
            }
            line = json.dumps(record, ensure_ascii=False)
            with _lock:
                with (d / "engine-exit.log").open("a", encoding="utf-8", newline="\n") as fh:
                    fh.write(line + "\n")
        except Exception:  # pragma: no cover — 退出路径上不允许再抛
            pass

    atexit.register(_on_exit)


def install(*, crash_dir: str | os.PathLike[str] | None = None) -> None:
    global _installed, _crash_dir
    if _installed:
        return
    _installed = True
    if crash_dir is not None:
        _crash_dir = Path(crash_dir)
    try:
        _ensure_dir()
    except Exception:  # pragma: no cover
        logger.warning("crash log dir unavailable: %s", crash_log_dir(), exc_info=True)
    _install_excepthook()
    _install_thread_hook()
    _install_atexit()
    _install_faulthandler()
    install_signal_handlers()
    record_event("forensics-installed", dir=str(crash_log_dir()))


def run_guarded(fn: Any, *args: Any, **kwargs: Any) -> Any:
    try:
        return fn(*args, **kwargs)
    except SystemExit as exc:
        code = exc.code
        is_crash = code not in (None, 0) and _exit_state.get("reason") == "atexit"
        _exit_state["code"] = code
        if is_crash:
            _exit_state["reason"] = "system-exit"
            try:
                write_report("system-exit", code=code, tb_text=_format_tb(*sys.exc_info()))
            except Exception:  # pragma: no cover
                pass
        raise
