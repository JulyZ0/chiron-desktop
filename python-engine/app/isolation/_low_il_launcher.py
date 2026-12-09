from __future__ import annotations

import os
import subprocess
import sys

EXIT_ISOLATION_FAILED = 9

SEPARATOR = "--"


def _ensure_engine_on_path() -> None:
    engine_root = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
    if engine_root not in sys.path:
        sys.path.insert(0, engine_root)


def _split_argv(argv: list[str]) -> tuple[list[str], list[str]]:
    for index, item in enumerate(argv):
        if item == SEPARATOR:
            return argv[:index], argv[index + 1 :]
    return argv, []


def _level_of(own_args: list[str]) -> str:
    for item in own_args:
        if item.startswith("--level="):
            return item.split("=", 1)[1]
    return ""


def main(argv: list[str] | None = None) -> int:
    own_args, command = _split_argv(list(sys.argv[1:] if argv is None else argv))

    if not command:
        sys.stderr.write("[isolation] low_il launcher: 缺少要执行的命令\n")
        return 2

    _ensure_engine_on_path()

    from app.isolation import apply_in_child, parse_level

    try:
        level = parse_level(_level_of(own_args))
    except ValueError as exc:
        sys.stderr.write(f"[isolation] FATAL: {exc}\n")
        return 2

    apply_in_child(level)

    try:
        return subprocess.call(command)
    except FileNotFoundError:
        sys.stderr.write(f"[isolation] 无法找到可执行文件: {command[0]}\n")
        return 127
    except OSError as exc:
        sys.stderr.write(f"[isolation] 执行失败: {exc}\n")
        return 126


if __name__ == "__main__":
    sys.exit(main())
