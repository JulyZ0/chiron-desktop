#!/usr/bin/env python

from __future__ import annotations

import argparse
import functools
import hashlib
import json
import os
import re
import shutil
import stat
import subprocess
import sys
import tempfile
import time
import zipfile
from collections.abc import Callable, Iterable, Sequence
from dataclasses import dataclass, field
from pathlib import Path
from string import Template
from typing import Any

SCRIPT_DIR = Path(__file__).resolve().parent
DESKTOP_LOCAL = SCRIPT_DIR.parent

if str(DESKTOP_LOCAL) not in sys.path:
    sys.path.insert(0, str(DESKTOP_LOCAL))
REQUIREMENTS_DIR = SCRIPT_DIR / "components"
DEFAULT_OUT = DESKTOP_LOCAL / "dist" / "components"

MANIFEST_NAME = "manifest.json"


def sign_manifest_payload(payload: dict[str, Any]) -> dict[str, Any]:
    from app.components.manifest_signature import sign_payload

    return sign_payload(payload)
BUNDLE_NAME = "bundle.zip"
LAUNCHER_NAME = "run.py"
RUNTIME_DIR = "runtime"
SITE_PACKAGES_DIR = "site-packages"
LOCK_NAME = "requirements.lock.txt"
BUILD_INFO_NAME = "build-info.json"

MAX_FILE_BYTES = 256 * 1024 * 1024
MAX_TOTAL_BYTES = 1024 * 1024 * 1024

SKIP_TOP_LEVEL_DIRS = ("pip", "setuptools", "wheel", "pkg_resources", "_distutils_hack")

VERSION_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$")
HEX_RE = re.compile(r"^[0-9a-f]{64}$")
DRIVE_RE = re.compile(r"^[A-Za-z]:")


class BuildError(RuntimeError):
    pass


@dataclass(frozen=True)
class ComponentTarget:

    name: str
    version: str
    import_name: str
    requirements: str
    args: tuple[str, ...] = ()
    health_path: str = "/healthz"
    health_timeout_ms: int = 30000
    description: str = ""


TARGETS: dict[str, ComponentTarget] = {
    "pageindex": ComponentTarget(
        name="pageindex",
        version="0.4.4",
        import_name="pageindex",
        requirements="pageindex.requirements.txt",
        description="PageIndex 0.4.4（树形章节索引）运行时包",
    ),
    "langextract": ComponentTarget(
        name="langextract",
        version="1.7.1",
        import_name="langextract",
        requirements="langextract.requirements.txt",
        description="LangExtract 1.7.1（结构化字段抽取）运行时包",
    ),
}


def target_for(name: str) -> ComponentTarget:
    target = TARGETS.get(str(name or "").strip())
    if target is None:
        raise BuildError(f"未知组件：{name}（可选：{' / '.join(sorted(TARGETS))}）")
    return target


def _log(message: str) -> None:
    print(f"[build_component] {message}", file=sys.stderr, flush=True)


def safe_entry_path(raw: str, what: str = "条目") -> str:
    text = str(raw or "").strip()
    if not text:
        raise BuildError(f"{what}为空")
    normalized = text.replace("\\", "/")
    if normalized.startswith("/"):
        raise BuildError(f"{what}是绝对路径：{text}")
    if DRIVE_RE.match(normalized):
        raise BuildError(f"{what}带盘符：{text}")
    parts: list[str] = []
    for part in normalized.split("/"):
        if part in ("", "."):
            continue
        if part == "..":
            raise BuildError(f"{what}含上跳（..）：{text}")
        parts.append(part)
    if not parts:
        raise BuildError(f"{what}规范化后为空：{text}")
    return "/".join(parts)


def sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def dir_bytes(path: Path) -> int:
    total = 0
    for root, _dirs, files in os.walk(path, followlinks=False):
        for name in files:
            candidate = Path(root) / name
            if candidate.is_symlink():
                continue
            try:
                total += candidate.stat().st_size
            except OSError:
                continue
    return total


def run(cmd: Sequence[str], *, what: str, cwd: Path | None = None) -> str:
    _log(f"{what}：{' '.join(cmd)}")
    completed = subprocess.run(  # noqa: S603 —— 命令由本脚本拼好，不含外部输入
        list(cmd),
        cwd=str(cwd) if cwd else None,
        capture_output=True,
        text=True,
        check=False,
    )
    if completed.returncode != 0:
        tail = (completed.stderr or completed.stdout or "").strip().splitlines()[-15:]
        detail = "\n".join(tail) or "（无输出）"
        raise BuildError(f"{what} 失败（退出码 {completed.returncode}）：\n{detail}")
    return completed.stdout or ""


def venv_python(venv_dir: Path) -> Path:
    if os.name == "nt":
        candidates = (venv_dir / "Scripts" / "python.exe", venv_dir / "bin" / "python.exe")
    else:
        candidates = (venv_dir / "bin" / "python", venv_dir / "bin" / "python3")
    for candidate in candidates:
        if candidate.is_file():
            return candidate
    raise BuildError(f"venv 里找不到解释器：{venv_dir}")


def create_venv(python_exe: str, venv_dir: Path) -> Path:
    run([python_exe, "-m", "venv", str(venv_dir)], what="创建隔离 venv")
    return venv_python(venv_dir)


def install_requirements(
    venv_py: Path,
    requirements: Path,
    *,
    find_links: Sequence[str | Path] = (),
    offline: bool = False,
) -> None:
    cmd = [
        str(venv_py),
        "-m",
        "pip",
        "install",
        "--disable-pip-version-check",
        "--no-input",
        "--no-compile",
    ]
    if offline:
        cmd.append("--no-index")
    for location in find_links:
        cmd.extend(["--find-links", str(location)])
    cmd.extend(["-r", str(requirements)])
    run(cmd, what=f"pip install -r {requirements.name}")


def venv_site_packages(venv_py: Path) -> list[Path]:
    code = (
        "import json, sysconfig;"
        "p = sysconfig.get_paths();"
        "print(json.dumps(sorted({p['purelib'], p['platlib']})))"
    )
    output = run([str(venv_py), "-c", code], what="定位 venv site-packages").strip().splitlines()
    if not output:
        raise BuildError("定位 venv site-packages 失败（无输出）")
    paths = [Path(item) for item in json.loads(output[-1])]
    return [path for path in paths if path.is_dir()]


def pip_freeze(venv_py: Path) -> str:
    try:
        return run([str(venv_py), "-m", "pip", "freeze", "--all"], what="记录 pip freeze")
    except BuildError as exc:
        _log(f"警告：pip freeze 失败，锁定快照将为空（{exc}）")
        return ""


def copy_site_packages(
    sources: Iterable[Path],
    dest: Path,
    *,
    skip_top_level: Sequence[str] = SKIP_TOP_LEVEL_DIRS,
) -> dict[str, Any]:
    files = 0
    total = 0
    skipped: list[str] = []
    overridden: list[str] = []
    dest.mkdir(parents=True, exist_ok=True)

    for source in sources:
        if not source.is_dir():
            raise BuildError(f"site-packages 目录不存在：{source}")
        for root, dirnames, filenames in os.walk(source, followlinks=False):
            root_path = Path(root)
            at_top = root_path == source
            kept_dirs: list[str] = []
            for name in sorted(dirnames):
                child = root_path / name
                if at_top and name in skip_top_level:
                    skipped.append(f"{child}（构建工具，跳过）")
                    continue
                if name == "__pycache__":
                    skipped.append(f"{child}（字节码缓存，跳过）")
                    continue
                if child.is_symlink():
                    skipped.append(f"{child}（符号链接，跳过）")
                    continue
                kept_dirs.append(name)
            dirnames[:] = kept_dirs
            for name in sorted(filenames):
                child = root_path / name
                if child.is_symlink():
                    skipped.append(f"{child}（符号链接，跳过）")
                    continue
                rel = child.relative_to(source)
                target = dest / rel
                target.parent.mkdir(parents=True, exist_ok=True)
                if target.exists():
                    overridden.append(str(rel))
                shutil.copyfile(child, target)
                files += 1
                try:
                    total += target.stat().st_size
                except OSError:
                    continue

    return {
        "files": files,
        "bytes": total,
        "skipped": skipped,
        "overridden": overridden,
        "sources": [str(source) for source in sources],
    }


_LAUNCHER_TEMPLATE = Template(
    '''#!/usr/bin/env python
"""$name 组件启动器（由 desktop-local/scripts/build_component.py 生成，勿手改）。

它做三件事，只做三件事：

1. 把随包携带的 ``runtime/site-packages`` 加到 ``sys.path`` 最前面 —— 本地 core
   用 base 解释器启动 ``.py`` entry，不会替我们激活 venv；
2. 在 ``CHIRON_COMPONENT_HOST`` / ``CHIRON_COMPONENT_PORT``（core 借好的端口）上
   起一个最小 HTTP 服务；
3. ``/healthz`` 回 200（进程活着、端口收下了，core 的健康检查看这个），
   ``/info`` 回依赖导入的真实结果（导入失败也如实报，不假装成功）。

真实业务接口（索引 / 抽取）不在本批次范围内：这里只有健康与自检端点。
"""

from __future__ import annotations

import importlib
import json
import os
import sys
import threading
import traceback
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

NAME = "$name"
IMPORT_NAME = "$import_name"
VERSION = "$version"

HERE = Path(__file__).resolve().parent
SITE_PACKAGES = HERE / "runtime" / "site-packages"

_PROBE: dict[str, object] | None = None
_PROBE_LOCK = threading.Lock()


def bootstrap() -> None:
    """把随包携带的依赖树放到 sys.path 最前面（幂等）。"""
    if not SITE_PACKAGES.is_dir():
        return
    path = str(SITE_PACKAGES)
    if path not in sys.path:
        sys.path.insert(0, path)


def probe() -> dict[str, object]:
    """导入一次真实组件包并缓存结果。

    组件包的冷导入可能要十几秒（langextract 这种，尤其包里没预编译 .pyc 时），
    所以这个函数只该被 /info 与 --self-check 同步调用；/healthz 走 import_state()。
    """
    global _PROBE
    with _PROBE_LOCK:
        if _PROBE is not None:
            return _PROBE
        result: dict[str, object] = {"ok": False, "module": IMPORT_NAME, "error": "", "file": "", "version": ""}
        try:
            module = importlib.import_module(IMPORT_NAME)
            result["ok"] = True
            result["file"] = str(getattr(module, "__file__", "") or "")
            result["version"] = str(getattr(module, "__version__", "") or "")
        except BaseException as exc:  # 组件导入炸了也要能报出来，不能把进程带走
            result["error"] = f"{type(exc).__name__}: {exc}"
            result["traceback"] = traceback.format_exc()[-4000:]
        _PROBE = result
        return _PROBE


def import_state() -> dict[str, object]:
    """非阻塞视图：探测没跑完就说 pending，绝不让一次冷导入拖住健康检查。"""
    current = _PROBE
    if current is None:
        return {"ok": None, "pending": True, "module": IMPORT_NAME}
    return current


def warm_up() -> None:
    """后台把导入探测跑掉（daemon 线程，失败也不影响服务）。"""
    try:
        probe()
    except BaseException:
        pass


class Handler(BaseHTTPRequestHandler):
    server_version = "$name/" + VERSION

    def do_GET(self) -> None:  # noqa: N802 —— BaseHTTPRequestHandler 的约定
        path = self.path.split("?", 1)[0]
        if path in ("/healthz", "/health"):
            self.respond(200, {
                "status": "ok",
                "component": NAME,
                "version": VERSION,
                "pid": os.getpid(),
                "import": import_state(),
            })
            return
        if path == "/info":
            self.respond(200, {
                "component": NAME,
                "version": VERSION,
                "python": sys.version,
                "executable": sys.executable,
                "sitePackages": str(SITE_PACKAGES),
                "import": probe(),
            })
            return
        self.respond(404, {"error": "not_found", "path": path})

    def respond(self, status: int, payload: dict[str, object]) -> None:
        body = (json.dumps(payload, ensure_ascii=False) + "\\n").encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, fmt: str, *args: object) -> None:
        sys.stderr.write("%s %s\\n" % (NAME, fmt % args))
        sys.stderr.flush()


def main(argv: list[str]) -> int:
    bootstrap()
    if "--self-check" in argv:
        report = {
            "component": NAME,
            "version": VERSION,
            "python": sys.version,
            "sitePackages": str(SITE_PACKAGES),
            "sitePackagesExists": SITE_PACKAGES.is_dir(),
            "import": probe(),
        }
        print(json.dumps(report, ensure_ascii=False, indent=2))
        return 0 if report["import"]["ok"] else 1

    host = os.environ.get("CHIRON_COMPONENT_HOST") or "127.0.0.1"
    raw_port = os.environ.get("CHIRON_COMPONENT_PORT") or "0"
    try:
        port = int(raw_port)
    except ValueError:
        sys.stderr.write("%s CHIRON_COMPONENT_PORT 不是整数：%r\\n" % (NAME, raw_port))
        return 2
    threading.Thread(target=warm_up, name="import-probe", daemon=True).start()
    server = ThreadingHTTPServer((host, port), Handler)
    print(json.dumps({
        "event": "listening",
        "component": NAME,
        "version": VERSION,
        "host": host,
        "port": server.server_port,
    }), flush=True)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
'''
)


def write_launcher(path: Path, target: ComponentTarget) -> None:
    path.write_text(
        _LAUNCHER_TEMPLATE.substitute(
            name=target.name,
            import_name=target.import_name,
            version=target.version,
        ),
        encoding="utf-8",
    )
    if os.name != "nt":
        path.chmod(path.stat().st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)


def collect_payload_files(payload_root: Path) -> list[tuple[str, Path]]:
    entries: list[tuple[str, Path]] = []
    for root, dirnames, filenames in os.walk(payload_root, followlinks=False):
        root_path = Path(root)
        keep: list[str] = []
        for name in sorted(dirnames):
            child = root_path / name
            if child.is_symlink():
                _log(f"跳过符号链接目录：{child}")
                continue
            keep.append(name)
        dirnames[:] = keep
        for name in sorted(filenames):
            child = root_path / name
            if child.is_symlink():
                _log(f"跳过符号链接文件：{child}")
                continue
            rel = safe_entry_path(child.relative_to(payload_root).as_posix(), "payload 文件")
            entries.append((rel, child))
    entries.sort(key=lambda item: item[0])
    return entries


def check_payload_limits(entries: Sequence[tuple[str, Path]]) -> dict[str, Any]:
    total = 0
    oversized: list[str] = []
    for rel, path in entries:
        size = path.stat().st_size
        total += size
        if size > MAX_FILE_BYTES:
            oversized.append(f"{rel}（{size} 字节 > 上限 {MAX_FILE_BYTES}）")
    if oversized:
        raise BuildError("以下文件超过 manager 的单文件上限，装不进去：" + "；".join(oversized))
    if total > MAX_TOTAL_BYTES:
        raise BuildError(
            f"payload 解压总量 {total} 字节超过 manager 的上限 {MAX_TOTAL_BYTES} 字节；"
            "请裁剪依赖（例如去掉开发期依赖）或分组件拆包"
        )
    return {"files": len(entries), "uncompressedBytes": total}


def write_bundle(
    payload_root: Path,
    entries: Sequence[tuple[str, Path]],
    out_zip: Path,
    *,
    compresslevel: int = 6,
) -> dict[str, Any]:
    out_zip.parent.mkdir(parents=True, exist_ok=True)
    with zipfile.ZipFile(out_zip, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=compresslevel) as archive:
        for rel, path in entries:
            info = zipfile.ZipInfo(rel, date_time=(1980, 1, 1, 0, 0, 0))
            info.compress_type = zipfile.ZIP_DEFLATED
            info.external_attr = (stat.S_IFREG | 0o644) << 16
            with path.open("rb") as source, archive.open(info, "w") as sink:
                shutil.copyfileobj(source, sink, 1024 * 1024)

    with zipfile.ZipFile(out_zip) as archive:
        infos = [info for info in archive.infolist() if not info.is_dir()]
        compressed = sum(info.compress_size for info in infos)
        uncompressed = sum(info.file_size for info in infos)
    size = out_zip.stat().st_size
    return {
        "path": str(out_zip),
        "bytes": size,
        "sha256": sha256_file(out_zip),
        "entries": len(infos),
        "compressedBytes": compressed,
        "uncompressedBytes": uncompressed,
    }


def validate_bundle(bundle: Path, *, entry: str) -> list[str]:
    problems: list[str] = []
    try:
        archive = zipfile.ZipFile(bundle)
    except (OSError, zipfile.BadZipFile) as exc:
        return [f"归档打不开：{bundle}（{exc}）"]

    with archive:
        names: set[str] = set()
        total = 0
        for info in archive.infolist():
            if info.is_dir():
                continue
            mode = (info.external_attr >> 16) & 0o170000
            if mode == stat.S_IFLNK:
                problems.append(f"归档含符号链接（manager 会整包拒绝）：{info.filename}")
            try:
                rel = safe_entry_path(info.filename, "归档条目")
            except BuildError as exc:
                problems.append(f"归档含不安全条目：{exc}")
                continue
            names.add(rel)
            if info.file_size > MAX_FILE_BYTES:
                problems.append(f"条目超过单文件上限：{rel}（{info.file_size} 字节）")
            total += info.file_size
        if total > MAX_TOTAL_BYTES:
            problems.append(f"解压总量 {total} 字节超过上限 {MAX_TOTAL_BYTES} 字节")
        try:
            entry_rel = safe_entry_path(entry, "manifest.entry")
        except BuildError as exc:
            problems.append(f"entry 不合法：{exc}")
        else:
            if entry_rel not in names:
                problems.append(f"entry 不在归档里：{entry_rel}")
    return problems


def build_manifest(target: ComponentTarget, version: str, archive: dict[str, Any]) -> dict[str, Any]:
    return {
        "name": target.name,
        "version": version,
        "entry": LAUNCHER_NAME,
        "args": list(target.args),
        "files": [{"path": BUNDLE_NAME, "sha256": archive["sha256"]}],
        "sha256": archive["sha256"],
        "health": {"path": target.health_path, "timeoutMs": target.health_timeout_ms},
        "description": target.description,
        "builtWith": "desktop-local/scripts/build_component.py",
    }


@dataclass(frozen=True)
class BuildOptions:
    name: str
    out: Path
    python: str = sys.executable
    requirements: Path | None = None
    version: str | None = None
    skip_install: bool = False
    no_venv: bool = False
    extra_site_packages: tuple[Path, ...] = field(default_factory=tuple)
    find_links: tuple[Path, ...] = field(default_factory=tuple)
    offline: bool = False
    compresslevel: int = 6
    keep_work: bool = False
    work_dir: Path | None = None


def build(
    options: BuildOptions,
    *,
    installer: Callable[[Path, Path], None] | None = None,
) -> dict[str, Any]:
    target = target_for(options.name)
    version = str(options.version or target.version).strip()
    if not VERSION_RE.match(version):
        raise BuildError(f"manifest.version 不合法：{version!r}（只允许字母数字与 . _ + -）")

    requirements = options.requirements or (REQUIREMENTS_DIR / target.requirements)
    requirements = Path(requirements)
    install = installer or functools.partial(
        install_requirements,
        find_links=options.find_links,
        offline=options.offline,
    )
    if not options.no_venv and not options.skip_install and not requirements.is_file():
        raise BuildError(f"依赖锁文件不存在：{requirements}（用 --requirements 指定，或加 --no-venv 跳过依赖）")

    started = time.monotonic()
    timings: dict[str, float] = {}
    work = Path(options.work_dir) if options.work_dir else Path(tempfile.mkdtemp(prefix=f"chiron-{target.name}-"))
    work.mkdir(parents=True, exist_ok=True)
    payload = work / "payload"
    if payload.exists():
        shutil.rmtree(payload)
    payload.mkdir(parents=True)

    site_dirs: list[Path] = []
    lock_text = ""
    venv_info: dict[str, Any] = {"used": False}
    copied: dict[str, Any] = {"files": 0, "bytes": 0, "skipped": [], "overridden": [], "sources": []}

    try:
        if not options.no_venv:
            step = time.monotonic()
            venv_dir = work / "venv"
            venv_py = create_venv(options.python, venv_dir)
            timings["venv"] = round(time.monotonic() - step, 2)
            venv_info = {"used": True, "dir": str(venv_dir), "python": str(venv_py)}

            if not options.skip_install:
                step = time.monotonic()
                install(venv_py, requirements)
                timings["install"] = round(time.monotonic() - step, 2)
                lock_text = pip_freeze(venv_py)
            site_dirs = venv_site_packages(venv_py)
            _log(f"venv site-packages：{', '.join(str(item) for item in site_dirs) or '（空）'}")

        all_site_dirs = [*site_dirs, *options.extra_site_packages]

        step = time.monotonic()
        if all_site_dirs:
            copied = copy_site_packages(all_site_dirs, payload / RUNTIME_DIR / SITE_PACKAGES_DIR)
        else:
            (payload / RUNTIME_DIR / SITE_PACKAGES_DIR).mkdir(parents=True, exist_ok=True)

        if lock_text:
            (payload / RUNTIME_DIR / LOCK_NAME).write_text(lock_text, encoding="utf-8")

        write_launcher(payload / LAUNCHER_NAME, target)

        build_info = {
            "component": target.name,
            "version": version,
            "entry": LAUNCHER_NAME,
            "importName": target.import_name,
            "builtAt": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
            "builtWith": "desktop-local/scripts/build_component.py",
            "buildPython": sys.version,
            "buildExecutable": sys.executable,
            "basePython": options.python,
            "platform": sys.platform,
            "requiresPython": ">=3.10",
            "requirements": str(requirements) if not options.no_venv else "",
            "dependencies": {
                "files": copied["files"],
                "bytes": copied["bytes"],
                "skipped": len(copied["skipped"]),
            },
            "warnings": [
                "runtime/site-packages 是纯文件拷贝：C 扩展（.pyd/.so）与解释器版本、平台绑定，"
                "必须在目标平台用目标 Python 版本构建",
            ],
        }
        (payload / RUNTIME_DIR / BUILD_INFO_NAME).write_text(
            json.dumps(build_info, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
        )
        timings["payload"] = round(time.monotonic() - step, 2)

        step = time.monotonic()
        entries = collect_payload_files(payload)
        if not entries:
            raise BuildError("payload 为空，没什么可打包的")
        limits = check_payload_limits(entries)
        bundle = write_bundle(payload, entries, work / BUNDLE_NAME, compresslevel=options.compresslevel)
        problems = validate_bundle(Path(bundle["path"]), entry=LAUNCHER_NAME)
        if problems:
            raise BuildError("自检未通过：" + "；".join(problems))
        timings["bundle"] = round(time.monotonic() - step, 2)

        out_dir = Path(options.out) / target.name
        out_dir.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(bundle["path"], out_dir / BUNDLE_NAME)
        manifest = build_manifest(target, version, bundle)
        manifest = sign_manifest_payload(manifest)
        (out_dir / MANIFEST_NAME).write_text(
            json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
        )
    finally:
        if options.keep_work:
            _log(f"保留构建临时目录：{work}")
        else:
            shutil.rmtree(work, ignore_errors=True)

    elapsed = round(time.monotonic() - started, 2)
    return {
        "name": target.name,
        "version": version,
        "out": str(out_dir),
        "manifest": str(out_dir / MANIFEST_NAME),
        "bundle": {
            "path": str(out_dir / BUNDLE_NAME),
            "bytes": bundle["bytes"],
            "sha256": bundle["sha256"],
            "entries": bundle["entries"],
            "uncompressedBytes": bundle["uncompressedBytes"],
        },
        "entry": LAUNCHER_NAME,
        "files": limits["files"],
        "payloadBytes": limits["uncompressedBytes"],
        "sitePackages": {
            "files": copied["files"],
            "bytes": copied["bytes"],
            "skipped": len(copied["skipped"]),
            "skippedSample": copied["skipped"][:10],
            "overridden": len(copied["overridden"]),
            "sources": copied["sources"],
        },
        "venv": venv_info,
        "timings": timings,
        "elapsedSeconds": elapsed,
        "compressionRatio": round(bundle["uncompressedBytes"] / bundle["bytes"], 2) if bundle["bytes"] else 0,
    }


def verify_package(package_dir: Path, *, name: str | None = None) -> dict[str, Any]:
    package_dir = Path(package_dir)
    manifest_path = package_dir / MANIFEST_NAME
    if not manifest_path.is_file():
        raise BuildError(f"没有 manifest：{manifest_path}")
    try:
        raw = json.loads(manifest_path.read_text("utf-8"))
    except (OSError, ValueError) as exc:
        raise BuildError(f"manifest 不是合法 JSON：{manifest_path}（{exc}）") from exc
    if not isinstance(raw, dict):
        raise BuildError("manifest 必须是 JSON 对象")

    problems: list[str] = []
    manifest_name = str(raw.get("name") or "")
    if name and manifest_name != name:
        problems.append(f"manifest.name（{manifest_name}）与请求的组件（{name}）不一致")
    if manifest_name not in TARGETS:
        problems.append(f"manifest.name 不在受管组件表里：{manifest_name!r}")
    version = str(raw.get("version") or "")
    if not VERSION_RE.match(version):
        problems.append(f"manifest.version 不合法：{version!r}")

    raw_files = raw.get("files")
    if not isinstance(raw_files, list) or not raw_files:
        raise BuildError("manifest.files 必须是非空数组")

    archived: list[Path] = []
    for item in raw_files:
        if isinstance(item, str):
            rel, digest = item, str(raw.get("sha256") or "")
        elif isinstance(item, dict):
            rel = str(item.get("path") or "")
            digest = str(item.get("sha256") or raw.get("sha256") or "")
        else:
            problems.append("manifest.files 里有非法项（既不是字符串也不是对象）")
            continue
        try:
            rel = safe_entry_path(rel, "manifest.files 里的文件")
        except BuildError as exc:
            problems.append(str(exc))
            continue
        digest = digest.strip().lower()
        if digest.startswith("sha256:"):
            digest = digest.split(":", 1)[1].strip()
        if not HEX_RE.match(digest):
            problems.append(f"{rel} 的 sha256 不是 64 位十六进制：{digest!r}")
            continue
        target_file = package_dir / rel
        if not target_file.is_file():
            problems.append(f"缺文件：{target_file}")
            continue
        actual = sha256_file(target_file)
        if actual != digest:
            problems.append(f"{rel} 校验不符：期望 {digest}，实际 {actual}")
        archived.append(target_file)

    entry = str(raw.get("entry") or "")
    for candidate in archived:
        if candidate.suffix.lower() == ".zip":
            problems += validate_bundle(candidate, entry=entry or LAUNCHER_NAME)

    if problems:
        raise BuildError("产物校验失败：" + "；".join(problems))

    return {
        "name": manifest_name,
        "version": version,
        "dir": str(package_dir),
        "entry": entry,
        "files": [str(item) for item in archived],
        "bytes": sum(item.stat().st_size for item in archived),
        "ok": True,
    }


def parse_args(argv: Sequence[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(
        prog="build_component.py",
        description="构建 PageIndex / LangExtract 组件包（产出组件源目录布局 <out>/<name>/）",
    )
    parser.add_argument("--name", required=True, choices=sorted(TARGETS), help="组件名")
    parser.add_argument(
        "--out",
        type=Path,
        default=DEFAULT_OUT,
        help=f"组件源根目录（默认 {DEFAULT_OUT}）",
    )
    parser.add_argument("--python", default=sys.executable, help="建 venv 用的基础解释器（默认当前解释器）")
    parser.add_argument("--requirements", type=Path, default=None, help="依赖锁文件（默认 scripts/components/<name>.requirements.txt）")
    parser.add_argument("--version", default=None, help="覆盖 manifest.version（默认取组件包版本）")
    parser.add_argument("--no-venv", action="store_true", help="不建 venv、不装依赖（离线冒烟用）")
    parser.add_argument("--skip-install", action="store_true", help="建 venv 但不 pip install")
    parser.add_argument(
        "--extra-site-packages",
        action="append",
        default=[],
        type=Path,
        metavar="DIR",
        help="额外并入的 site-packages 目录（可重复；离线 wheel 用）",
    )
    parser.add_argument("--compresslevel", type=int, default=6, help="zip 压缩级别 0-9（默认 6）")
    parser.add_argument(
        "--find-links",
        action="append",
        default=[],
        type=Path,
        metavar="DIR",
        help="额外给 pip 的本地 wheel 目录（可重复；CI 缓存 / 离线构建用）",
    )
    parser.add_argument("--offline", action="store_true", help="pip 加 --no-index：只从 --find-links 装，不联网")
    parser.add_argument("--keep-work", action="store_true", help="保留构建临时目录（排查用）")
    parser.add_argument("--verify", action="store_true", help="只校验 <out>/<name> 现有产物，不构建")
    return parser.parse_args(argv)


def main(argv: Sequence[str] | None = None) -> int:
    args = parse_args(argv)
    if not 0 <= args.compresslevel <= 9:
        _log(f"--compresslevel 必须在 0-9 之间：{args.compresslevel}")
        return 2
    try:
        if args.verify:
            report = verify_package(Path(args.out) / args.name, name=args.name)
        else:
            options = BuildOptions(
                name=args.name,
                out=Path(args.out),
                python=args.python,
                requirements=args.requirements,
                version=args.version,
                skip_install=args.skip_install,
                no_venv=args.no_venv,
                extra_site_packages=tuple(args.extra_site_packages),
                find_links=tuple(args.find_links),
                offline=args.offline,
                compresslevel=args.compresslevel,
                keep_work=args.keep_work,
            )
            report = build(options)
    except BuildError as exc:
        _log(f"失败：{exc}")
        return 1
    print(json.dumps(report, ensure_ascii=False, indent=2))
    _log("完成" if args.verify else f"完成：{report['bundle']['bytes']} 字节，sha256 {report['bundle']['sha256'][:12]}…")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
