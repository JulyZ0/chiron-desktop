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
import tarfile
import tempfile
import time
import urllib.parse
import urllib.request
import zipfile
from pathlib import Path

DESKTOP_LOCAL = Path(__file__).resolve().parents[1]
REPO_ROOT = DESKTOP_LOCAL.parent
FRONTEND_VUE = REPO_ROOT / "frontend-vue"
UV_ASSETS_DIR = FRONTEND_VUE / "assets" / "uv"
MANIFEST_PATH = Path(__file__).resolve().parent / "uv_manifest.json"

SOURCE_ATTEMPT_TIMEOUT = 60

SOCKET_TIMEOUT = 20

MIRROR_PREFIXES = (
    "https://pypi.tuna.tsinghua.edu.cn",
    "https://mirrors.aliyun.com/pypi",
)

MIRROR_ENV = "CHIRON_UV_MIRROR"


def load_manifest() -> dict:
    if not MANIFEST_PATH.is_file():
        raise SystemExit(f"缺少 uv 清单：{MANIFEST_PATH}")
    try:
        data = json.loads(MANIFEST_PATH.read_text(encoding="utf-8"))
    except json.JSONDecodeError as exc:
        raise SystemExit(f"uv 清单不是合法 JSON：{MANIFEST_PATH}：{exc}") from exc
    for key in ("version", "base_url", "assets"):
        if not data.get(key):
            raise SystemExit(f"uv 清单缺少 {key}：{MANIFEST_PATH}")
    return data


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
    return UV_ASSETS_DIR / platform_key


def binary_path(platform_key: str, asset: dict) -> Path:
    return target_dir(platform_key) / str(asset["binary"])


def sha256_of(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def verify(path: Path, expected: str, *, label: str) -> str:
    actual = sha256_of(path)
    if actual != expected:
        raise SystemExit(
            f"{label} 校验失败：\n"
            f"  期望 {expected}\n"
            f"  实际 {actual}\n"
            f"  文件保留在 {path}（可能是下载不完整，也可能是清单里的值过期了）"
        )
    return actual


def candidate_urls(url: str) -> list[str]:
    parsed = urllib.parse.urlsplit(url)
    tail = parsed.path
    if not tail.startswith("/packages/"):
        return [url]

    mirror = os.environ.get(MIRROR_ENV, "").strip().rstrip("/")
    prefixes = ([mirror] if mirror else []) + list(MIRROR_PREFIXES)

    urls = [f"{prefix}{tail}" for prefix in prefixes]
    urls.append(url)
    seen: set[str] = set()
    unique = []
    for item in urls:
        if item not in seen:
            seen.add(item)
            unique.append(item)
    return unique


def fetch_from(url: str, dest: Path, timeout: float) -> None:
    deadline = time.monotonic() + timeout
    with urllib.request.urlopen(url, timeout=SOCKET_TIMEOUT) as response:
        expected = response.headers.get("Content-Length")
        with dest.open("wb") as handle:
            while True:
                if time.monotonic() > deadline:
                    raise TimeoutError(f"超过 {timeout:.0f}s 仍未下完")
                chunk = response.read(256 * 1024)
                if not chunk:
                    break
                handle.write(chunk)
    got = dest.stat().st_size
    if expected is not None and str(got) != str(expected).strip():
        raise OSError(f"长度不符：期望 {expected} 字节，实际 {got} 字节")


def download(asset: dict, dest: Path, expected_sha256: str) -> str:
    dest.parent.mkdir(parents=True, exist_ok=True)
    url = str(asset.get("url") or "").strip()
    if not url:
        raise SystemExit("清单里没有下载地址，无法获取 uv")

    failures: list[str] = []
    for candidate in candidate_urls(url):
        print(f"  · 下载 {candidate}")
        try:
            fetch_from(candidate, dest, SOURCE_ATTEMPT_TIMEOUT)
            verify(dest, expected_sha256, label=str(asset.get("file") or dest.name))
        except Exception as exc:  # noqa: BLE001 - 各源错误类型不同，统一降级换源
            reason = f"{type(exc).__name__}: {exc}"
            print(f"    × 该源失败：{reason}")
            failures.append(f"{candidate}\n      {reason}")
            dest.unlink(missing_ok=True)
            continue
        return candidate

    raise SystemExit(
        "所有下载通道都失败（已逐源尝试并校验）：\n  "
        + "\n  ".join(failures)
        + f"\n\n可以：\n  · 设置环境变量 {MIRROR_ENV}=<镜像根地址> 指向可用镜像\n"
        + "  · 或用 --from 指定已下载好的压缩包（离线）"
    )


def extract_binary(archive: Path, asset: dict, dest_dir: Path) -> Path:
    want = str(asset["binary"])
    dest_dir.mkdir(parents=True, exist_ok=True)
    dest = dest_dir / want

    with tempfile.TemporaryDirectory() as tmp:
        tmp_path = Path(tmp)
        if archive.suffix in (".zip", ".whl"):
            with zipfile.ZipFile(archive) as zf:
                zf.extractall(tmp_path)
        elif archive.name.endswith((".tar.gz", ".tgz")):
            with tarfile.open(archive, "r:gz") as tf:
                try:
                    tf.extractall(tmp_path, filter="data")
                except TypeError:  # pragma: no cover - 仅旧解释器
                    tf.extractall(tmp_path)
        else:
            raise SystemExit(f"不认识的压缩格式：{archive.name}")

        found = next((p for p in tmp_path.rglob(want) if p.is_file()), None)
        if found is None:
            raise SystemExit(f"{archive.name} 里找不到 {want}")
        shutil.copy2(found, dest)

    if os.name != "nt":
        dest.chmod(0o755)
    return dest


def self_check(platform_key: str, asset: dict, version: str, *, verbose: bool = True) -> int:
    exe = binary_path(platform_key, asset)
    if not exe.is_file():
        print(f"FAIL 缺少 {exe}", file=sys.stderr)
        return 1

    is_cross = platform_key != current_platform_key()
    if is_cross:
        print(f"OK   {exe}（跨平台产物，跳过执行校验）")
        return 0

    try:
        proc = subprocess.run(
            [str(exe), "--version"],
            capture_output=True,
            text=True,
            timeout=30,
            env={"PATH": os.environ.get("PATH", ""), "SYSTEMROOT": os.environ.get("SYSTEMROOT", "")},
        )
    except (OSError, subprocess.SubprocessError) as exc:
        print(f"FAIL {exe} 无法执行：{type(exc).__name__}: {exc}", file=sys.stderr)
        return 1

    output = (proc.stdout or "") + (proc.stderr or "")
    if proc.returncode != 0:
        print(f"FAIL {exe} --version 退出码 {proc.returncode}：{output.strip()}", file=sys.stderr)
        return 1
    if version not in output:
        print(f"FAIL 版本不符：期望包含 {version}，实际 {output.strip()}", file=sys.stderr)
        return 1

    if verbose:
        print(f"OK   {exe} → {output.strip()}")
    return 0


def _force_utf8_stdio() -> None:
    for stream in (sys.stdout, sys.stderr):
        reconfigure = getattr(stream, "reconfigure", None)
        if reconfigure is not None:
            reconfigure(encoding="utf-8", errors="replace")


def main(argv: list[str] | None = None) -> int:
    _force_utf8_stdio()
    parser = argparse.ArgumentParser(description="就位 uv 二进制（构建期）")
    parser.add_argument("--platform", help="目标平台键，如 win32-x64 / darwin-arm64")
    parser.add_argument("--from", dest="archive", help="已下载的 uv 压缩包（离线时用）")
    parser.add_argument("--check", action="store_true", help="只自检，不下载")
    parser.add_argument("--clean", action="store_true", help="删除已就位的二进制")
    args = parser.parse_args(argv)

    manifest = load_manifest()
    version = str(manifest["version"])
    platform_key = args.platform or current_platform_key()

    assets = manifest["assets"]
    if platform_key not in assets:
        raise SystemExit(
            f"清单里没有平台 {platform_key}；可用：{', '.join(sorted(assets))}"
        )
    asset = assets[platform_key]

    if args.clean:
        directory = target_dir(platform_key)
        if directory.exists():
            shutil.rmtree(directory)
            print(f"已删除 {directory}")
        else:
            print(f"无需删除（{directory} 不存在）")
        return 0

    if args.check:
        return self_check(platform_key, asset, version)

    dest_dir = target_dir(platform_key)
    dest = binary_path(platform_key, asset)

    if not args.archive and self_check(platform_key, asset, version, verbose=False) == 0:
        print(f"已就位，跳过下载：{dest}")
        return 0

    if args.archive:
        source = Path(args.archive)
        if not source.is_file():
            raise SystemExit(f"--from 不是文件：{source}")
        verify(source, str(asset["sha256"]), label=source.name)
        extract_binary(source, asset, dest_dir)
        print(f"  · 已从本地压缩包取出 {dest.name}")
    else:
        url = str(asset.get("url") or "").strip()
        if not url:
            url = f"{str(manifest['base_url']).rstrip('/')}/{version}/{asset['file']}"
            asset = {**asset, "url": url}
        with tempfile.TemporaryDirectory() as tmp:
            archive = Path(tmp) / str(asset["file"])
            used = download(asset, archive, str(asset["sha256"]))
            print(f"  · 取包通道：{used}")
            extract_binary(archive, asset, dest_dir)
        print(f"  · 已校验并解出 {dest}")

    result = self_check(platform_key, asset, version)
    if result != 0:
        return result

    print(f"\nuv {version} 已就位于 {dest_dir}")
    print("   打包时由 electron-builder 的 extraResources 拷到 resources/uv/")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
