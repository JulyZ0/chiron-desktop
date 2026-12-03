"""把 ``xerj`` 节点二进制定位到 ``frontend-vue/assets/xerj/<platform>/``。

Xerj 是**可选**的只读代码检索节点：没有它，编码模式仍然可用，只是少了符号级检索。
桌面端需要它随安装包分发并随本地数据栈启动（插件清单里 `xerj` 是一个内置 MCP
插件，命令必须能在 PATH 或随包路径上找到）。

构建机可以从 PATH、``--source`` 或 ``XERJ_BIN`` 指定二进制；找不到时：
- 默认返回非零（发布包必须“预置”成功）；
- ``--optional`` 只打印警告并返回 0（本地/CI 未装 xerj 的构建不因此失败）。
"""

from __future__ import annotations

import argparse
import os
import platform
import shutil
import sys
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[2]
FRONTEND_VUE = REPO_ROOT / "frontend-vue"
XERJ_ASSETS_DIR = FRONTEND_VUE / "assets" / "xerj"


def platform_key() -> str:
    system = platform.system().lower()
    if system == "windows":
        return "win32-x64"
    if system == "darwin":
        return "darwin-arm64" if platform.machine().lower() in {"arm64", "aarch64"} else "darwin-x64"
    return "linux-x64"


def find_source(raw: str) -> Path | None:
    if raw:
        candidate = Path(raw).expanduser()
        return candidate if candidate.is_file() else None
    env = (os.environ.get("XERJ_BIN") or "").strip()
    if env:
        candidate = Path(env).expanduser()
        if candidate.is_file():
            return candidate
    found = shutil.which("xerj")
    return Path(found) if found else None


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", default="", help="xerj 二进制路径（默认 PATH/XERJ_BIN）")
    parser.add_argument("--dest", type=Path, default=XERJ_ASSETS_DIR)
    parser.add_argument("--optional", action="store_true", help="找不到时不失败")
    args = parser.parse_args()

    source = find_source(args.source)
    if source is None:
        message = (
            "xerj binary not found (PATH/XERJ_BIN/--source). "
            "Install it from https://xerj.org/docs/install or pass --source."
        )
        if args.optional:
            print(f"warning: {message}", file=sys.stderr)
            return 0
        print(message, file=sys.stderr)
        return 1

    dest_dir = (args.dest / platform_key()).resolve()
    dest_dir.mkdir(parents=True, exist_ok=True)
    target = dest_dir / ("xerj.exe" if platform.system().lower() == "windows" else "xerj")
    shutil.copy2(source, target)
    target.chmod(0o755)
    print(f"xerj binary ready: {target}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
