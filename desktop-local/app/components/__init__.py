from __future__ import annotations

from typing import Any

from app.components.langextract import COMPONENT as LANGEXTRACT
from app.components.manager import (
    ENV_BASE_URL,
    ENV_BASE_URL_LOCAL,
    ENV_NODE,
    ENV_PYTHON,
    INSTALLED_NAME,
    MANIFEST_NAME,
    AlreadyRunningError,
    ComponentError,
    ComponentManager,
    ComponentManifest,
    ComponentSource,
    ComponentSpec,
    FileSpec,
    IntegrityFailedError,
    InvalidComponentNameError,
    ManifestInvalidError,
    NotInSourceError,
    NotInstalledError,
    SourceUnavailableError,
    SourceUnconfiguredError,
    StartFailedError,
    UnknownComponentError,
    UnsafeEntryError,
    UnsupportedEntryError,
    default_specs,
    parse_manifest,
    resolve_source,
    safe_component_name,
    safe_relative,
    sha256_hex,
)
from app.components.pageindex import COMPONENT as PAGEINDEX

COMPONENT_SPECS: tuple[ComponentSpec, ...] = (PAGEINDEX, LANGEXTRACT)
COMPONENT_NAMES: tuple[str, ...] = tuple(spec.name for spec in COMPONENT_SPECS)


def spec_for(name: str) -> ComponentSpec:
    token = safe_component_name(name)
    for spec in COMPONENT_SPECS:
        if spec.name == token:
            return spec
    raise UnknownComponentError(f"未知组件：{name}（可选：{' / '.join(COMPONENT_NAMES)}）")


def describe(settings: Any = None, *, manager: ComponentManager | None = None) -> dict[str, Any]:
    instance = manager or ComponentManager(settings)
    return {"source": instance.source_summary(), "components": instance.list()}


__all__ = [
    "COMPONENT_NAMES",
    "COMPONENT_SPECS",
    "ENV_BASE_URL",
    "ENV_BASE_URL_LOCAL",
    "ENV_NODE",
    "ENV_PYTHON",
    "INSTALLED_NAME",
    "LANGEXTRACT",
    "MANIFEST_NAME",
    "PAGEINDEX",
    "AlreadyRunningError",
    "ComponentError",
    "ComponentManager",
    "ComponentManifest",
    "ComponentSource",
    "ComponentSpec",
    "FileSpec",
    "IntegrityFailedError",
    "InvalidComponentNameError",
    "ManifestInvalidError",
    "NotInSourceError",
    "NotInstalledError",
    "SourceUnavailableError",
    "SourceUnconfiguredError",
    "StartFailedError",
    "UnknownComponentError",
    "UnsafeEntryError",
    "UnsupportedEntryError",
    "default_specs",
    "describe",
    "parse_manifest",
    "resolve_source",
    "safe_component_name",
    "safe_relative",
    "sha256_hex",
    "spec_for",
]
