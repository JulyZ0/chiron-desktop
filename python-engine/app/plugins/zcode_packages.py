from __future__ import annotations

import hashlib
import json
import logging
import os
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

logger = logging.getLogger(__name__)

BUNDLED_PLUGINS_ENV = "CHIRON_ZCODE_PLUGINS_PATH"

SCHEMA_VERSION = 1

LICENSE_OK = "ok"
LICENSE_BLOCKED = "blocked"


@dataclass(frozen=True)
class ZcodePackage:

    name: str
    version: str
    license: str
    license_status: str
    tier: str
    path: Path | None
    skills: str | None
    commands: str | None
    mcp: dict[str, Any] | None
    ui: dict[str, Any] | None
    sha256: str | None
    blocked_reason: str = ""
    load_error: str = ""
    relative_path: str = ""

    @property
    def loadable(self) -> bool:
        return (
            self.license_status == LICENSE_OK
            and self.path is not None
            and not self.load_error
        )

    def descriptor(self) -> dict[str, Any]:
        return {
            "name": self.name,
            "version": self.version,
            "license": self.license,
            "license_status": self.license_status,
            "tier": self.tier,
            "skills": self.skills,
            "commands": self.commands,
            "mcp": self.mcp is not None,
            "ui": self.ui is not None,
            "ui_meta": self.ui,
            "sha256": self.sha256,
            "loadable": self.loadable,
            "blocked_reason": self.blocked_reason,
            "load_error": self.load_error,
        }


@dataclass
class _CacheEntry:
    mtime_ns: int
    packages: list[ZcodePackage] = field(default_factory=list)


_CACHE: dict[tuple[str, bool], _CacheEntry] = {}


def bundled_plugins_root() -> Path | None:
    override = os.getenv(BUNDLED_PLUGINS_ENV, "").strip()
    if override:
        root = Path(override)
    else:
        root = Path(__file__).resolve().parents[3] / "bundled" / "zcode-plugins"
    if not root.is_dir():
        logger.warning("ZCode 插件包目录不存在：%s（内置插件技能不会加载）", root)
        return None
    return root


def tree_hash(package_dir: Path) -> str:
    digest = hashlib.sha256()
    entries = sorted(
        (
            (file.relative_to(package_dir).as_posix(), file)
            for file in package_dir.rglob("*")
            if file.is_file()
        ),
        key=lambda item: item[0],
    )
    for rel, file in entries:
        digest.update(rel.encode("utf-8"))
        digest.update(b"\0")
        data = file.read_bytes()
        if b"\0" not in data:
            data = data.replace(b"\r\n", b"\n")
        digest.update(data)
        digest.update(b"\0")
    return digest.hexdigest()


def _safe_package_dir(root: Path, raw: str) -> Path | None:
    rel = Path(raw)
    if rel.is_absolute() or ".." in rel.parts:
        return None
    target = (root / rel).resolve()
    try:
        target.relative_to(root.resolve())
    except ValueError:
        return None
    return target if target.is_dir() else None


def _parse_package(raw: Any, root: Path, *, verify: bool) -> ZcodePackage | None:
    if not isinstance(raw, dict):
        logger.warning("ZCode 插件 manifest 条目不是对象，已跳过")
        return None
    name = str(raw.get("name") or "").strip()
    version = str(raw.get("version") or "").strip()
    license_name = str(raw.get("license") or "").strip()
    status = str(raw.get("license_status") or "").strip()
    if not name or not version or not license_name or status not in {LICENSE_OK, LICENSE_BLOCKED}:
        logger.warning("ZCode 插件 manifest 条目缺字段，已跳过：%r", raw)
        return None

    raw_path = str(raw.get("path") or "").strip()
    package_dir = _safe_package_dir(root, raw_path) if raw_path else None
    load_error = ""
    if raw_path and package_dir is None:
        load_error = "package path missing or outside bundled root"

    expected_hash = str(raw.get("sha256") or "").strip()
    if verify and package_dir is not None:
        if expected_hash:
            actual = tree_hash(package_dir)
            if actual != expected_hash:
                load_error = f"sha256 mismatch: expected {expected_hash}, got {actual}"
        else:
            logger.warning(
                "ZCode 插件包 %s@%s 有内容目录但缺 sha256，未做完整性校验：%s",
                name,
                version,
                package_dir,
            )

    skills = raw.get("skills")
    commands = raw.get("commands")
    mcp = raw.get("mcp")
    ui = raw.get("ui")
    return ZcodePackage(
        name=name,
        version=version,
        license=license_name,
        license_status=status,
        tier=str(raw.get("tier") or "skill"),
        path=package_dir,
        skills=str(skills) if isinstance(skills, str) and skills else None,
        commands=str(commands) if isinstance(commands, str) and commands else None,
        mcp=mcp if isinstance(mcp, dict) else None,
        ui=ui if isinstance(ui, dict) else None,
        sha256=expected_hash or None,
        blocked_reason=str(raw.get("blocked_reason") or ""),
        load_error=load_error,
        relative_path=raw_path,
    )


def _load_uncached(root: Path, *, verify: bool) -> list[ZcodePackage]:
    manifest_path = root / "manifest.json"
    try:
        manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
    except FileNotFoundError:
        logger.warning("ZCode 插件 manifest 不存在：%s", manifest_path)
        return []
    except (OSError, ValueError) as exc:
        logger.warning("ZCode 插件 manifest 读取失败：%s（%s）", manifest_path, exc)
        return []

    if not isinstance(manifest, dict) or manifest.get("schema_version") != SCHEMA_VERSION:
        logger.warning(
            "ZCode 插件 manifest schema_version 不匹配（期望 %s）：%s",
            SCHEMA_VERSION,
            manifest_path,
        )
        return []

    entries = manifest.get("plugins")
    if not isinstance(entries, list):
        logger.warning("ZCode 插件 manifest 缺少 plugins 数组：%s", manifest_path)
        return []

    out: list[ZcodePackage] = []
    for raw in entries:
        parsed = _parse_package(raw, root, verify=verify)
        if parsed is not None:
            if parsed.load_error:
                logger.warning(
                    "ZCode 插件包 %s@%s 校验失败，不加载：%s",
                    parsed.name,
                    parsed.version,
                    parsed.load_error,
                )
            out.append(parsed)
    return out


def load_packages(root: Path | None = None, *, verify: bool = True) -> list[ZcodePackage]:
    resolved = root or bundled_plugins_root()
    if resolved is None:
        return []
    manifest_path = resolved / "manifest.json"
    try:
        mtime = manifest_path.stat().st_mtime_ns
    except OSError:
        mtime = 0
    key = (str(resolved.resolve()), verify)
    cached = _CACHE.get(key)
    if cached is not None and cached.mtime_ns == mtime:
        return cached.packages
    packages = _load_uncached(resolved, verify=verify)
    _CACHE[key] = _CacheEntry(mtime_ns=mtime, packages=packages)
    return packages


def enabled_skill_roots(root: Path | None = None) -> list[Path]:
    out: list[Path] = []
    for pkg in load_packages(root):
        if not pkg.loadable or not pkg.skills or pkg.path is None:
            continue
        skill_root = pkg.path / pkg.skills
        if skill_root.is_dir():
            out.append(skill_root)
        else:
            logger.warning(
                "ZCode 插件 %s@%s 声明了 skills=%r，但目录不存在：%s",
                pkg.name,
                pkg.version,
                pkg.skills,
                skill_root,
            )
    return out


def package_descriptors(root: Path | None = None) -> list[dict[str, Any]]:
    return [pkg.descriptor() for pkg in load_packages(root)]
