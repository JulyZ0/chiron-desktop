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
    raise SystemExit(f"unsupported OS: {system} (playwright browsers are packaged per-platform)")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dest", type=Path, default=BROWSERS_DIR)
    parser.add_argument("--force", action="store_true", help="重新下载（默认已有就跳过）")
    args = parser.parse_args()

    dest: Path = args.dest.resolve()
    root: Path = dest / platform_key()
    if not args.force and list(root.glob("chromium-*")):
        print(f"playwright chromium already present: {root}")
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

    root.mkdir(parents=True, exist_ok=True)
    env = dict(os.environ)
    env["PLAYWRIGHT_BROWSERS_PATH"] = str(root)
    env.setdefault("PLAYWRIGHT_SKIP_BROWSER_GC", "1")
    cmd = [sys.executable, "-m", "playwright", "install", "chromium"]
    if args.force:
        cmd.append("--force")
    print("+", " ".join(cmd))
    proc = subprocess.run(cmd, env=env, cwd=str(REPO_ROOT))
    if proc.returncode != 0:
        print("playwright chromium install failed", file=sys.stderr)
        return proc.returncode

    found = list(root.glob("chromium-*"))
    if not found:
        found = [p for p in root.glob("*") if p.is_dir()]
    if not found:
        print(f"no browser directory found under {root}", file=sys.stderr)
        return 1
    print(f"playwright chromium ready: {found[0]}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
