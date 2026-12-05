"""把 Playwright Chromium 就位到 ``frontend-vue/assets/playwright-browsers/``。

安装包内置浏览器运行时的唯一来源：构建机执行
``PLAYWRIGHT_BROWSERS_PATH=<dest> python -m playwright install chromium``，
产物随 electron-builder 的 extraResources 进 ``resources/playwright-browsers``；
运行时由 local-stack 注入同名环境变量，引擎的 `browser.py` 直接使用。

为什么不在首启下载：干净机器上首启没有网络/代理受限时，浏览器工具会“装了但不可用”。
安装包内置是唯一能保证“装完即用”的路径；系统 Chrome/Edge 回退仍然保留。
"""

from __future__ import annotations

import argparse
import os
import platform
import subprocess
import sys
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[2]
FRONTEND_VUE = REPO_ROOT / "frontend-vue"
BROWSERS_DIR = FRONTEND_VUE / "assets" / "playwright-browsers"


def platform_key() -> str:
    system = platform.system().lower()
    if system == "windows":
        return "win32-x64"
    if system == "darwin":
        return "darwin-arm64" if platform.machine().lower() in {"arm64", "aarch64"} else "darwin-x64"
    if system == "linux":
        return "linux-x64"
    # 未知 OS 必须失败：早先这里直接 fallback 成 `linux-x64`，于是在任何非三大平台上
    # 都会把这批产物写进 `linux-x64/`，构建期完全正常，运行时才"浏览器不可用"。
    raise SystemExit(f"unsupported OS: {system} (playwright browsers are packaged per-platform)")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dest", type=Path, default=BROWSERS_DIR)
    parser.add_argument("--force", action="store_true", help="重新下载（默认已有就跳过）")
    args = parser.parse_args()

    dest: Path = args.dest.resolve()
    if not args.force and list(dest.glob(f"{platform_key()}/chromium-*")):
        print(f"playwright chromium already present: {dest}")
        return 0

    try:
        import playwright  # noqa: F401
    except ImportError:
        print(
            "playwright Python package is not installed in this interpreter. "
            "Install engine requirements first: pip install -r python-engine/requirements.txt",
            file=sys.stderr,
        )
        return 1

    dest.mkdir(parents=True, exist_ok=True)
    env = dict(os.environ)
    env["PLAYWRIGHT_BROWSERS_PATH"] = str(dest)
    env.setdefault("PLAYWRIGHT_SKIP_BROWSER_GC", "1")
    cmd = [sys.executable, "-m", "playwright", "install", "chromium"]
    if args.force:
        cmd.append("--force")
    print("+", " ".join(cmd))
    proc = subprocess.run(cmd, env=env, cwd=str(REPO_ROOT))
    if proc.returncode != 0:
        print("playwright chromium install failed", file=sys.stderr)
        return proc.returncode

    found = list(dest.glob(f"{platform_key()}/chromium-*"))
    if not found:
        # Playwright 在部分平台上把浏览器放在 chrome-* / chromium_headless_shell-* 下。
        found = [p for p in dest.glob("*") if p.is_dir()]
    if not found:
        print(f"no browser directory found under {dest}", file=sys.stderr)
        return 1
    print(f"playwright chromium ready: {found[0]}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
