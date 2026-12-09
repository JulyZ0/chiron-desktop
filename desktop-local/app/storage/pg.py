from __future__ import annotations

import contextlib
import importlib
import inspect
import json
import os
import re
import shutil
import socket
import subprocess
import sys
import time
from collections.abc import Collection, Iterator, Sequence
from pathlib import Path
from typing import Any
from urllib.parse import quote

from app.config import Settings
from app.migration import (
    CODE_MIGRATION_FAILED,
    MigrationError,
    run_alembic_upgrade,
)

_EMBEDDED_MODULE = "embedded_postgres"

_EMBEDDED_SUPERUSER = "postgres"

BUNDLED_PG_BIN_DIR = Path(__file__).resolve().parents[2] / "bin" / "pg" / "bin"

_EMBEDDED_ENTRYPOINTS = (
    "get_server",
    "PostgresServer",
    "create_server",
    "start_postgres",
    "EmbeddedPostgres",
    "PgServer",
    "Postgres",
    "Server",
)

_PATH_PARAMS = ("pgdata", "data_dir", "datadir", "pg_data", "db_dir", "path", "directory")

_TCP_DSN = re.compile(r"^postgres(?:ql)?://[^/?#]*@(?P<host>[^:/?#@]+):(?P<port>\d+)/")

_IDENTIFIER = re.compile(r"[A-Za-z_][A-Za-z0-9_]*")

PORT_ATTEMPTS = 3

PORT_CONFLICT_PATTERNS = (
    "address already in use",
    "address in use",
    "eaddrinuse",
    "only one usage of each socket address",
    "port is already allocated",
    "could not bind",
    "failed to bind",
    "cannot bind",
    "bind failed",
    "another server might be running",
    "port already in use",
)


def is_port_conflict(text: object) -> bool:
    value = str(text or "").lower()
    if not value:
        return False
    return any(pattern in value for pattern in PORT_CONFLICT_PATTERNS)

PG_SUGGESTIONS = (
    "给一个现成实例：set POSTGRES_DSN=postgresql://user:pwd@127.0.0.1:5432/chiron",
    "装 PostgreSQL 16+ 并指向其 bin 目录：set CHIRON_LOCAL_PG_BIN_DIR=C:\\Program Files\\PostgreSQL\\16\\bin",
    "用容器（CI/本机均可）：docker run --rm -e POSTGRES_PASSWORD=chiron -p 55432:5432 postgres:16",
    "只想先跑通 Redis/HTTP 骨架：CHIRON_LOCAL_PG_ENABLED=false（/readyz 会报 pg=false）",
)


class PostgresUnavailable(RuntimeError):  # noqa: N818 —— 名字表达“不可用”而非“错误”

    def __init__(self, attempts: Sequence[str], probes: dict[str, Any] | None = None) -> None:
        self.attempts = list(attempts)
        self.probes: dict[str, Any] = dict(probes or {})
        lines = ["embedded PostgreSQL 不可用，以下每条路都失败了："]
        lines.extend(f"  - {item}" for item in self.attempts)
        lines.append("可执行建议：")
        lines.extend(f"  - {item}" for item in PG_SUGGESTIONS)
        super().__init__("\n".join(lines))


def _indent(text: str, prefix: str = "    ") -> str:
    return "\n".join(prefix + line for line in text.splitlines())


def _brief(value: Any) -> str:
    return str(value) if isinstance(value, Path) else repr(value)


def _is_bundled_binary(obj: Any) -> bool:
    return getattr(obj, "__module__", "").endswith("._commands")


def _public_names(module: Any) -> list[str]:
    return sorted(name for name in dir(module) if not name.startswith("_"))


def probe_embedded_api(module: Any) -> dict[str, Any]:
    names = _public_names(module)
    signatures: dict[str, str] = {}
    bundled: list[str] = []
    for name in names:
        obj = getattr(module, name, None)
        if inspect.ismodule(obj) or not callable(obj):
            continue
        if _is_bundled_binary(obj):
            bundled.append(name)
            continue
        try:
            signature = inspect.signature(obj)
        except (TypeError, ValueError) as exc:
            signatures[name] = f"{name}(<签名不可用：{type(exc).__name__}>）"
            continue
        first = next(iter(signature.parameters), "")
        if name in _EMBEDDED_ENTRYPOINTS or first.lower() in _PATH_PARAMS:
            signatures[name] = f"{name}{signature}"
    version = ""
    with contextlib.suppress(Exception):
        from importlib.metadata import version as _dist_version

        version = _dist_version("embedded-postgres")
    return {
        "module": str(getattr(module, "__file__", "") or ""),
        "version": version,
        "dir": names,
        "bundled_binaries": bundled,
        "signatures": signatures,
        "entry": "",
        "call": "",
        "error": "",
    }


def format_probe(report: dict[str, Any]) -> str:
    lines = [
        "embedded_postgres 探测：module={} version={}".format(
            report.get("module") or "<未知>", report.get("version") or "<未知>"
        )
    ]
    names = report.get("dir") or []
    lines.append(f"实测 dir()（{len(names)} 项）= " + ", ".join(names))
    signatures = report.get("signatures") or {}
    if signatures:
        lines.extend(f"候选入口签名 {signature}" for signature in signatures.values())
    else:
        lines.append("候选入口签名 <一个都没有>")
    bundled = report.get("bundled_binaries") or []
    if bundled:
        lines.append(f"（其中 {len(bundled)} 个是包内二进制包装函数，已排除：{', '.join(bundled)}）")
    if report.get("entry"):
        lines.append(f"选中的入口：{report['entry']}")
    if report.get("call"):
        lines.append(f"实际调用：{report['call']}")
    if report.get("error"):
        lines.append(f"真实异常：{report['error']}")
    return "\n".join(lines)


def resolve_embedded_entry(module: Any) -> tuple[str, Any]:
    for name in _EMBEDDED_ENTRYPOINTS:
        obj = getattr(module, name, None)
        if obj is None or inspect.ismodule(obj) or not callable(obj) or _is_bundled_binary(obj):
            continue
        return name, obj

    for name in _public_names(module):
        obj = getattr(module, name, None)
        if obj is None or inspect.ismodule(obj) or not callable(obj) or _is_bundled_binary(obj):
            continue
        try:
            params = list(inspect.signature(obj).parameters)
        except (TypeError, ValueError):
            continue
        if params and params[0].lower() in _PATH_PARAMS:
            return name, obj
    raise RuntimeError(
        "embedded_postgres 未暴露可识别的启动入口"
        "（既没有 get_server/PostgresServer，也没有首参为数据目录的公有可调用对象）"
    )


def _tcp_endpoint(dsn: str) -> tuple[str, int] | None:
    match = _TCP_DSN.match(dsn)
    if match is None:
        return None
    return match.group("host"), int(match.group("port"))


def _dsn_from_postmaster(info: Any, database: str) -> str:
    socket_dir = getattr(info, "socket_dir", None)
    port = getattr(info, "port", None)
    host = getattr(info, "hostname", None) or "127.0.0.1"
    if socket_dir:
        return f"postgresql://{_EMBEDDED_SUPERUSER}:@/{quote(database, safe='')}?host={socket_dir}"
    if port:
        return build_dsn(_EMBEDDED_SUPERUSER, "", str(host), int(port), database)
    return ""


def mask_dsn(dsn: str) -> str:
    if not dsn or "@" not in dsn:
        return dsn or ""
    scheme, _, rest = dsn.partition("://")
    userinfo, _, host = rest.rpartition("@")
    user = userinfo.split(":", 1)[0]
    return f"{scheme}://{user}:***@{host}"


def build_dsn(user: str, password: str, host: str, port: int, database: str) -> str:
    return (
        f"postgresql://{quote(user, safe='')}:{quote(password, safe='')}"
        f"@{host}:{port}/{quote(database, safe='')}"
    )


def replace_database(dsn: str, database: str) -> str:
    base, sep, query = dsn.partition("?")
    head, _, _tail = base.rpartition("/")
    return f"{head}/{quote(database, safe='')}{sep}{query}"


def database_of(dsn: str) -> str:
    return dsn.partition("?")[0].rpartition("/")[2]


def find_free_port(host: str = "127.0.0.1", *, exclude: Collection[int] = ()) -> int:
    blocked = {int(port) for port in exclude}
    port = 0
    for _ in range(20):
        with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
            sock.bind((host, 0))
            port = int(sock.getsockname()[1])
        if port not in blocked:
            return port
    return port


def wait_for_port(host: str, port: int, timeout: float = 60.0) -> bool:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
            sock.settimeout(0.5)
            try:
                sock.connect((host, port))
                return True
            except OSError:
                time.sleep(0.1)
    return False


def _port_open(host: str, port: int) -> bool:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.settimeout(0.5)
        try:
            sock.connect((host, port))
            return True
        except OSError:
            return False


EMBEDDED_STOP_WAIT_S = 15.0


def wait_for_stopped(host: str, port: int, timeout: float = EMBEDDED_STOP_WAIT_S) -> bool:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if not _port_open(host, port):
            return True
        time.sleep(0.25)
    return not _port_open(host, port)


_HANDLE_HOLDER_PREFIX = "python"

HANDLE_PID_LIVE = "live"
HANDLE_PID_RECYCLED = "recycled"
HANDLE_PID_DEAD = "dead"


def _handle_pid_state(pid: int) -> tuple[str, str]:
    if pid <= 0:
        return HANDLE_PID_DEAD, ""
    try:
        import psutil
    except ImportError:
        return HANDLE_PID_LIVE, ""
    try:
        raw = psutil.Process(pid).name() or ""
    except psutil.NoSuchProcess:
        return HANDLE_PID_DEAD, ""
    except (psutil.AccessDenied, psutil.ZombieProcess, OSError, ValueError):
        return HANDLE_PID_LIVE, ""
    if not raw:
        return HANDLE_PID_LIVE, ""
    if raw.lower().startswith(_HANDLE_HOLDER_PREFIX):
        return HANDLE_PID_LIVE, raw
    return HANDLE_PID_RECYCLED, raw


EMBEDDED_HANDLE_PIDS_FILE = ".handle_pids.json"


def _read_handle_pids(path: Path) -> list[int]:
    try:
        raw = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError, TypeError):
        return []
    if not isinstance(raw, list):
        return []
    return [item for item in raw if isinstance(item, int)]


def _write_handle_pids(path: Path, pids: Sequence[int]) -> None:
    with contextlib.suppress(OSError):
        path.write_text(json.dumps(list(pids)), encoding="utf-8")


def _stop_report(notes: list[str], message: str) -> None:
    notes.append(f"pg 收尾：{message}")
    with contextlib.suppress(OSError):
        print(f"[pg] {message}", file=sys.stderr, flush=True)


def _embedded_binary_dir(module: Any) -> Path | None:
    try:
        root = Path(str(module.__file__)).parent
    except (AttributeError, TypeError):
        return None
    candidate = root / "pginstall" / "bin"
    return candidate if candidate.is_dir() else None


def _is_pg_ctl_wait_timeout(exc: BaseException) -> bool:
    text = str(exc)
    return "TimeoutExpired" in text and "pg_ctl" in text


_POSTMASTER_STATUS_VALUES = ("starting", "ready")


def _read_postmaster_file(data_dir: Path) -> tuple[int, str]:
    try:
        raw = (data_dir / "postmaster.pid").read_text(encoding="utf-8", errors="replace")
    except OSError:
        return 0, ""
    lines = [line.strip() for line in raw.splitlines()]
    port = int(lines[3]) if len(lines) >= 4 and lines[3].isdigit() else 0
    status = next((line for line in reversed(lines) if line in _POSTMASTER_STATUS_VALUES), "")
    return port, status


@contextlib.contextmanager
def _dotenv_noop() -> Iterator[None]:
    try:
        import dotenv
    except ImportError:
        yield
        return
    original = dotenv.load_dotenv
    dotenv.load_dotenv = lambda *args, **kwargs: False  # type: ignore[assignment]
    try:
        yield
    finally:
        dotenv.load_dotenv = original  # type: ignore[assignment]


def run_sql(dsn: str, sql: str, params: Sequence[Any] | None = None) -> list[tuple]:
    import psycopg2

    conn = psycopg2.connect(dsn, connect_timeout=10)
    try:
        conn.autocommit = True
        with conn.cursor() as cur:
            cur.execute(sql, params)
            if cur.description is None:
                return []
            return list(cur.fetchall())
    finally:
        conn.close()


class PostgresServer:

    def __init__(self, settings: Settings) -> None:
        self.settings = settings
        self.data_dir: Path = settings.pg_data_dir
        self._backend = "none"
        self._dsn = settings.postgres_dsn or ""
        self._started = False
        self._stop_hook: Any = None
        self.attempts: list[str] = []
        self.notes: list[str] = []
        self.embedded_probe: dict[str, Any] = {}
        self._actual_host = ""
        self._actual_port = 0
        self._failed_ports: set[int] = set()

    @property
    def backend(self) -> str:
        return self._backend

    @property
    def dsn(self) -> str:
        return self._dsn

    @property
    def safe_dsn(self) -> str:
        return mask_dsn(self._dsn)

    @property
    def port(self) -> int:
        return self._actual_port

    def start(self) -> str:
        if self._started and self._dsn:
            return self._dsn

        if self.settings.postgres_dsn:
            self._backend = "external"
            self._dsn = self.settings.postgres_dsn
            self._prepare(self._dsn, strict=False)
            self._record_endpoint(self._dsn)
            self._started = True
            return self._dsn

        errors: list[str] = []
        self.notes = []
        for name, starter in (
            ("embedded-pack", self._start_embedded_pack),
            ("binaries", self._start_binaries),
        ):
            dsn, backend_errors = self._start_with_port_retry(name, starter)
            errors.extend(backend_errors)
            if dsn is None:
                continue
            self._backend = name
            self._dsn = dsn
            self._started = True
            self.attempts = []
            return dsn

        self.attempts = errors
        raise PostgresUnavailable(errors, self.embedded_probe)

    def _start_with_port_retry(self, name: str, starter: Any) -> tuple[str | None, list[str]]:
        errors: list[str] = []
        for attempt in range(1, PORT_ATTEMPTS + 1):
            try:
                return starter(), errors
            except Exception as exc:  # noqa: BLE001 —— 逐条记录真实错误，再决定重不重试
                self._teardown()
                conflict = is_port_conflict(exc)
                message = f"{name}: {type(exc).__name__}: {_indent(str(exc), '      ').lstrip()}"
                if conflict:
                    message = f"{message}（第 {attempt}/{PORT_ATTEMPTS} 次尝试）"
                errors.append(message)
                if not conflict:
                    break
                self.notes.append(
                    f"{name} 第 {attempt} 次起步失败像端口冲突，已换端口重试（共 {PORT_ATTEMPTS} 次）"
                )
        return None, errors

    def stop(self) -> None:
        if self._backend == "external":
            self._started = False
            return
        self._teardown()
        self._started = False

    def _teardown(self) -> None:
        hook = self._stop_hook
        self._stop_hook = None
        if hook is None:
            return
        try:
            hook()
        except Exception as exc:  # noqa: BLE001 —— 收尾异常吞掉就等于谎报"停过了"
            _stop_report(self.notes, f"停止入口抛了：{type(exc).__name__}: {exc}")

    def _embedded_stop_hook(self, module: Any, stop_hook: Any) -> Any:

        def stop() -> None:
            registry = self.data_dir / EMBEDDED_HANDLE_PIDS_FILE
            mine = os.getpid()
            others = [pid for pid in _read_handle_pids(registry) if pid != mine]
            states = {pid: _handle_pid_state(pid) for pid in others}
            live = [pid for pid, (state, _) in states.items() if state == HANDLE_PID_LIVE]
            dead = [pid for pid, (state, _) in states.items() if state == HANDLE_PID_DEAD]
            hijacked = [
                f"{pid}->{name}"
                for pid, (state, name) in states.items()
                if state == HANDLE_PID_RECYCLED
            ]
            stale = [pid for pid, (state, _) in states.items() if state != HANDLE_PID_LIVE]
            if stale:
                _write_handle_pids(registry, [mine, *live])
                _stop_report(
                    self.notes,
                    f"句柄登记表已裁掉 {len(stale)} 条（已退出 {dead}，PID 被别的进程复用 {hijacked}）："
                    f"留着会让 cleanup() 误判'还有别人在用'而不停服务器",
                )
            stop_hook()
            if live:
                _stop_report(self.notes, f"仍有存活句柄 {live}，保留服务器不越权")
                return
            self._confirm_embedded_stopped(module)

        return stop

    def _confirm_embedded_stopped(self, module: Any) -> None:
        if not self._actual_port:
            _stop_report(self.notes, "该后端没有 TCP 端口（unix socket），无法验证服务器已停")
            return
        host = self._actual_host or "127.0.0.1"
        if wait_for_stopped(host, self._actual_port, timeout=EMBEDDED_STOP_WAIT_S):
            _stop_report(self.notes, f"postmaster 已停止（端口 {self._actual_port} 不再监听）")
            return
        _stop_report(self.notes, f"cleanup() 后端口 {self._actual_port} 仍在监听：走 pg_ctl 兜底")
        self._stop_by_pg_ctl(module, host)

    def _stop_by_pg_ctl(self, module: Any, host: str) -> bool:
        pg_ctl: str | None = None
        binary_dir = _embedded_binary_dir(module)
        if binary_dir is not None:
            candidate = binary_dir / ("pg_ctl.exe" if os.name == "nt" else "pg_ctl")
            if candidate.is_file():
                pg_ctl = str(candidate)
        if pg_ctl is None:
            pg_ctl = self._find_binary("pg_ctl")
        if pg_ctl is None:
            _stop_report(self.notes, f"找不到 pg_ctl：端口 {self._actual_port} 上的进程可能未被回收")
            return False
        cmd = [pg_ctl, "-D", str(self.data_dir), "-m", "fast", "-w", "-t", "30", "stop"]
        try:
            self._run(cmd, timeout=60, what="pg_ctl stop（收尾兜底）", check=False, capture=False)
        except Exception as exc:  # noqa: BLE001 —— 兜底失败也要留下结论，不是留个孤儿
            _stop_report(self.notes, f"pg_ctl stop 失败：{type(exc).__name__}: {exc}")
            return False
        if _port_open(host, self._actual_port):
            _stop_report(self.notes, f"pg_ctl 兜底后端口 {self._actual_port} 仍在监听：进程未被回收")
            return False
        _stop_report(self.notes, f"pg_ctl 兜底成功：端口 {self._actual_port} 已释放")
        return True

    def _start_embedded_pack(self) -> str:
        report: dict[str, Any] = {}
        self.embedded_probe = report
        try:
            try:
                module = importlib.import_module(_EMBEDDED_MODULE)
            except ImportError as exc:
                report["error"] = f"{type(exc).__name__}: {exc}"
                raise RuntimeError(
                    f"{exc}（装包：pip install 'embedded-postgres>=18.6.3,<19'）"
                ) from exc

            report.update(probe_embedded_api(module))
            entry_name, entry = resolve_embedded_entry(module)
            report["entry"] = entry_name

            self.data_dir.parent.mkdir(parents=True, exist_ok=True)
            self.data_dir.mkdir(parents=True, exist_ok=True)

            self._clear_stale_postmaster(report)

            handle, call_desc = self._call_entry_resilient(entry, entry_name, report)
            report["call"] = call_desc
            self._ensure_handle_running(handle)
            dsn = self._handle_dsn(handle, report)
            report["dsn"] = mask_dsn(dsn)
        except Exception as exc:  # noqa: BLE001 —— 探测结果必须和真实异常一起上去
            if not report.get("error"):
                report["error"] = f"{type(exc).__name__}: {exc}"
            detail = format_probe(report)
            message = str(exc)
            raise RuntimeError(message if detail in message else f"{exc}\n{detail}") from exc

        stop_hook = self._handle_stop_hook(handle)
        if stop_hook is None:
            raise RuntimeError(
                "embedded_postgres 返回的句柄没有任何停止入口（cleanup/stop/close/__exit__），"
                f"无法管理其生命周期；dir(handle) = {_public_names(handle)}\n{format_probe(report)}"
            )
        self._stop_hook = self._embedded_stop_hook(module, stop_hook)

        self.notes.extend(self._embedded_notes(dsn))
        endpoint = _tcp_endpoint(dsn)
        self._record_endpoint(dsn)
        self._prepare(dsn, strict=True, endpoint=endpoint)
        return dsn

    def _clear_stale_postmaster(self, report: dict[str, Any]) -> None:
        lock = self.data_dir / "postmaster.pid"
        if not lock.exists():
            return
        try:
            first = lock.read_text(encoding="utf-8", errors="replace").splitlines()
            pid = int(first[0].strip()) if first else 0
        except (OSError, ValueError):
            pid = 0
        if pid <= 0:
            report["stale_pid"] = "postmaster.pid 读不出 pid，未处理"
            return
        alive = False
        try:
            import psutil

            if psutil.pid_exists(pid):
                proc = psutil.Process(pid)
                alive = "postgres" in (proc.name() or "").lower()
        except Exception:  # noqa: BLE001 —— 缺 psutil/权限不足一律按"活着"处理，宁可不删
            alive = True
        if alive:
            raise RuntimeError(
                f"数据目录被占用：postmaster.pid 记录的 PID {pid} 仍在运行（{self.data_dir}）。"
                "请先结束该 postgres 进程，或在设置里换一个本地数据目录。"
            )
        try:
            lock.unlink()
            report["stale_pid"] = f"已清理陈旧 postmaster.pid（PID {pid} 已退出）"
            self.notes.append(f"清理陈旧 postmaster.pid：PID {pid} 已退出")
        except OSError as exc:
            report["stale_pid"] = f"清理陈旧 postmaster.pid 失败：{exc}"

    def _call_entry_resilient(
        self, entry: Any, entry_name: str, report: dict[str, Any]
    ) -> tuple[Any, str]:
        try:
            return self._call_entry(entry, entry_name)
        except RuntimeError as exc:
            if not _is_pg_ctl_wait_timeout(exc):
                raise
            waited, detail = self._await_postmaster_ready(timeout=self.settings.pg_start_timeout)
            report["recovery"] = f"pg_ctl 等待超时后仍在恢复：{detail}"
            if not waited:
                raise RuntimeError(
                    f"{exc}\n（等它恢复完也没就绪：{detail}，上限 {self.settings.pg_start_timeout:.0f}s）"
                ) from exc
            self.notes.append(f"上游 pg_ctl 只等 10s，本次恢复更久（{detail}）：就绪后重试一次")
            return self._call_entry(entry, entry_name)

    def _await_postmaster_ready(self, timeout: float) -> tuple[bool, str]:
        deadline = time.monotonic() + timeout
        port, status = 0, ""
        while True:
            port, status = _read_postmaster_file(self.data_dir)
            if port and status == "ready" and _port_open("127.0.0.1", port):
                return True, f"port={port} status={status}"
            if time.monotonic() >= deadline:
                return False, f"port={port or '未知'} status={status or '未知'}"
            time.sleep(0.5)

    def _call_entry(self, entry: Any, entry_name: str) -> tuple[Any, str]:
        pgdata = self.data_dir
        extra: dict[str, Any] = {}
        named: dict[str, Any] | None = None
        try:
            params = inspect.signature(entry).parameters
        except (TypeError, ValueError):
            params = {}  # type: ignore[assignment]
        for name in _PATH_PARAMS:
            if name in params:
                named = {name: pgdata}
                break
        if "cleanup_mode" in params:
            extra["cleanup_mode"] = "stop"

        variants: list[tuple[dict[str, Any], tuple[Any, ...]]] = []
        if named is not None:
            variants.append(({**named, **extra}, ()))
        variants.append((dict(extra), (pgdata,)))
        variants.append((dict(extra), (str(pgdata),)))
        variants.extend(self._legacy_embedded_variants())

        errors: list[str] = []
        for kwargs, args in variants:
            shape = (
                f"{entry_name}("
                + ", ".join([f"{key}={_brief(value)}" for key, value in kwargs.items()] + [_brief(a) for a in args])
                + ")"
            )
            try:
                return entry(*args, **kwargs), shape
            except TypeError as exc:
                errors.append(f"{shape} → TypeError: {exc}")
            except Exception as exc:  # noqa: BLE001 —— 形态对了、但服务器真的起不来
                raise RuntimeError(f"{type(exc).__name__}: {exc}（调用形态 {shape}）") from exc
        raise RuntimeError("embedded_postgres 入口调用全部失败：\n    " + "\n    ".join(errors))

    def _legacy_embedded_variants(self) -> list[tuple[dict[str, Any], tuple[Any, ...]]]:
        port = self._pick_port()
        full: dict[str, Any] = {
            "pgdata": str(self.data_dir),
            "data_dir": str(self.data_dir),
            "port": port,
            "user": self.settings.pg_user,
            "username": self.settings.pg_user,
            "password": self.settings.pg_password,
            "database": self.settings.pg_database,
            "dbname": self.settings.pg_database,
        }
        drops = (
            (),
            ("database", "dbname"),
            ("database", "dbname", "username", "user", "password"),
            ("database", "dbname", "username", "user", "password", "port"),
            ("database", "dbname", "username", "user", "password", "port", "data_dir"),
        )
        variants: list[tuple[dict[str, Any], tuple[Any, ...]]] = [
            ({key: value for key, value in full.items() if key not in drop}, ()) for drop in drops
        ]
        variants.append(({}, ()))
        return variants

    def _ensure_handle_running(self, handle: Any) -> None:
        get_pid = getattr(handle, "get_pid", None)
        if callable(get_pid):
            with contextlib.suppress(Exception):
                if get_pid():
                    return
        for name in ("ensure_pgdata_inited", "ensure_postgres_running"):
            step = getattr(handle, name, None)
            if callable(step):
                step()

    def _handle_dsn(self, handle: Any, report: dict[str, Any]) -> str:
        database = self.settings.pg_database
        get_uri = getattr(handle, "get_uri", None)
        if callable(get_uri):
            for args, kwargs in (((), {"database": database}), ((database,), {}), ((), {})):
                try:
                    uri = get_uri(*args, **kwargs)
                except TypeError:
                    continue
                if not isinstance(uri, str) or not uri.startswith("postgres"):
                    raise RuntimeError(f"handle.get_uri() 返回的不是 PG 连接串：{uri!r}")
                report["dsn_source"] = "get_uri"
                return uri

        info = None
        get_info = getattr(handle, "get_postmaster_info", None)
        if callable(get_info):
            info = get_info()
        if info is not None:
            dsn = _dsn_from_postmaster(info, database)
            if dsn:
                report["dsn_source"] = "postmaster.pid"
                return dsn
        raise RuntimeError(
            "embedded_postgres 句柄既没有 get_uri()，也读不到 postmaster 信息；"
            f"dir(handle) = {_public_names(handle)}"
        )

    @staticmethod
    def _handle_stop_hook(handle: Any) -> Any:
        for name in ("cleanup", "stop", "close", "shutdown"):
            hook = getattr(handle, name, None)
            if callable(hook):
                return hook
        if callable(getattr(handle, "__exit__", None)):
            return lambda: handle.__exit__(None, None, None)
        return None

    def _embedded_notes(self, dsn: str) -> list[str]:
        notes: list[str] = []
        user = dsn.split("://", 1)[-1].split(":", 1)[0] or "?"
        if user != self.settings.pg_user:
            notes.append(
                f"embedded-pack 固定用 `{user}`（initdb --auth=trust，仅 loopback/socket）连接，"
                f"pg_user={self.settings.pg_user} 在该后端下不生效"
            )
        endpoint = _tcp_endpoint(dsn)
        if endpoint is None:
            notes.append("embedded-pack 在该平台用 unix socket（DSN 里是 ?host=<目录>），没有 TCP 端口")
        elif self.settings.pg_port and endpoint[1] != self.settings.pg_port:
            notes.append(
                f"embedded-pack 自己挑空闲端口（实测 {endpoint[1]}），pg_port={self.settings.pg_port} 不生效"
            )
        return notes

    def _start_binaries(self) -> str:
        initdb = self._find_binary("initdb")
        pg_ctl = self._find_binary("pg_ctl")
        if initdb is None or pg_ctl is None:
            raise RuntimeError(
                "PATH 上找不到 initdb/pg_ctl（可用 CHIRON_LOCAL_PG_BIN_DIR 指定 PostgreSQL bin 目录）"
            )

        port = self._pick_port()
        if not (self.data_dir / "PG_VERSION").exists():
            self.data_dir.parent.mkdir(parents=True, exist_ok=True)
            cmd = [
                initdb,
                "-D",
                str(self.data_dir),
                "-U",
                self.settings.pg_user,
                "--auth=trust",
                "-E",
                "UTF8",
            ]
            self._run(cmd, timeout=self.settings.pg_start_timeout, what="initdb")

        self.settings.pg_log_file.parent.mkdir(parents=True, exist_ok=True)
        options = f"-p {port} -c listen_addresses=127.0.0.1"
        cmd = [
            pg_ctl,
            "-D",
            str(self.data_dir),
            "-l",
            str(self.settings.pg_log_file),
            "-o",
            options,
            "-W",
            "start",
        ]
        try:
            self._run(cmd, timeout=30, what="pg_ctl start", capture=False)
            dsn = build_dsn(
                self.settings.pg_user,
                self.settings.pg_password,
                "127.0.0.1",
                port,
                self.settings.pg_database,
            )
            self._stop_hook = lambda: self._stop_binaries(pg_ctl)
            self._prepare(dsn, strict=True, endpoint=("127.0.0.1", port))
        except Exception:
            self._stop_hook = None
            self._stop_binaries(pg_ctl)
            self._failed_ports.add(port)
            raise
        self._record_endpoint(dsn)
        return dsn

    def _stop_binaries(self, pg_ctl: str) -> None:
        cmd = [pg_ctl, "-D", str(self.data_dir), "-m", "fast", "-w", "-t", "30", "stop"]
        self._run(cmd, timeout=60, what="pg_ctl stop", check=False, capture=False)

    def _find_binary(self, name: str) -> str | None:
        suffix = ".exe" if os.name == "nt" else ""
        if self.settings.pg_bin_dir:
            candidate = Path(self.settings.pg_bin_dir) / f"{name}{suffix}"
            if candidate.exists():
                return str(candidate)
        bundled = BUNDLED_PG_BIN_DIR / f"{name}{suffix}"
        if bundled.is_file():
            return str(bundled)
        return shutil.which(name)

    def _pick_port(self) -> int:
        requested = int(self.settings.pg_port or 0)
        if requested and requested not in self._failed_ports:
            return requested
        if requested:
            self.notes.append(f"pg_port={requested} 已被占用或起步失败，改用内核分配的空闲端口（不写死端口）")
        return find_free_port(exclude=self._failed_ports)

    def _record_endpoint(self, dsn: str) -> None:
        endpoint = _tcp_endpoint(dsn)
        if endpoint is None:
            self._actual_host, self._actual_port = "", 0
            return
        self._actual_host, self._actual_port = endpoint

    def _run(
        self,
        cmd: Sequence[str],
        timeout: float,
        what: str,
        check: bool = True,
        capture: bool = True,
    ) -> str:
        kwargs: dict[str, Any] = {"timeout": timeout, "check": False}
        if capture:
            kwargs.update(capture_output=True, text=True)
        else:
            kwargs.update(stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            proc = subprocess.run(  # noqa: S603 —— 命令与参数都是本进程拼的，无用户输入拼接
                list(cmd),
                **kwargs,
            )
        except FileNotFoundError as exc:
            raise RuntimeError(f"{what}: 可执行文件不存在（{cmd[0]}）") from exc
        except subprocess.TimeoutExpired as exc:
            raise RuntimeError(f"{what}: 超过 {timeout:.0f}s 未返回") from exc
        if check and proc.returncode != 0:
            detail = (proc.stderr or proc.stdout or "").strip()
            raise RuntimeError(f"{what} 退出码 {proc.returncode}: {detail[-2000:]}")
        return proc.stdout or ""

    def _prepare(self, dsn: str, strict: bool, endpoint: tuple[str, int] | None = None) -> None:
        if endpoint is not None:
            host, port = endpoint
            if not wait_for_port(host, port, timeout=self.settings.pg_start_timeout):
                raise RuntimeError(f"等待 {host}:{port} 可连接超时（见 {self.settings.pg_log_file}）")

        deadline = time.monotonic() + (self.settings.pg_start_timeout if strict else 0.0)
        last_error: Exception | None = None
        while True:
            try:
                run_sql(replace_database(dsn, "postgres"), "SELECT 1")
                break
            except Exception as exc:  # noqa: BLE001 —— 起库过程中连接失败是常态
                last_error = exc
                if time.monotonic() >= deadline:
                    raise RuntimeError(
                        f"实例不接受 SQL 连接：{type(last_error).__name__}: {last_error}"
                    ) from last_error
                time.sleep(0.2)

        database = database_of(dsn)
        if not _IDENTIFIER.fullmatch(database):
            raise RuntimeError(f"库名只允许 [A-Za-z_][A-Za-z0-9_]*：{database!r}")
        try:
            existing = run_sql(
                replace_database(dsn, "postgres"),
                "SELECT 1 FROM pg_database WHERE datname = %s",
                (database,),
            )
            if not existing:
                run_sql(replace_database(dsn, "postgres"), f'CREATE DATABASE "{database}"')
        except Exception as exc:  # noqa: BLE001
            if strict:
                raise RuntimeError(f"建库 {database} 失败：{type(exc).__name__}: {exc}") from exc

    def migrate(self, dsn: str | None = None) -> dict[str, Any]:
        target = dsn or self._dsn
        if not target:
            raise MigrationError(CODE_MIGRATION_FAILED, "迁移前必须先 start()（没有 DSN）")

        result = run_alembic_upgrade(self.settings, target)

        revision = self.current_revision(target)
        if not revision:
            raise MigrationError(
                CODE_MIGRATION_FAILED,
                "迁移后读不到 alembic_version —— 迁移很可能落到了别的库"
                "（检查是否有 .env 覆盖了 DATABASE_DSN）",
                log_path=str(result.get("log") or ""),
            )
        return {**result, "revision": revision}

    def current_revision(self, dsn: str | None = None) -> str | None:
        target = dsn or self._dsn
        if not target:
            return None
        try:
            rows = run_sql(target, "SELECT version_num FROM alembic_version")
        except Exception:  # noqa: BLE001 —— 没有这张表就是没迁移过
            return None
        return str(rows[0][0]) if rows else None

    def health(self) -> dict[str, Any]:
        result: dict[str, Any] = {
            "ok": False,
            "backend": self._backend,
            "dsn": self.safe_dsn,
            "server_version": "",
            "database": "",
            "error": "",
        }
        if not self._dsn:
            result["error"] = "未启动"
            return result
        try:
            rows = run_sql(
                self._dsn,
                "SELECT current_setting('server_version'), current_database()",
            )
        except Exception as exc:  # noqa: BLE001
            result["error"] = f"{type(exc).__name__}: {exc}"
            return result
        if rows:
            result["server_version"] = str(rows[0][0])
            result["database"] = str(rows[0][1])
        result["ok"] = True
        return result

    async def health_async(self, timeout: float = 5.0) -> dict[str, Any]:
        result: dict[str, Any] = {
            "ok": False,
            "backend": self._backend,
            "dsn": self.safe_dsn,
            "server_version": "",
            "database": "",
            "error": "",
        }
        if not self._dsn:
            result["error"] = "未启动"
            return result
        try:
            import asyncpg

            conn = await asyncpg.connect(dsn=self._dsn, timeout=timeout)
        except Exception as exc:  # noqa: BLE001
            result["error"] = f"{type(exc).__name__}: {exc}"
            return result
        try:
            row = await conn.fetchrow(
                "SELECT current_setting('server_version') AS version, current_database() AS database"
            )
            if row is not None:
                result["server_version"] = str(row["version"])
                result["database"] = str(row["database"])
            result["ok"] = True
        except Exception as exc:  # noqa: BLE001
            result["error"] = f"{type(exc).__name__}: {exc}"
        finally:
            await conn.close()
        return result
