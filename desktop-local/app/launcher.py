from __future__ import annotations

import argparse
import asyncio
import contextlib
import json
import os
import signal
import sys
import threading
import time
from collections.abc import Sequence
from pathlib import Path
from typing import Any

from app import __version__
from app.config import Settings
from app.storage.pg import PostgresServer
from app.storage.redis import RedisServer

READY_EVENT = "launcher-ready"
ERROR_EVENT = "launcher-error"


def _emit(payload: dict[str, Any]) -> None:
    print(json.dumps(payload, ensure_ascii=False), flush=True)


def error_payload(exc: BaseException) -> dict[str, Any]:
    payload: dict[str, Any] = {"event": ERROR_EVENT, "error": f"{type(exc).__name__}: {exc}"}
    code = getattr(exc, "code", "")
    if isinstance(code, str) and code:
        payload["code"] = code
    log_path = getattr(exc, "log_path", "")
    if isinstance(log_path, str) and log_path:
        payload["log"] = log_path
    return payload


COMPONENT_ACTIONS = ("status", "install", "remove")


def _run_component_command(action: str, name: str | None, settings: Any) -> int:
    from app.components import (
        COMPONENT_NAMES,
        ComponentError,
        ComponentManager,
    )

    manager = ComponentManager(settings)
    try:
        if action == "status":
            payload: dict[str, Any] = {
                "event": "components",
                "source": manager.source_summary(),
                "components": manager.list(),
            }
        else:
            if not name:
                raise ComponentError(
                    f"{action} 需要 --name（可选：{' / '.join(COMPONENT_NAMES)}）"
                )
            payload = {
                "event": "component",
                "action": action,
                "component": getattr(manager, action)(name),
            }
    finally:
        manager.stop_all()
    _emit(payload)
    return 0


def _parse_args(argv: Sequence[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(
        prog="chiron-launcher",
        description="Chiron 本地数据栈引导器（embedded PostgreSQL + Redis），就绪后输出连接信息",
    )
    parser.add_argument("--data-dir", default=None, help="数据目录（默认按平台选择）")
    parser.add_argument("--no-pg", action="store_true", help="不启动 embedded PostgreSQL")
    parser.add_argument("--no-redis", action="store_true", help="不启动 Redis")
    parser.add_argument("--no-migrate", action="store_true", help="不跑 alembic upgrade head")
    parser.add_argument(
        "--state-file",
        default=None,
        help="把就绪信息另写一份到该文件（默认不写：连接信息里有密码，只走 stdout）",
    )
    parser.add_argument(
        "--print-and-exit",
        action="store_true",
        help="打印就绪信息后立刻退出并停掉 PG/Redis（只用于自检，不能给网关用）",
    )
    parser.add_argument(
        "command",
        nargs="?",
        default="serve",
        choices=["serve", *COMPONENT_ACTIONS],
        help="serve=引导数据栈（默认）；status=列出组件；install/remove=装卸组件",
    )
    parser.add_argument("--name", default=None, help="组件名（pageindex / langextract）")
    return parser.parse_args(argv)


def settings_from_args(args: argparse.Namespace) -> Settings:
    overrides: dict[str, Any] = {}
    if args.data_dir:
        overrides["data_dir"] = args.data_dir
    if args.no_pg:
        overrides["pg_enabled"] = False
    if args.no_redis:
        overrides["redis_enabled"] = False
    if args.no_migrate:
        overrides["run_migrations"] = False
    return Settings(**overrides)


def build_ready_payload(
    settings: Settings,
    pg: PostgresServer,
    redis: RedisServer,
    startup_ms: float,
    *,
    migration: dict[str, Any] | None = None,
) -> dict[str, Any]:
    redis_addr = f"127.0.0.1:{redis.port}" if redis.port else ""
    return {
        "event": READY_EVENT,
        "pid": os.getpid(),
        "version": __version__,
        "data_dir": str(settings.data_dir),
        "startup_ms": round(startup_ms, 1),
        "pg_dsn": pg.dsn,
        "redis_addr": redis_addr,
        "pg_backend": pg.backend,
        "pg_port": pg.port,
        "pg_safe_dsn": pg.safe_dsn,
        "redis_backend": redis.backend,
        "redis_port": redis.port,
        "redis_lua": redis.lua_supported,
        "migration": migration,
    }


async def bootstrap(settings: Settings) -> tuple[PostgresServer, RedisServer, dict[str, Any]]:
    settings.ensure_dirs()
    started = time.perf_counter()

    pg = PostgresServer(settings)
    redis = RedisServer(settings)
    migration: dict[str, Any] | None = None

    try:
        if settings.pg_enabled:
            await asyncio.to_thread(pg.start)
            if settings.run_migrations:
                migration = await asyncio.to_thread(pg.migrate, pg.dsn)

        if settings.redis_enabled:
            await redis.start()
    except BaseException:
        with contextlib.suppress(Exception):
            await redis.stop()
        with contextlib.suppress(Exception):
            await asyncio.to_thread(pg.stop)
        raise

    payload = build_ready_payload(
        settings, pg, redis, (time.perf_counter() - started) * 1000, migration=migration
    )
    return pg, redis, payload


def _write_state_file(path: str, payload: dict[str, Any]) -> None:
    target = Path(path)
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_text(json.dumps(payload, ensure_ascii=False, indent=2), encoding="utf-8")
    with contextlib.suppress(OSError):
        target.chmod(0o600)


async def run(settings: Settings, *, state_file: str | None, print_and_exit: bool) -> int:
    pg, redis, payload = await bootstrap(settings)

    try:
        _emit(payload)
        if state_file:
            _write_state_file(state_file, payload)

        if print_and_exit:
            return 0

        stop = asyncio.Event()

        loop = asyncio.get_running_loop()
        for sig in (signal.SIGINT, signal.SIGTERM):
            with contextlib.suppress(NotImplementedError, AttributeError, ValueError):
                loop.add_signal_handler(sig, stop.set)

        if not sys.stdin.isatty():
            task = asyncio.create_task(_watch_stdin_eof())
            task.add_done_callback(lambda _t: stop.set())

        await stop.wait()
        return 0
    finally:
        with contextlib.suppress(Exception):
            await redis.stop()
        with contextlib.suppress(Exception):
            await asyncio.to_thread(pg.stop)


async def _watch_stdin_eof() -> None:
    loop = asyncio.get_running_loop()
    eof = asyncio.Event()

    def pump() -> None:
        try:
            sys.stdin.buffer.read()
        except Exception:  # noqa: BLE001 —— stdin 取不到/已关掉：同样按 EOF 处理
            pass
        with contextlib.suppress(RuntimeError):
            loop.call_soon_threadsafe(eof.set)

    threading.Thread(target=pump, name="stdin-eof", daemon=True).start()
    await eof.wait()


def main(argv: Sequence[str] | None = None) -> int:
    args = _parse_args(argv)
    settings = settings_from_args(args)
    try:
        if args.command != "serve":
            return _run_component_command(args.command, args.name, settings)
        return asyncio.run(run(settings, state_file=args.state_file, print_and_exit=args.print_and_exit))
    except KeyboardInterrupt:
        return 0
    except Exception as exc:  # noqa: BLE001 —— 顶层兜底：把原因打成事件，再以非零退出
        _emit(error_payload(exc))
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
