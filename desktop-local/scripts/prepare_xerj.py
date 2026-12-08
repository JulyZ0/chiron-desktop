"""把 ``xerj`` 节点二进制就位到 ``frontend-vue/assets/xerj/<platform>/``。

## 来源与许可

Xerj 引擎是 **Apache-2.0**，官方每个 release 发布 8 个目标：
``x86_64/aarch64`` × ``unknown-linux-musl`` / ``unknown-linux-gnu`` /
``apple-darwin`` / ``pc-windows-msvc``，每个资产旁都有 ``.sha256``。
（来源：https://xerj.org/docs/install 与 https://github.com/xerj-org/xerj）

因此**可以随安装包再分发**；但版本必须钉住、校验必须 fail-closed。
本脚本默认从 GitHub Releases 下载固定版本并校验 SHA-256；也支持离线：

    python desktop-local/scripts/prepare_xerj.py --source D:\\tools\\xerj.exe
    XERJ_BIN=/opt/xerj/bin/xerj python desktop-local/scripts/prepare_xerj.py

## 平台键

产物目录与 `prepare_python.py` / `prepare_uv.py` 同口径：``win32-x64``、
``win32-arm64``、``darwin-x64``、``darwin-arm64``、``linux-x64``、``linux-arm64``。
"""

from __future__ import annotations

import argparse
import hashlib
import os
import platform
import shutil
import sys
import tarfile
import tempfile
import urllib.request
import zipfile
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[2]
FRONTEND_VUE = REPO_ROOT / "frontend-vue"
XERJ_ASSETS_DIR = FRONTEND_VUE / "assets" / "xerj"

REPO = "xerj-org/xerj"
#: 必须是上游 release tag 的**原文**（去掉前导 ``v``）：GitHub 的 tag 区分大小写，
#: 上游一直是小写 ``rc``。这里写 ``1.0.0-RC.102`` 时拼出的 ``v1.0.0-RC.102`` 既
#: 大小写不匹配、该版本也从未发布 —— 打包 job 直接 404。
#: 升级版本时照抄 release 页的 tag（例：``v1.0.0-rc.105`` → 这里写 ``1.0.0-rc.105``），
#: 并同步 ``THIRD_PARTY_NOTICES.md`` 的版本列。
DEFAULT_VERSION = "1.0.0-rc.105"


def host_cpu() -> str:
    machine = platform.machine().lower()
    if machine in {"x86_64", "amd64"}:
        return "x86_64"
    if machine in {"aarch64", "arm64"}:
        return "aarch64"
    raise SystemExit(f"unsupported CPU: {machine} (xerj ships x86_64/aarch64)")


def target_triple(*, libc: str = "musl") -> tuple[str, str, str]:
    """返回 ``(target, ext, exe_name)``；与官方 release 资产命名一致。"""
    cpu = host_cpu()
    system = platform.system().lower()
    if system == "windows":
        return f"{cpu}-pc-windows-msvc", "zip", "xerj.exe"
    if system == "darwin":
        return f"{cpu}-apple-darwin", "tar.gz", "xerj"
    if system == "linux":
        if libc not in {"musl", "gnu"}:
            raise SystemExit("--libc must be 'musl' or 'gnu'")
        return f"{cpu}-unknown-linux-{libc}", "tar.gz", "xerj"
    raise SystemExit(f"unsupported OS: {system} (xerj ships Linux, macOS and Windows builds)")


def platform_key() -> str:
    system = platform.system().lower()
    cpu = "x64" if host_cpu() == "x86_64" else "arm64"
    if system == "windows":
        return f"win32-{cpu}"
    if system == "darwin":
        return f"darwin-{cpu}"
    if system == "linux":
        return f"linux-{cpu}"
    # 未知 OS 必须失败：早先这里直接 fallback 到 `linux-{cpu}`，于是 Plan9/FreeBSD 上
    # 会把 Linux 二进制打进包的 `linux-x64/` 目录，构建期一切正常，运行时才崩。
    raise SystemExit(f"unsupported OS: {system} (xerj ships Linux, macOS and Windows builds)")


def find_local_source(raw: str) -> Path | None:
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


def _sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as fh:
        for chunk in iter(lambda: fh.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def _download(url: str, dest: Path) -> None:
    req = urllib.request.Request(url, headers={"User-Agent": "chiron-xerj-prepare"})
    with urllib.request.urlopen(req, timeout=60) as resp, dest.open("wb") as fh:
        shutil.copyfileobj(resp, fh)


def _extract(asset: Path, ext: str, exe_name: str, dest_dir: Path) -> Path:
    """解压并只取出 ``xerj``/``xerj.exe``；拒绝路径穿越。"""
    with tempfile.TemporaryDirectory(prefix="xerj-extract-") as tmp:
        root = Path(tmp)
        if ext == "zip":
            with zipfile.ZipFile(asset) as zf:
                for member in zf.infolist():
                    name = Path(member.filename)
                    if name.is_absolute() or ".." in name.parts:
                        raise SystemExit(f"unsafe path in xerj zip: {member.filename}")
                zf.extractall(root)
        else:
            with tarfile.open(asset, "r:gz") as tf:
                for member in tf.getmembers():
                    name = Path(member.name)
                    if name.is_absolute() or ".." in name.parts or member.issym() or member.islnk():
                        raise SystemExit(f"unsafe entry in xerj tarball: {member.name}")
                tf.extractall(root)
        hits = [p for p in root.rglob(exe_name) if p.is_file()]
        if not hits:
            raise SystemExit(f"xerj binary not found inside {asset.name}")
        # 自建目标目录：`_extract` 也被单测/其他调用方直接使用，不能假定
        # 调用方已经 mkdir —— 否则 `shutil.copy2` 抛的是 WinError 3 这种
        # 完全指不出"是目标目录没建"的错。
        dest_dir.mkdir(parents=True, exist_ok=True)
        target = dest_dir / exe_name
        shutil.copy2(hits[0], target)
        target.chmod(0o755)
        return target


def download_release(version: str, libc: str, dest_dir: Path) -> Path:
    tag = version if version.startswith("v") else f"v{version}"
    ver = tag[1:]
    target, ext, exe_name = target_triple(libc=libc)
    base = f"https://github.com/{REPO}/releases/download/{tag}"
    asset_name = f"xerj-{ver}-{target}.{ext}"
    with tempfile.TemporaryDirectory(prefix="xerj-download-") as tmp:
        asset = Path(tmp) / asset_name
        print(f"downloading {base}/{asset_name}")
        _download(f"{base}/{asset_name}", asset)
        checksum_file = Path(tmp) / f"{asset_name}.sha256"
        _download(f"{base}/{asset_name}.sha256", checksum_file)
        expected = (checksum_file.read_text(encoding="utf-8").split() or [""])[0].lower()
        if len(expected) != 64 or any(c not in "0123456789abcdef" for c in expected):
            raise SystemExit(f"malformed checksum file for {asset_name}")
        actual = _sha256(asset)
        if actual != expected:
            raise SystemExit(f"xerj checksum mismatch: expected {expected}, got {actual}")
        return _extract(asset, ext, exe_name, dest_dir)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", default="", help="离线 xerj 二进制路径（默认 PATH/XERJ_BIN）")
    parser.add_argument("--dest", type=Path, default=XERJ_ASSETS_DIR)
    parser.add_argument("--version", default=(os.environ.get("XERJ_VERSION") or DEFAULT_VERSION))
    parser.add_argument("--libc", default="musl", choices=("musl", "gnu"), help="Linux C 库（默认 musl）")
    parser.add_argument("--force", action="store_true", help="已有产物也重新就位（默认跳过）")
    parser.add_argument("--optional", action="store_true", help="下载/查找失败时不返回非零")
    args = parser.parse_args()

    dest_dir = (args.dest / platform_key()).resolve()
    dest_dir.mkdir(parents=True, exist_ok=True)
    exe_name = "xerj.exe" if platform.system().lower() == "windows" else "xerj"
    target = dest_dir / exe_name

    # 幂等跳过：`prepare:xerj` 串在每次 `desktop:pack` 里，而 release 资产是几十 MB，
    # 每次都重下等于给每次打包加几十秒网络等待。取舍与 `prepare_browsers.py` 一致：
    # 存在即跳过，版本/内容要换时显式 `--force`（`desktop:pack` 不带它，所以升级
    # xerj 版本后需要先 `npm run prepare:xerj -- --force` 或删掉产物目录）。
    #
    # 判 `stat().st_size > 0` 而不只是 `exists()`：上次下载中断会留下一个 0 字节文件，
    # 那种"存在"打进包里就是"插件页写着内置、实际跑不起来"。
    if not args.force and target.is_file() and target.stat().st_size > 0:
        print(f"xerj binary already present: {target}")
        return 0

    local = find_local_source(args.source)
    try:
        if local is not None:
            shutil.copy2(local, target)
            target.chmod(0o755)
            print(f"xerj binary ready (local): {target}")
            return 0
        download_release(args.version, args.libc, dest_dir)
        print(f"xerj binary ready (release {args.version}): {target}")
        return 0
    # 必须同时接 `SystemExit`：本文件内部的失败一律用 `raise SystemExit("原因")` 报错
    # （与 prepare_uv.py 同惯例），而 SystemExit 继承 BaseException，早先只写
    # `except Exception` 会让 `--optional` **完全失效** —— 校验失败照样以非零退出，
    # 与"本机不打算用 Xerj 也不该阻断打包"的承诺相反。
    except (SystemExit, Exception) as exc:  # noqa: BLE001 — 构建脚本要把原因说清楚
        reason = str(exc) if isinstance(exc, SystemExit) else f"{type(exc).__name__}: {exc}"
        message = f"prepare xerj failed: {reason}"
        if args.optional:
            print(f"warning: {message}", file=sys.stderr)
            return 0
        print(message, file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
