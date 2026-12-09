from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any


SOURCE_DEPLOYMENT = "deployment"
SOURCE_BUILTIN = "builtin"
SOURCE_CATALOG = "catalog"

SOURCES: tuple[str, ...] = (SOURCE_DEPLOYMENT, SOURCE_BUILTIN, SOURCE_CATALOG)


PROVIDE_TOOL = "tool"
PROVIDE_ROUTE = "route"
PROVIDE_SKILL = "skill"
PROVIDE_COMMAND = "command"
PROVIDE_MCP = "mcp"
PROVIDE_UI = "ui"

EXECUTABLE_PROVIDES: frozenset[str] = frozenset({PROVIDE_TOOL, PROVIDE_ROUTE})

KNOWN_PROVIDES: frozenset[str] = frozenset(
    {PROVIDE_TOOL, PROVIDE_ROUTE, PROVIDE_SKILL, PROVIDE_COMMAND, PROVIDE_MCP, PROVIDE_UI}
)


@dataclass(frozen=True)
class ExtensionIntegrity:

    sha256: str = ""
    signature: str = ""
    key_id: str = ""

    def to_dict(self) -> dict[str, Any]:
        out: dict[str, Any] = {}
        if self.sha256:
            out["sha256"] = self.sha256
        if self.signature:
            out["signature"] = self.signature
        if self.key_id:
            out["key_id"] = self.key_id
        return out


@dataclass(frozen=True)
class ExtensionRequires:

    env: tuple[str, ...] = ()
    model: bool = False
    approval: bool = False
    fs: tuple[str, ...] = ()
    net: tuple[str, ...] = ()
    shell: bool = False

    def to_dict(self) -> dict[str, Any]:
        out: dict[str, Any] = {}
        if self.env:
            out["env"] = list(self.env)
        if self.model:
            out["model"] = True
        if self.approval:
            out["approval"] = True
        if self.fs:
            out["fs"] = list(self.fs)
        if self.net:
            out["net"] = list(self.net)
        if self.shell:
            out["shell"] = True
        return out


@dataclass(frozen=True)
class ExtensionDescriptor:

    id: str
    version: str
    source: str
    provides: tuple[str, ...] = ()
    entry: str = ""
    integrity: ExtensionIntegrity = field(default_factory=ExtensionIntegrity)
    requires: ExtensionRequires = field(default_factory=ExtensionRequires)
    executable: bool = True

    def __post_init__(self) -> None:
        if self.source not in SOURCES:
            raise ValueError(f"unknown extension source {self.source!r}")
        unknown = [p for p in self.provides if p not in KNOWN_PROVIDES]
        if unknown:
            raise ValueError(f"unknown extension capability(ies): {unknown!r}")
        ordered = tuple(p for p in sorted(set(self.provides), key=_provide_rank))
        object.__setattr__(self, "provides", ordered)

    def to_dict(self) -> dict[str, Any]:
        return {
            "id": self.id,
            "version": self.version,
            "source": self.source,
            "provides": list(self.provides),
            "entry": self.entry,
            "integrity": self.integrity.to_dict(),
            "requires": self.requires.to_dict(),
            "executable": self.executable,
        }


_PROVIDE_ORDER: dict[str, int] = {
    PROVIDE_TOOL: 0,
    PROVIDE_ROUTE: 1,
    PROVIDE_SKILL: 2,
    PROVIDE_COMMAND: 3,
    PROVIDE_MCP: 4,
    PROVIDE_UI: 5,
}


def _provide_rank(capability: str) -> int:
    return _PROVIDE_ORDER.get(capability, len(_PROVIDE_ORDER))


__all__ = [
    "EXECUTABLE_PROVIDES",
    "KNOWN_PROVIDES",
    "PROVIDE_COMMAND",
    "PROVIDE_MCP",
    "PROVIDE_ROUTE",
    "PROVIDE_SKILL",
    "PROVIDE_TOOL",
    "PROVIDE_UI",
    "SOURCES",
    "SOURCE_BUILTIN",
    "SOURCE_CATALOG",
    "SOURCE_DEPLOYMENT",
    "ExtensionDescriptor",
    "ExtensionIntegrity",
    "ExtensionRequires",
]
