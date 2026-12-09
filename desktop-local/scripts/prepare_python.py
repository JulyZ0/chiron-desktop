#!/usr/bin/env python

from __future__ import annotations

import argparse
import hashlib
import json
import os
import platform
import shutil
import subprocess
import sys
import tempfile
from datetime import UTC, datetime
from pathlib import Path

DESKTOP_LOCAL = Path(__file__).resolve().parents[1]
REPO_ROOT = DESKTOP_LOCAL.parent
FRONTEND_VUE = REPO_ROOT / "frontend-vue"
PYTHON_ASSETS_DIR = FRONTEND_VUE / "assets" / "python-runtime"
UV_ASSETS_DIR = FRONTEND_VUE / "assets" / "uv"

RUNTIME_PYTHON_VERSION = "3.14.4"

MANIFEST_NAME = "python-runtime.json"

INSTALL_TIMEOUT = 600


def current_platform_key() -> str:
    system = platform.system().lower()
    if system == "windows":
        os_key = "win32"
    elif system == "darwin":
        os_key = "darwin"
    elif system == "linux":
        os_key = "linux"
    else:
        raise SystemExit(f"不支持的平台：{platform.system()}")

    machine = platform.machine().lower()
    if machine in ("amd64", "x86_64", "x64"):
        arch = "x64"
    elif machine in ("arm64", "aarch64"):
        arch = "arm64"
    else:
        raise SystemExit(f"不支持的 CPU 架构：{platform.machine()}")
    return f"{os_key}-{arch}"


def target_dir(platform_key: str) -> Path:
    return PYTHON_ASSETS_DIR / platform_key


def uv_binary(platform_key: str) -> Path:
    exe = "uv.exe" if platform_key.startswith("win32") else "uv"
    candidate = UV_ASSETS_DIR / platform_key / exe
    if not candidate.is_file():
        raise SystemExit(
            f"找不到 uv：{candidate}\n"
            "请先执行：python desktop-local/scripts/prepare_uv.py "
            f"--platform {platform_key}"
        )
    return candidate


def interpreter_in(directory: Path) -> Path | None:
    for name in ("python.exe", "bin/python3", "bin/python"):
        candidate = directory / name
        if candidate.is_file():
            return candidate

    bin_dir = directory / "bin"
    if bin_dir.is_dir():
        versioned = [p for p in bin_dir.glob("python3.*") if p.is_file() and _is_version_suffix(p)]
        if versioned:
            return sorted(versioned, key=_version_key, reverse=True)[0]
    return None


def _is_version_suffix(path: Path) -> bool:
    parts = path.name.split(".")[1:]
    return bool(parts) and all(part.isdigit() for part in parts)


def write_runtime_manifest(platform_key: str) -> Path | None:
    directory = target_dir(platform_key)
    layout = find_installed_layout(directory) if directory.is_dir() else None
    exe = interpreter_in(layout) if layout is not None else None
    if exe is None:
        print(f"[WARN] {platform_key}: 无法定位解释器，跳过运行时清单", file=sys.stderr)
        return None

    digest = hashlib.sha256()
    try:
        with open(exe, "rb") as fh:
            for chunk in iter(lambda: fh.read(1024 * 1024), b""):
                digest.update(chunk)
    except OSError as exc:
        print(f"[WARN] {platform_key}: 解释器摘要失败：{exc}", file=sys.stderr)
        return None

    doc = {
        "version": RUNTIME_PYTHON_VERSION,
        "platform": platform_key,
        "interpreter": str(exe.relative_to(directory)).replace("\\", "/"),
        "interpreter_sha256": digest.hexdigest(),
        "generated_at": datetime.now(UTC).strftime("%Y-%m-%dT%H:%M:%SZ"),
    }
    target = directory / MANIFEST_NAME
    try:
        target.write_text(json.dumps(doc, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    except OSError as exc:
        print(f"[WARN] {platform_key}: 运行时清单写入失败：{exc}", file=sys.stderr)
        return None
    print(f"   运行时清单：{target}")
    return target


def _version_key(path: Path) -> tuple[int, ...]:
    return tuple(int(part) for part in path.name.split(".")[1:] if part.isdigit())


def find_installed_layout(root: Path) -> Path | None:
    if interpreter_in(root):
        return root
    for entry in sorted(root.iterdir()):
        if not entry.is_dir() or entry.is_symlink():
            continue
        if entry.name.startswith("."):
            continue
        if interpreter_in(entry):
            return entry
    return None


def self_check(platform_key: str, version: str, *, verbose: bool = True) -> int:

    def report(message: str) -> None:
        if verbose:
            print(message, file=sys.stderr)

    directory = target_dir(platform_key)
    layout = find_installed_layout(directory) if directory.is_dir() else None
    exe = interpreter_in(layout) if layout is not None else None
    if exe is None:
        report(
            f"[FAIL] {platform_key} 的解释器不存在：{directory}\n"
            "       打包前必须就位，否则用户首次启动无法创建环境。"
        )
        return 1

    try:
        out = subprocess.run(
            [str(exe), "-c", "import sys; print('%d.%d.%d' % sys.version_info[:3])"],
            capture_output=True,
            text=True,
            timeout=60,
            check=True,
        ).stdout.strip()
    except (subprocess.SubprocessError, OSError) as exc:
        report(f"[FAIL] {exe} 无法运行：{exc}")
        return 1

    if out != version:
        report(
            f"[FAIL] 解释器版本是 {out}，期望 {version}（补丁版本必须一致，见 PRD H86）。"
            "请改 RUNTIME_PYTHON_VERSION 或重新就位。"
        )
        return 1

    if verbose:
        print(f"[ OK ] {platform_key}: Python {out} @ {exe}")
    return 0


def install_with_uv(platform_key: str, uv: Path, mirror: str | None) -> Path | None:
    tmp = Path(tempfile.mkdtemp(prefix="chiron-py-"))
    cmd = [
        str(uv),
        "python",
        "install",
        RUNTIME_PYTHON_VERSION,
        "--install-dir",
        str(tmp),
        "--no-bin",
        "--no-registry",
    ]
    if mirror:
        cmd += ["--mirror", mirror]

    print(f"  · 执行：{' '.join(cmd)}")
    try:
        subprocess.run(cmd, check=True, timeout=INSTALL_TIMEOUT)
    except subprocess.TimeoutExpired:
        shutil.rmtree(tmp, ignore_errors=True)
        raise SystemExit(
            f"下载解释器超时（{INSTALL_TIMEOUT}s）。"
            "github.com 不可达时请加 --mirror，或用 --from 指定已下载的解释器目录。"
        ) from None
    except subprocess.CalledProcessError as exc:
        shutil.rmtree(tmp, ignore_errors=True)
        raise SystemExit(
            f"uv 安装解释器失败（退出码 {exc.returncode}）。\n"
            "常见原因：github.com 不可达 —— 此时加 --mirror，或用 --from 指定本地目录。"
        ) from exc
    return tmp


def copy_interpreter(source: Path, platform_key: str) -> Path:
    directory = target_dir(platform_key)
    if directory.exists():
        shutil.rmtree(directory)
    directory.mkdir(parents=True, exist_ok=True)
    destination = directory / source.resolve().name
    keep_symlinks = os.name != "nt"
    shutil.copytree(
        source,
        destination,
        symlinks=keep_symlinks,
        ignore_dangling_symlinks=not keep_symlinks,
    )

    for junk in (".temp", ".lock", ".gitignore", "BUILD"):
        path = destination / junk
        if path.is_dir():
            shutil.rmtree(path, ignore_errors=True)
        elif path.exists():
            path.unlink()
    return destination


def _force_utf8_stdio() -> None:
    for stream in (sys.stdout, sys.stderr):
        reconfigure = getattr(stream, "reconfigure", None)
        if reconfigure is not None:
            reconfigure(encoding="utf-8", errors="replace")


def main(argv: list[str] | None = None) -> int:
    _force_utf8_stdio()
    parser = argparse.ArgumentParser(description="就位受管 CPython 解释器（构建期）")
    parser.add_argument("--platform", help="目标平台键，如 win32-x64 / darwin-arm64")
    parser.add_argument("--from", dest="source", help="已就位的解释器目录（离线时用）")
    parser.add_argument("--mirror", help="python-build-standalone 镜像地址（github 不可达时）")
    parser.add_argument("--check", action="store_true", help="只自检，不下载")
    parser.add_argument("--clean", action="store_true", help="删除已就位的解释器")
    args = parser.parse_args(argv)

    platform_key = args.platform or current_platform_key()
    target = target_dir(platform_key)

    if args.clean:
        if target.exists():
            shutil.rmtree(target)
            print(f"已删除 {target}")
        else:
            print(f"无需删除（{target} 不存在）")
        return 0

    if args.check:
        return self_check(platform_key, RUNTIME_PYTHON_VERSION)

    if not args.source and self_check(platform_key, RUNTIME_PYTHON_VERSION, verbose=False) == 0:
        print(f"已就位，跳过下载：{target}")
        return 0

    if args.source:
        source = Path(args.source).resolve()
        layout = find_installed_layout(source)
        if layout is None:
            raise SystemExit(f"--from 目录里没找到解释器：{source}")
        print(f"  · 使用本地解释器目录 {layout}")
        copy_interpreter(layout, platform_key)
        tmp = None
    else:
        uv = uv_binary(platform_key)
        tmp = install_with_uv(platform_key, uv, args.mirror)
        layout = find_installed_layout(tmp)
        if layout is None:
            shutil.rmtree(tmp, ignore_errors=True)
            raise SystemExit(
                "uv 报告装好了，但下载目录里找不到解释器。请把上面的输出一起反馈。"
            )
        copy_interpreter(layout, platform_key)
        shutil.rmtree(tmp, ignore_errors=True)

    print(f"\nPython {RUNTIME_PYTHON_VERSION} 已就位于 {target}")
    print("   打包时由 electron-builder 的 extraResources 拷到 resources/python-runtime/")
    rc = self_check(platform_key, RUNTIME_PYTHON_VERSION)
    if rc == 0:
        write_runtime_manifest(platform_key)
    return rc


if __name__ == "__main__":
    raise SystemExit(main())
