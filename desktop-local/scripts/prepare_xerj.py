from __future__ import annotations

import argparse
import hashlib
import json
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
DEFAULT_VERSION = "1.0.0-rc.105"
ALLOWED_VERSIONS = frozenset({"1.0.0-rc.105"})


def host_cpu() -> str:
    machine = platform.machine().lower()
    if machine in {"x86_64", "amd64"}:
        return "x86_64"
    if machine in {"aarch64", "arm64"}:
        return "aarch64"
    raise SystemExit(f"unsupported CPU: {machine} (xerj ships x86_64/aarch64)")


def target_triple(*, libc: str = "musl") -> tuple[str, str, str]:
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


def fetch_latest_version(*, timeout: float = 10.0) -> str:
    url = f"https://api.github.com/repos/{REPO}/releases/latest"
    req = urllib.request.Request(
        url,
        headers={
            "User-Agent": "chiron-xerj-prepare",
            "Accept": "application/vnd.github+json",
        },
    )
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        payload = json.loads(resp.read().decode("utf-8"))
    tag = str(payload.get("tag_name") or "").strip()
    if not tag:
        raise SystemExit(f"malformed GitHub release payload from {url}: no tag_name")
    return tag[1:] if tag.startswith("v") else tag


def resolve_version(*, explicit: str = "", allow_unapproved: bool = False) -> str:
    if DEFAULT_VERSION not in ALLOWED_VERSIONS:
        raise SystemExit(f"DEFAULT_VERSION {DEFAULT_VERSION} is not in ALLOWED_VERSIONS; fix the allowlist")

    if explicit:
        version = explicit[1:] if explicit.startswith("v") else explicit
        if version not in ALLOWED_VERSIONS and not allow_unapproved:
            raise SystemExit(
                f"xerj {version} is not in ALLOWED_VERSIONS {sorted(ALLOWED_VERSIONS)}; "
                "add it to the allowlist (and THIRD_PARTY_NOTICES.md) or pass --allow-unapproved"
            )
        return version

    try:
        latest = fetch_latest_version()
    except (SystemExit, Exception) as exc:  # noqa: BLE001 — 解析失败只降级，不阻断
        reason = str(exc) if isinstance(exc, SystemExit) else f"{type(exc).__name__}: {exc}"
        print(
            f"warning: could not resolve latest xerj release ({reason}); falling back to {DEFAULT_VERSION}",
            file=sys.stderr,
        )
        return DEFAULT_VERSION

    if latest in ALLOWED_VERSIONS:
        return latest
    print(
        f"warning: upstream latest xerj is {latest}, which is not approved "
        f"(ALLOWED_VERSIONS={sorted(ALLOWED_VERSIONS)}); using {DEFAULT_VERSION}. "
        "Pin it by adding the version to ALLOWED_VERSIONS.",
        file=sys.stderr,
    )
    return DEFAULT_VERSION


def _extract(asset: Path, ext: str, exe_name: str, dest_dir: Path) -> Path:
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
    parser.add_argument(
        "--version",
        default=(os.environ.get("XERJ_VERSION") or ""),
        help=(
            "显式指定版本（照抄 release tag 原文，可带前导 v）。"
            f"默认问上游 latest 并按 ALLOWED_VERSIONS 审批，失败回退 {DEFAULT_VERSION}"
        ),
    )
    parser.add_argument("--libc", default="musl", choices=("musl", "gnu"), help="Linux C 库（默认 musl）")
    parser.add_argument("--force", action="store_true", help="已有产物也重新就位（默认跳过）")
    parser.add_argument("--optional", action="store_true", help="下载/查找失败时不返回非零")
    parser.add_argument(
        "--allow-unapproved",
        action="store_true",
        help="允许使用不在 ALLOWED_VERSIONS 里的 --version（临时排查用，勿进 CI）",
    )
    args = parser.parse_args()

    dest_dir = (args.dest / platform_key()).resolve()
    dest_dir.mkdir(parents=True, exist_ok=True)
    exe_name = "xerj.exe" if platform.system().lower() == "windows" else "xerj"
    target = dest_dir / exe_name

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
        version = resolve_version(explicit=args.version, allow_unapproved=args.allow_unapproved)
        download_release(version, args.libc, dest_dir)
        print(f"xerj binary ready (release {version}): {target}")
        return 0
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
