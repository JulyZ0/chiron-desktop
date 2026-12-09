from __future__ import annotations

import logging
from pathlib import Path

from app.plugins.descriptor import (
    PROVIDE_COMMAND,
    PROVIDE_SKILL,
    SOURCE_BUILTIN,
    ExtensionDescriptor,
    ExtensionIntegrity,
)

logger = logging.getLogger(__name__)

_DEPLOYMENT: list[ExtensionDescriptor] = []


def record_deployment_descriptors(descriptors: list[ExtensionDescriptor] | None) -> None:
    _DEPLOYMENT.clear()
    _DEPLOYMENT.extend(descriptors or [])


def reset_deployment_descriptors() -> None:
    _DEPLOYMENT.clear()


def deployment_descriptors() -> list[ExtensionDescriptor]:
    return list(_DEPLOYMENT)


def builtin_descriptors(root: Path | None = None) -> list[ExtensionDescriptor]:
    from app.plugins.zcode_commands import load_commands
    from app.plugins.zcode_packages import enabled_skill_roots, load_packages

    try:
        skill_roots = {str(p.resolve()) for p in enabled_skill_roots(root)}
        command_plugins = {c.plugin for c in load_commands(root)}
        packages = load_packages(root)
    except Exception as exc:  # noqa: BLE001 — 诊断端点不能因内置目录异常整体失败
        logger.warning("builtin extension descriptors unavailable: %s", exc)
        return []

    out: list[ExtensionDescriptor] = []
    for pkg in packages:
        provides: list[str] = []
        if pkg.loadable and pkg.skills and pkg.path is not None:
            if str((pkg.path / pkg.skills).resolve()) in skill_roots:
                provides.append(PROVIDE_SKILL)
        if pkg.name in command_plugins:
            provides.append(PROVIDE_COMMAND)
        out.append(
            ExtensionDescriptor(
                id=pkg.name,
                version=pkg.version,
                source=SOURCE_BUILTIN,
                provides=tuple(provides),
                entry=pkg.relative_path,
                integrity=ExtensionIntegrity(sha256=pkg.sha256 or ""),
                executable=False,
            )
        )
    return out


def all_descriptors(root: Path | None = None) -> list[ExtensionDescriptor]:
    return [*deployment_descriptors(), *builtin_descriptors(root)]


__all__ = [
    "all_descriptors",
    "builtin_descriptors",
    "deployment_descriptors",
    "record_deployment_descriptors",
    "reset_deployment_descriptors",
]
