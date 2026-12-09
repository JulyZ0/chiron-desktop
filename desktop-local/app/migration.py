from __future__ import annotations

import os
import subprocess
import sys
import time
from collections.abc import Callable, Sequence
from pathlib import Path
from typing import Any

from app.config import Settings

MIGRATION_TIMEOUT_SECONDS = 300.0

MIGRATION_LOG_NAME = "migration.log"

CODE_TOOL_MISSING = "migration_tool_missing"
CODE_DB_UNREACHABLE = "db_unreachable"
CODE_MIGRATION_FAILED = "migration_failed"

_DB_UNREACHABLE_MARKERS = (
    "could not connect to server",
    "connection refused",
    "connection to server",
    "server closed the connection",
    "could not translate host name",
    "name or service not known",
    "nodename nor servname",
    "password authentication failed",
    "timeout expired",
    "operationalerror",
    "is the server running",
)

_TOOL_MISSING_MARKERS = (
    "no module named alembic",
    "no module named 'alembic'",
    "no module named \"alembic\"",
    "alembic: command not found",
    "不是内部或外部命令",
)

_ALEMBIC_BOOTSTRAP = (
    "import sys\n"
    "try:\n"
    "    import dotenv\n"
    "    dotenv.load_dotenv = lambda *a, **k: False\n"
    "except Exception:\n"
    "    pass\n"
    "from alembic.config import main as _alembic_main\n"
    "sys.exit(_alembic_main(argv=['-c', sys.argv[1], *sys.argv[2:]]))\n"
)


class MigrationError(RuntimeError):

    def __init__(
        self,
        code: str,
        message: str,
        *,
        returncode: int | None = None,
        log_path: str = "",
        output_tail: str = "",
    ) -> None:
        super().__init__(message)
        self.code = code
        self.returncode = returncode
        self.log_path = log_path
        self.output_tail = output_tail


def alembic_target(dsn: str) -> str:
    if dsn.startswith("postgresql://"):
        return "postgresql+psycopg2://" + dsn[len("postgresql://") :]
    return dsn


def classify_failure(output: str) -> str:
    haystack = (output or "").lower()
    if any(marker in haystack for marker in _TOOL_MISSING_MARKERS):
        return CODE_TOOL_MISSING
    if any(marker in haystack for marker in _DB_UNREACHABLE_MARKERS):
        return CODE_DB_UNREACHABLE
    return CODE_MIGRATION_FAILED


def migration_log_path(settings: Settings) -> Path:
    return Path(settings.data_dir) / "logs" / MIGRATION_LOG_NAME


def _write_log(
    settings: Settings,
    *,
    command: Sequence[str],
    cwd: Path,
    returncode: int | None,
    elapsed_ms: float,
    output: str,
) -> str:
    path = migration_log_path(settings)
    header = "\n".join(
        [
            f"===== {time.strftime('%Y-%m-%d %H:%M:%S')} alembic upgrade head =====",
            f"cwd: {cwd}",
            f"command: {' '.join(command)}",
            f"returncode: {returncode}",
            f"elapsed_ms: {elapsed_ms}",
        ]
    )
    try:
        path.parent.mkdir(parents=True, exist_ok=True)
        with path.open("a", encoding="utf-8") as handle:
            handle.write(header + "\n")
            handle.write(output or "")
            if output and not output.endswith("\n"):
                handle.write("\n")
    except OSError:
        return ""
    return str(path)


def build_command(settings: Settings) -> list[str]:
    return [
        settings.python_executable,
        "-c",
        _ALEMBIC_BOOTSTRAP,
        str(settings.alembic_ini),
        "upgrade",
        "head",
    ]


def run_alembic_upgrade(
    settings: Settings,
    dsn: str,
    *,
    timeout: float = MIGRATION_TIMEOUT_SECONDS,
    runner: Callable[..., Any] | None = None,
) -> dict[str, Any]:
    migrations_dir = Path(settings.migrations_dir)
    if not migrations_dir.is_dir():
        raise MigrationError(
            CODE_MIGRATION_FAILED,
            f"找不到迁移目录：{migrations_dir}（检查 MIGRATIONS_DIR / 安装包完整性）",
        )

    target = alembic_target(dsn)
    command = build_command(settings)
    cwd = migrations_dir.parent
    env = {**os.environ, "DATABASE_DSN": target}
    run = runner or subprocess.run
    started = time.perf_counter()

    try:
        proc = run(
            command,
            cwd=str(cwd),
            env=env,
            capture_output=True,
            text=True,
            timeout=timeout,
            check=False,
        )
    except FileNotFoundError as exc:
        raise MigrationError(
            CODE_TOOL_MISSING,
            f"迁移工具缺失：找不到解释器 {command[0]!r}"
            f"（用 CHIRON_LOCAL_PYTHON 指定一个装了 alembic 的 python）",
        ) from exc
    except PermissionError as exc:
        raise MigrationError(
            CODE_TOOL_MISSING,
            f"迁移工具不可执行：{command[0]!r}（{exc}）",
        ) from exc
    except subprocess.TimeoutExpired as exc:
        elapsed_ms = round((time.perf_counter() - started) * 1000, 1)
        output = _decode(exc.stdout) + _decode(exc.stderr)
        log_path = _write_log(
            settings,
            command=command,
            cwd=cwd,
            returncode=None,
            elapsed_ms=elapsed_ms,
            output=output,
        )
        raise MigrationError(
            CODE_MIGRATION_FAILED,
            f"alembic upgrade head 超过 {timeout:.0f}s 未返回（可能是迁移锁等待或脚本卡住，见 {log_path or '日志'}）",
            log_path=log_path,
            output_tail=output[-2000:],
        ) from exc

    elapsed_ms = round((time.perf_counter() - started) * 1000, 1)
    output = f"{getattr(proc, 'stdout', '') or ''}{getattr(proc, 'stderr', '') or ''}"
    log_path = _write_log(
        settings,
        command=command,
        cwd=cwd,
        returncode=getattr(proc, "returncode", None),
        elapsed_ms=elapsed_ms,
        output=output,
    )

    returncode = getattr(proc, "returncode", 1)
    if returncode != 0:
        code = classify_failure(output)
        tail = output.strip()[-2000:]
        raise MigrationError(
            code,
            f"alembic upgrade head 失败（退出码 {returncode}）：{tail or '无输出'}",
            returncode=returncode,
            log_path=log_path,
            output_tail=tail,
        )

    return {
        "ok": True,
        "command": " ".join(command[:1] + ["alembic", "upgrade", "head"]),
        "elapsed_ms": elapsed_ms,
        "migrations_dir": str(migrations_dir),
        "log": log_path,
    }


def _decode(value: Any) -> str:
    if value is None:
        return ""
    if isinstance(value, bytes):
        return value.decode("utf-8", errors="replace")
    return str(value)


def python_hint() -> str:
    return f"{sys.executable} ({sys.version.split()[0]})"
