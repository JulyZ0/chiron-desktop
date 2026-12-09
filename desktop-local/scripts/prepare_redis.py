#!/usr/bin/env python

from __future__ import annotations

import argparse
import asyncio
import shutil
import sys
import tempfile
from pathlib import Path

DESKTOP_LOCAL = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(DESKTOP_LOCAL))

from app.config import Settings  # noqa: E402
from app.storage.redis import (  # noqa: E402
    BUNDLED_REDIS_DIR,
    RedisServer,
    find_redis_binary,
)

EXE_NAME = "redis-server.exe" if sys.platform == "win32" else "redis-server"
EXTRA_GLOBS = ("*.dll", "*.conf")


def _resolve_real_binary(exe: Path) -> Path:
    if sys.platform != "win32":
        return exe
    meta = exe.with_suffix(".shim")
    if not meta.is_file():
        return exe
    for line in meta.read_text(encoding="utf-8", errors="ignore").splitlines():
        key, sep, value = line.partition("=")
        if not sep or key.strip().lower() != "path":
            continue
        target = Path(value.strip().strip('"'))
        if target.is_file():
            return target
    raise SystemExit(
        f"{exe} 是 shim 但无法从 {meta} 解析出真身：请用 --from 直接指定 redis 安装目录"
    )


def _source_dir(explicit: str) -> Path:
    if explicit:
        path = Path(explicit)
        if not path.is_dir():
            raise SystemExit(f"--from 不是目录：{path}")
        if not (path / EXE_NAME).is_file():
            raise SystemExit(f"{path} 里没有 {EXE_NAME}")
        return path

    found: Path | None = None
    which = shutil.which(EXE_NAME)
    if which:
        found = Path(which)
    if found is None:
        candidate = find_redis_binary(Settings(redis_enabled=True))
        if candidate is not None and candidate.parent.resolve() != BUNDLED_REDIS_DIR.resolve():
            found = candidate
    if found is None:
        raise SystemExit(
            f"找不到 {EXE_NAME}：请用 --from 指定 redis 发行版目录，或先安装（brew/scoop/apt）"
        )
    return _resolve_real_binary(found).parent


def install(src: Path, dest: Path) -> list[Path]:
    if src.resolve() == dest.resolve():
        return []
    dest.mkdir(parents=True, exist_ok=True)
    copied: list[Path] = [(shutil.copy2(src / EXE_NAME, dest / EXE_NAME))]
    for pattern in EXTRA_GLOBS:
        for item in sorted(src.glob(pattern)):
            if item.is_file():
                copied.append(shutil.copy2(item, dest / item.name))
    return copied


async def self_check(verbose: bool = True) -> int:
    data_dir = Path(tempfile.mkdtemp(prefix="chiron-redis-check-"))
    settings = Settings(pg_enabled=False, redis_enabled=True, data_dir=data_dir)
    binary = find_redis_binary(settings)
    if binary is None:
        print(f"FAIL 找不到 {EXE_NAME}（--check 不会拷贝）", file=sys.stderr)
        return 2

    print(f"binary = {binary}")
    server = RedisServer(settings)
    await server.start()
    try:
        print(f"backend = {server.backend}")
        if server.backend != "bundled":
            print(f"FAIL 期望 backend=bundled，实际 {server.backend}：{server.error}", file=sys.stderr)
            return 1
        results = await server.probe()
        for result in results:
            if verbose:
                print(result.line())
    finally:
        await server.stop()

    failed = [item for item in results if not item.ok]
    if failed:
        print(f"FAIL {len(failed)}/{len(results)} 条命令不支持", file=sys.stderr)
        return 1

    import socket

    if server._port:
        with socket.socket() as sock:
            sock.settimeout(1.0)
            if sock.connect_ex(("127.0.0.1", server._port)) == 0:
                print(f"FAIL stop 后 127.0.0.1:{server._port} 仍在监听", file=sys.stderr)
                return 1

    print(f"\nOK {len(results)}/{len(results)} 条命令 PASS，Lua 可用，停止后端口已释放")
    return 0


def _force_utf8_stdio() -> None:
    for stream in (sys.stdout, sys.stderr):
        reconfigure = getattr(stream, "reconfigure", None)
        if reconfigure is not None:
            reconfigure(encoding="utf-8", errors="replace")


def main(argv: list[str] | None = None) -> int:
    _force_utf8_stdio()
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--from", dest="source", default="", help="redis 发行版目录（含 redis-server）")
    parser.add_argument("--check", action="store_true", help="只自检，不拷贝")
    parser.add_argument("--clean", action="store_true", help="删掉 bin/redis/ 下已就位的二进制")
    args = parser.parse_args(argv)

    if args.clean:
        if not BUNDLED_REDIS_DIR.is_dir():
            print(f"无需清理：{BUNDLED_REDIS_DIR} 不存在")
            return 0
        removed = 0
        for item in BUNDLED_REDIS_DIR.iterdir():
            if item.is_file() and (item.suffix.lower() in {".exe", ".dll", ".conf"} or item.name == EXE_NAME):
                item.unlink()
                removed += 1
        print(f"已删除 {removed} 个文件（{BUNDLED_REDIS_DIR}）")
        return 0

    if not args.check:
        src = _source_dir(args.source)
        copied = install(src, BUNDLED_REDIS_DIR)
        if copied:
            print(f"已从 {src} 拷贝 {len(copied)} 个文件到 {BUNDLED_REDIS_DIR}：")
            for item in copied:
                print(f"  {item.name}")
        else:
            print(f"{BUNDLED_REDIS_DIR} 已是来源目录，跳过拷贝")

    return asyncio.run(self_check())


if __name__ == "__main__":
    raise SystemExit(main())
