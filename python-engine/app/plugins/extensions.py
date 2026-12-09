from __future__ import annotations

import importlib.util
import json
import logging
from collections.abc import Awaitable, Callable, Iterable, Mapping
from dataclasses import dataclass, field
from pathlib import Path
from types import ModuleType
from typing import TYPE_CHECKING, Any, cast

from app.backends.composite import CompositeBackend
from app.backends.protocol import BackendProtocol
from app.config import settings
from app.plugins.descriptor import (
    EXECUTABLE_PROVIDES,
    KNOWN_PROVIDES,
    PROVIDE_ROUTE,
    PROVIDE_TOOL,
    ExtensionDescriptor,
)
from app.plugins.descriptor import SOURCE_DEPLOYMENT as _DESCRIPTOR_SOURCE_DEPLOYMENT

_NO_REGISTRATION_POINT: frozenset[str] = frozenset({"provider", "interceptor", "theme"})

if TYPE_CHECKING:
    from app.tools.registry import ToolRegistry

logger = logging.getLogger(__name__)

OWNER_DEPLOYMENT = "deployment"
OWNER_TENANT = "tenant"

SOURCE_DEPLOYMENT = "deployment"

MANIFEST_NAME = "extensions.json"


class ExtensionError(Exception):
    pass


class TenantExtensionError(Exception):
    pass


class UnsupportedProvideError(ExtensionError):
    pass




@dataclass
class LoadReport:

    loaded_tools: list[str] = field(default_factory=list)
    loaded_routes: list[str] = field(default_factory=list)
    errors: list[str] = field(default_factory=list)
    descriptors: list[ExtensionDescriptor] = field(default_factory=list)

    @property
    def ok(self) -> bool:
        return not self.errors




def _normalize_mount(mount: str) -> str:
    trimmed = mount.strip().strip("/")
    return "/" if not trimmed else f"/{trimmed}/"


class DeploymentExtensions:

    def __init__(self) -> None:
        self._routes: dict[str, BackendProtocol] = {}

    def register_backend_route(self, mount: str, backend: BackendProtocol) -> None:
        self._routes[_normalize_mount(mount)] = backend

    @property
    def routes(self) -> dict[str, BackendProtocol]:
        return dict(self._routes)

    def build_backend(self, default: BackendProtocol) -> CompositeBackend:
        return CompositeBackend(default, dict(self._routes))


def _resolve_within_root(root: Path, rel: str) -> Path:
    candidate = (root / rel).resolve()
    if not candidate.is_relative_to(root):
        raise ExtensionError(f"path {rel!r} escapes the deployment directory")
    if not candidate.is_file():
        raise ExtensionError(f"path {rel!r} is not a readable file in the deployment directory")
    return candidate


def _load_module_within(root: Path, rel: str) -> ModuleType:
    target = _resolve_within_root(root, rel)
    spec = importlib.util.spec_from_file_location(f"_chiron_deploy_ext_{target.stem}", target)
    if spec is None or spec.loader is None:  # pragma: no cover — 路径已确认是文件
        raise ExtensionError(f"cannot load module from {rel!r}")
    module = importlib.util.module_from_spec(spec)
    try:
        spec.loader.exec_module(module)
    except Exception as exc:  # noqa: BLE001 — 部署扩展自身的错误不该冒泡到引擎启动
        raise ExtensionError(f"module {rel!r} failed to import: {exc}") from exc
    return module


def _resolve_attr(root: Path, spec: Any) -> Any:
    if not isinstance(spec, str) or ":" not in spec:
        raise ExtensionError(
            f"invalid module reference {spec!r} (expected 'relative/path.py:attr')"
        )
    rel, attr = spec.rsplit(":", 1)
    module = _load_module_within(root, rel)
    try:
        obj = getattr(module, attr)
    except AttributeError as exc:
        raise ExtensionError(f"attribute {attr!r} not found in {rel!r}") from exc
    if not callable(obj):
        raise ExtensionError(f"{spec!r} does not resolve to a callable")
    return obj


def _as_list(value: Any) -> list[Any]:
    return list(value) if isinstance(value, list) else []


def _check_manifest_provides(data: dict[str, Any], manifest: Path) -> None:
    declared = data.get("provides")
    if declared is None:
        return
    if not isinstance(declared, list):
        raise UnsupportedProvideError(
            f"deployment manifest {manifest}: 'provides' must be a list of capability names, "
            f"got {type(declared).__name__}"
        )
    for raw in declared:
        if not isinstance(raw, str) or not raw.strip():
            raise UnsupportedProvideError(
                f"deployment manifest {manifest}: 'provides' contains a non-string or empty entry: "
                f"{raw!r}"
            )
        capability = raw.strip()
        if capability not in EXECUTABLE_PROVIDES:
            if capability in _NO_REGISTRATION_POINT:
                why = (
                    "该能力尚无登记点（引擎在部署级清单里只接了 "
                    f"{sorted(EXECUTABLE_PROVIDES)}）"
                )
            elif capability in KNOWN_PROVIDES:
                why = (
                    "引擎认得该能力，但部署级清单没有它的登记点（这类能力由内置包声明，"
                    f"不走 extensions.json；此处只能接 {sorted(EXECUTABLE_PROVIDES)}）"
                )
            else:
                why = f"未知能力名（引擎已知能力：{sorted(KNOWN_PROVIDES)}）"
            raise UnsupportedProvideError(
                f"deployment manifest {manifest}: provides {capability!r} is not supported by the "
                f"engine — {why}；声明了就说明预期它被接入，静默忽略会让你以为部署成功"
            )


def _load_tools(
    entries: list[Any], root: Path, registry: ToolRegistry, report: LoadReport
) -> None:
    for item in entries:
        if not isinstance(item, dict):
            report.errors.append(f"tool entry is not an object: {item!r}")
            continue
        name = item.get("name")
        if not isinstance(name, str) or not name.strip():
            report.errors.append("tool entry missing a non-empty 'name'")
            continue
        try:
            handler = cast("Callable[..., Awaitable[Any]]", _resolve_attr(root, item.get("handler")))
        except ExtensionError as exc:
            report.errors.append(f"tool {name!r}: {exc}")
            continue
        description_raw = item.get("description")
        parameters_raw = item.get("parameters")
        description: str = description_raw if isinstance(description_raw, str) else ""
        parameters: dict[str, Any] = (
            parameters_raw if isinstance(parameters_raw, dict) else {"type": "object"}
        )
        registry.register(name, description, parameters, handler, source=SOURCE_DEPLOYMENT)
        report.loaded_tools.append(name)
        report.descriptors.append(
            ExtensionDescriptor(
                id=name,
                version="",
                source=_DESCRIPTOR_SOURCE_DEPLOYMENT,
                provides=(PROVIDE_TOOL,),
                entry=str(item.get("handler") or ""),
            )
        )


def _load_backend_routes(
    entries: list[Any], root: Path, extensions: DeploymentExtensions, report: LoadReport
) -> None:
    for item in entries:
        if not isinstance(item, dict):
            report.errors.append(f"backend route entry is not an object: {item!r}")
            continue
        mount = item.get("mount")
        if not isinstance(mount, str) or not mount.strip():
            report.errors.append("backend route entry missing a non-empty 'mount'")
            continue
        try:
            factory = cast("Callable[[], BackendProtocol]", _resolve_attr(root, item.get("factory")))
        except ExtensionError as exc:
            report.errors.append(f"backend route {mount!r}: {exc}")
            continue
        try:
            backend = factory()
        except Exception as exc:  # noqa: BLE001 — 工厂失败只让这条路由失效
            report.errors.append(f"backend route {mount!r}: factory failed: {exc}")
            continue
        if backend is None:
            report.errors.append(f"backend route {mount!r}: factory returned None")
            continue
        extensions.register_backend_route(mount, backend)
        normalized = _normalize_mount(mount)
        report.loaded_routes.append(normalized)
        report.descriptors.append(
            ExtensionDescriptor(
                id=normalized,
                version="",
                source=_DESCRIPTOR_SOURCE_DEPLOYMENT,
                provides=(PROVIDE_ROUTE,),
                entry=str(item.get("factory") or ""),
            )
        )


def load_deployment_extensions(
    root: str | Path,
    *,
    registry: ToolRegistry,
    extensions: DeploymentExtensions,
    manifest_name: str = MANIFEST_NAME,
) -> LoadReport:
    report = LoadReport()
    root_path = Path(root).resolve()
    manifest = root_path / manifest_name
    try:
        data = json.loads(manifest.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as exc:
        report.errors.append(f"cannot read deployment manifest {manifest}: {exc}")
        logger.warning("deployment extensions manifest unreadable: %s", exc)
        return report
    if not isinstance(data, dict):
        report.errors.append(f"deployment manifest {manifest} must be a JSON object")
        return report
    _check_manifest_provides(data, manifest)
    _load_tools(_as_list(data.get("tools")), root_path, registry, report)
    _load_backend_routes(_as_list(data.get("backends")), root_path, extensions, report)
    return report


def load_deployment_extensions_from_settings(
    registry: ToolRegistry,
    *,
    extensions: DeploymentExtensions | None = None,
) -> LoadReport | None:
    if not getattr(settings, "deploy_extensions_enabled", False):
        return None
    raw_dir = getattr(settings, "deploy_extensions_dir", "") or ""
    if not str(raw_dir).strip():
        logger.warning(
            "deploy_extensions_enabled=true but deploy_extensions_dir is empty; nothing loaded"
        )
        return None
    ext = extensions if extensions is not None else DeploymentExtensions()
    return load_deployment_extensions(str(raw_dir), registry=registry, extensions=ext)




@dataclass(frozen=True)
class TenantCapabilities:

    enabled_tools: tuple[str, ...] = ()
    prompt_fragments: tuple[str, ...] = ()
    backend_routes: Mapping[str, str] = field(default_factory=dict)
    mcp_servers: tuple[str, ...] = ()


def _reject_executables(value: Any) -> None:
    if callable(value):
        raise TenantExtensionError(
            "tenant extensions must be declarative data; executable/callable values "
            "are not allowed (use an MCP server or a plugin sandbox instead)"
        )
    if isinstance(value, Mapping):
        for key, item in value.items():
            _reject_executables(key)
            _reject_executables(item)
    elif isinstance(value, (list, tuple, set, frozenset)):
        for item in value:
            _reject_executables(item)


def _string_list(value: Any) -> list[str]:
    if not isinstance(value, list):
        return []
    return [item.strip() for item in value if isinstance(item, str) and item.strip()]


def _string_map(value: Any) -> dict[str, str]:
    if not isinstance(value, Mapping):
        return {}
    result: dict[str, str] = {}
    for key, item in value.items():
        if isinstance(key, str) and isinstance(item, str) and key.strip():
            result[key.strip()] = item.strip()
    return result


def interpret_tenant_config(
    config: Mapping[str, Any] | None,
    *,
    known_tools: Iterable[str] | None = None,
) -> TenantCapabilities:
    if not config:
        return TenantCapabilities()
    _reject_executables(config)
    tools = _string_list(config.get("enabled_tools"))
    if known_tools is not None:
        known = set(known_tools)
        tools = [name for name in tools if name in known]
    return TenantCapabilities(
        enabled_tools=tuple(tools),
        prompt_fragments=tuple(_string_list(config.get("prompt_fragments"))),
        backend_routes=_string_map(config.get("backend_routes")),
        mcp_servers=tuple(_string_list(config.get("mcp_servers"))),
    )


class TenantExtensions:

    def register_tool(self, name: str, handler: Any) -> None:
        raise TenantExtensionError(
            f"tenant {name!r} cannot register executable code: tenant-level extensions "
            "are declarative only (use an MCP server or the plugin sandbox instead)"
        )

    def interpret(
        self,
        config: Mapping[str, Any] | None,
        *,
        known_tools: Iterable[str] | None = None,
    ) -> TenantCapabilities:
        return interpret_tenant_config(config, known_tools=known_tools)


__all__ = [
    "MANIFEST_NAME",
    "OWNER_DEPLOYMENT",
    "OWNER_TENANT",
    "SOURCE_DEPLOYMENT",
    "DeploymentExtensions",
    "ExtensionError",
    "LoadReport",
    "TenantCapabilities",
    "TenantExtensionError",
    "TenantExtensions",
    "UnsupportedProvideError",
    "interpret_tenant_config",
    "load_deployment_extensions",
    "load_deployment_extensions_from_settings",
]
