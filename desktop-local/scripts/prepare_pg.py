#!/usr/bin/env python

from __future__ import annotations

import argparse
import importlib.util
import shutil
import subprocess
import sys
from pathlib import Path

DESKTOP_LOCAL = Path(__file__).resolve().parents[1]
BUNDLED_PG_DIR = DESKTOP_LOCAL / "bin" / "pg"

REQUIRED_DIRS = ("bin", "lib", "share")

PROBE_BINARY = "initdb.exe" if sys.platform == "win32" else "initdb"


def bundled_bin_dir() -> Path:
    return BUNDLED_PG_DIR / "bin"


def find_source_dir() -> Path | None:
    spec = importlib.util.find_spec("embedded_postgres")
    if spec is None or not spec.submodule_search_locations:
        return None
    for root in spec.submodule_search_locations:
        candidate = Path(root) / "pginstall"
        if candidate.is_dir():
            return candidate
    return None


def is_valid_source(path: Path) -> bool:
    return all((path / name).is_dir() for name in REQUIRED_DIRS)


def probe() -> bool:
    binary = bundled_bin_dir() / PROBE_BINARY
    if not binary.is_file():
        print(f"FAIL 随包目录里没有 {PROBE_BINARY}：{binary}")
        return False
    try:
        result = subprocess.run(
            [str(binary), "--version"],
            capture_output=True,
            text=True,
            timeout=30,
            check=False,
        )
    except OSError as exc:
        print(f"FAIL 无法执行 {binary}：{exc}")
        return False
    if result.returncode != 0:
        detail = (result.stderr or result.stdout or "").strip()
        print(f"FAIL {PROBE_BINARY} --version 退出码 {result.returncode}：{detail}")
        return False
    print(f"OK   {result.stdout.strip()}")
    return True


def install(source: Path) -> int:
    if not is_valid_source(source):
        missing = [name for name in REQUIRED_DIRS if not (source / name).is_dir()]
        print(f"FAIL 源目录缺少 {', '.join(missing)}：{source}")
        print("     官方发版的解压目录里应当同时有 bin/、lib/、share/ 三个同级目录。")
        return 1

    BUNDLED_PG_DIR.mkdir(parents=True, exist_ok=True)
    for name in REQUIRED_DIRS:
        target = BUNDLED_PG_DIR / name
        if target.exists():
            shutil.rmtree(target)
        print(f"拷贝 {name}/ ...")
        shutil.copytree(source / name, target, symlinks=True)

    print(f"就位完成：{BUNDLED_PG_DIR}")
    return 0 if probe() else 1


def clean() -> int:
    if not BUNDLED_PG_DIR.exists():
        print(f"无需清理：{BUNDLED_PG_DIR} 不存在")
        return 0
    shutil.rmtree(BUNDLED_PG_DIR)
    print(f"已删除：{BUNDLED_PG_DIR}")
    return 0


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="就位/自检随包 PostgreSQL 二进制")
    parser.add_argument("--from", dest="source", help="官方 PostgreSQL 目录（含 bin/lib/share）")
    parser.add_argument("--check", action="store_true", help="只自检，不拷贝")
    parser.add_argument("--clean", action="store_true", help="删除已就位的二进制")
    args = parser.parse_args(argv)

    if args.clean:
        return clean()
    if args.check:
        return 0 if probe() else 1

    source = Path(args.source) if args.source else find_source_dir()
    if source is None:
        print(
            "FAIL 找不到 PostgreSQL 二进制来源。\n"
            "     装一个：pip install 'embedded-postgres>=18.6.3,<19'\n"
            "     或指定官方目录：python desktop-local/scripts/prepare_pg.py --from <目录>"
        )
        return 1
    print(f"来源：{source}")
    return install(source)


if __name__ == "__main__":
    raise SystemExit(main())
