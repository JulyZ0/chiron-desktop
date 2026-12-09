from __future__ import annotations

import json
import logging
import os
import re
import shutil
import tempfile
import threading
import time
from collections.abc import Iterator
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

SHARED_DIR = "_shared"
DEFAULT_SKILL_ROOT = os.path.join(".", "data", "skills")
_IDENTITY_SEGMENT_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$")
_SKILL_NAME_RE = re.compile(r"^[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}$")

logger = logging.getLogger(__name__)

_migration_lock = threading.Lock()

PathLike = str | Path

SCOPE_USER = "user"
SCOPE_TENANT = "tenant"
SCOPE_SHARED = "shared"
SCOPE_ROOT = "root"
SCOPE_BUILTIN = "builtin"

ORIGIN_LOCAL = "local"
ORIGIN_GENERATED = "generated"
ORIGIN_BUILTIN = "builtin"
ORIGIN_MARKET_PREFIX = "market:"

META_FILE = ".skill.json"


def market_origin(source: str, market_id: str) -> str:
    src = str(source or "").strip()
    mid = str(market_id or "").strip()
    if not src and not mid:
        return ORIGIN_MARKET_PREFIX
    return f"{ORIGIN_MARKET_PREFIX}{src}/{mid}"


def parse_market_origin(origin: str) -> tuple[str, str] | None:
    raw = str(origin or "").strip()
    if not raw.startswith(ORIGIN_MARKET_PREFIX):
        return None
    rest = raw[len(ORIGIN_MARKET_PREFIX):]
    source, _, market_id = rest.partition("/")
    return source.strip(), market_id.strip()


def _atomic_write_text(path: Path, text: str) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=f".{path.name}.tmp-", dir=path.parent)
    tmp = Path(tmp_name)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as handle:
            handle.write(text)
        os.replace(tmp, path)
    finally:
        if tmp.exists():
            try:
                tmp.unlink()
            except OSError:
                pass


def validate_skill_name(name: str) -> str:
    if not isinstance(name, str) or not _SKILL_NAME_RE.fullmatch(name):
        raise ValueError(f"invalid skill name: {name!r}")
    return name


def _contained_path(root: PathLike, relative: str) -> Path:
    resolved_root = Path(root).resolve()
    candidate = (resolved_root / relative).resolve()
    try:
        candidate.relative_to(resolved_root)
    except ValueError as exc:
        raise ValueError(f"skill path escapes store: {relative!r}") from exc
    return candidate


def _contained_in_any(path: PathLike, roots: list[Path]) -> Path:
    resolved = Path(path).resolve()
    for root in roots:
        try:
            resolved.relative_to(root.resolve())
        except ValueError:
            continue
        return resolved
    raise ValueError(f"skill path escapes store: {path!r}")


def _safe_segment(value: str, label: str) -> str:
    v = str(value or "").strip()
    if not v:
        return ""
    if not _IDENTITY_SEGMENT_RE.match(v):
        raise ValueError(f"invalid {label} segment: {value!r}")
    return v


def _migrate_legacy_to_shared(base: Path, shared: Path) -> None:
    if not base.is_dir():
        return
    with _migration_lock:
        if any(shared.glob("*.skill.json")):
            return
        legacy_files = [p for p in base.glob("*.skill.json") if p.is_file()]
        if not legacy_files:
            return
        shared.mkdir(parents=True, exist_ok=True)
        for p in legacy_files:
            shutil.copy2(p, shared / p.name)
        for d in base.iterdir():
            if d.is_dir() and d.name != SHARED_DIR:
                shutil.copytree(d, shared / d.name, dirs_exist_ok=True)


def _migrate_tenant_legacy_to_shared(tenant_root: Path, shared: Path) -> None:
    if not tenant_root.is_dir():
        return
    with _migration_lock:
        if any(shared.glob("*.skill.json")):
            return
        legacy_files = [p for p in tenant_root.glob("*.skill.json") if p.is_file()]
        if not legacy_files:
            return
        shared.mkdir(parents=True, exist_ok=True)
        for p in legacy_files:
            shutil.copy2(p, shared / p.name)


def _apply_scope_origin(skill: SkillDef, scope: str) -> None:
    skill.scope = scope
    if not skill.origin and scope == SCOPE_BUILTIN:
        skill.origin = ORIGIN_BUILTIN


@dataclass(frozen=True)
class SkillRoots:

    write: Path
    search: tuple[tuple[Path, str], ...]
    write_scope: str


def _with_builtin_source(
    search: list[tuple[Path, str]],
) -> list[tuple[Path, str]]:
    from app.skill.skillmd import builtin_skill_roots

    for root in builtin_skill_roots():
        search.append((root, SCOPE_BUILTIN))
    return search


def resolve_skill_roots(
    root: PathLike | None = None,
    *,
    tenant_id: int = 0,
    user_id: str = "",
    scope: str = "",
) -> SkillRoots:
    if root:
        return SkillRoots(
            write=Path(root), search=((Path(root), SCOPE_ROOT),), write_scope=SCOPE_ROOT
        )
    base = Path(os.getenv("SKILL_STORE_PATH", DEFAULT_SKILL_ROOT))
    tid = _safe_segment(str(tenant_id), "tenant_id")
    uid = _safe_segment(user_id, "user_id")
    global_shared = base / SHARED_DIR
    _migrate_legacy_to_shared(base, global_shared)
    if not tid and not uid:
        return SkillRoots(
            write=global_shared,
            search=tuple(_with_builtin_source([(global_shared, SCOPE_SHARED)])),
            write_scope=SCOPE_SHARED,
        )

    if scope == "tenant" and not tid:
        raise ValueError("scope='tenant' requires a tenant_id")

    tenant_shared = base / tid / SHARED_DIR
    _migrate_tenant_legacy_to_shared(base / tid, tenant_shared)

    search: list[tuple[Path, str]] = []
    if uid:
        search.append((base / tid / uid, SCOPE_USER))
    search.append((tenant_shared, SCOPE_TENANT))
    search.append((global_shared, SCOPE_SHARED))
    _with_builtin_source(search)

    if scope == "tenant":
        write, write_scope = tenant_shared, SCOPE_TENANT
    elif uid:
        write, write_scope = base / tid / uid, SCOPE_USER
    else:
        write, write_scope = tenant_shared, SCOPE_TENANT
    return SkillRoots(write=write, search=tuple(search), write_scope=write_scope)


def resolve_skill_root(
    root: PathLike | None = None,
    *,
    tenant_id: int = 0,
    user_id: str = "",
) -> Path:
    return resolve_skill_roots(root, tenant_id=tenant_id, user_id=user_id).write


@dataclass
class SkillDef:
    name: str
    description: str
    version: str = "0.1.0"
    author: str = ""
    tags: list[str] = field(default_factory=list)
    exec_type: str = "prompt"
    source: str = ""
    parameters: list[dict[str, Any]] = field(default_factory=list)
    installed_at: float = field(default_factory=time.time)
    enabled: bool = True
    license: str = ""
    compatibility: str = ""
    allowed_tools: list[str] = field(default_factory=list)
    metadata: dict[str, Any] = field(default_factory=dict)
    attachments: list[str] = field(default_factory=list)
    source_dir: str = ""
    auto_inject: bool = True
    origin: str = ""
    scope: str = SCOPE_USER

    def to_dict(self) -> dict[str, Any]:
        return {
            "name": self.name,
            "description": self.description,
            "version": self.version,
            "author": self.author,
            "tags": self.tags,
            "exec": {"type": self.exec_type, "source": self.source},
            "parameters": self.parameters,
            "installed_at": self.installed_at,
            "enabled": self.enabled,
            "license": self.license,
            "compatibility": self.compatibility,
            "allowed_tools": self.allowed_tools,
            "metadata": self.metadata,
            "attachments": self.attachments,
            "auto_inject": self.auto_inject,
            "origin": self.origin,
        }


class SkillStore:
    def __init__(
        self,
        root: PathLike | None = None,
        *,
        tenant_id: int = 0,
        user_id: str = "",
        scope: str = "",
    ) -> None:
        self._roots = resolve_skill_roots(
            root, tenant_id=tenant_id, user_id=user_id, scope=scope
        )
        self._root = self._roots.write
        self._root.mkdir(parents=True, exist_ok=True)
        self._warnings: list[str] = []

    @property
    def last_warnings(self) -> list[str]:
        return list(self._warnings)

    @property
    def root(self) -> Path:
        return self._root

    @property
    def write_scope(self) -> str:
        return self._roots.write_scope

    def _path(self, name: str) -> Path:
        safe = validate_skill_name(name)
        return _contained_path(self._root, f"{safe}.skill.json")

    def _skill_dir(self, name: str) -> Path:
        safe = validate_skill_name(name)
        return _contained_path(self._root, safe)

    def _iter_search(self) -> Iterator[tuple[SkillDef, str]]:
        from app.skill.skillmd import iter_skill_dirs, load_skill_dir

        for d, scope in self._roots.search:
            if not d.is_dir():
                continue
            for p in sorted(d.glob("*.skill.json")):
                try:
                    yield self._load(p), scope
                except Exception as e:  # noqa: BLE001 — 单个坏文件不该拖垮整个列表
                    logger.warning("skill store: skip invalid skill json %s: %s", p, e)
                    self._warnings.append(f"{p.name}: {str(e)[:200]}")
            for skill_dir in iter_skill_dirs(d):
                try:
                    yield load_skill_dir(skill_dir), scope
                except Exception as e:  # noqa: BLE001 — 同上
                    logger.warning(
                        "skill store: skip invalid SKILL.md dir %s: %s", skill_dir, e
                    )
                    self._warnings.append(f"{skill_dir.name}/SKILL.md: {str(e)[:200]}")

    def list(self) -> list[SkillDef]:
        self._warnings = []
        seen: dict[str, SkillDef] = {}
        for skill, scope in self._iter_search():
            if skill.name not in seen:
                _apply_scope_origin(skill, scope)
                seen[skill.name] = skill
        return [seen[k] for k in sorted(seen)]

    def get(self, name: str) -> SkillDef | None:
        for skill, scope in self._iter_search():
            if skill.name == name:
                _apply_scope_origin(skill, scope)
                return skill
        return None

    def save(self, skill: SkillDef) -> None:
        p = self._path(skill.name)
        _atomic_write_text(
            p, json.dumps(skill.to_dict(), ensure_ascii=False, indent=2)
        )

    def is_shared_scope(self, scope: str) -> bool:
        return scope in (SCOPE_TENANT, SCOPE_SHARED)

    def write_private_override(
        self, name: str, updates: dict[str, Any]
    ) -> SkillDef | None:
        skill = self.get(name)
        if skill is None:
            return None
        overridden = skill.to_dict()
        overridden.update(updates)
        overridden["scope"] = SCOPE_USER
        overridden["override_of"] = skill.scope
        try:
            target = self._path(name)
        except ValueError:
            logger.warning("skill store: refuse private override path for %r", name)
            return None
        _atomic_write_text(target, json.dumps(overridden, ensure_ascii=False, indent=2))
        return self.get(name) or SkillDef(**{k: v for k, v in overridden.items() if k in {
            "name", "description", "version", "author", "tags", "exec_type",
        }})

    def _flat_carrier(self, name: str) -> Path | None:
        for d, _scope in self._roots.search:
            safe = validate_skill_name(name)
            p = _contained_path(d, f"{safe}.skill.json")
            if p.is_file():
                return p
        return None

    def _merge_meta(self, path: Path, updates: dict[str, Any]) -> None:
        try:
            data = json.loads(path.read_text(encoding="utf-8"))
            if not isinstance(data, dict):
                data = {}
        except (OSError, json.JSONDecodeError):
            data = {}
        data.update(updates)
        _atomic_write_text(path, json.dumps(data, ensure_ascii=False, indent=2))

    def update_meta(
        self,
        name: str,
        *,
        auto_inject: bool | None = None,
        origin: str | None = None,
        version: str | None = None,
    ) -> SkillDef | None:
        skill = self.get(name)
        if skill is None:
            return None
        updates: dict[str, Any] = {}
        if auto_inject is not None:
            skill.auto_inject = bool(auto_inject)
            updates["auto_inject"] = skill.auto_inject
        if origin is not None:
            skill.origin = str(origin).strip()
            updates["origin"] = skill.origin
        if version is not None:
            skill.version = str(version).strip() or skill.version
            updates["version"] = skill.version
        if not updates:
            return skill

        carrier: Path | None = None
        if skill.scope != SCOPE_BUILTIN and skill.source_dir:
            carrier = Path(skill.source_dir) / META_FILE
            search_roots = [d for d, scope in self._roots.search if scope != SCOPE_BUILTIN]
            try:
                carrier = _contained_in_any(carrier, search_roots)
            except ValueError:
                logger.warning("skill store: refuse metadata write outside store: %s", carrier)
                raise
            try:
                self._merge_meta(carrier, updates)
                return skill
            except OSError as e:
                logger.warning("skill store: meta write to %s failed: %s", carrier, e)

        carrier = None if skill.scope == SCOPE_BUILTIN else self._flat_carrier(name)
        try:
            self._merge_meta(carrier or self._path(name), updates)
        except OSError as e:
            logger.warning("skill store: meta write for %r failed: %s", name, e)
            raise
        return skill

    def save_skill_md(self, name: str, text: str) -> Path:
        safe = validate_skill_name(name)
        path = _contained_path(self._root, f"{safe}/SKILL.md")
        path.parent.mkdir(parents=True, exist_ok=True)
        _atomic_write_text(path, text)
        return path

    def delete_skill_dir(self, name: str) -> bool:
        try:
            target = self._skill_dir(name)
        except ValueError:
            return False
        if not target.is_dir():
            return False
        for item in sorted(target.rglob("*"), reverse=True):
            try:
                item.unlink() if item.is_file() else item.rmdir()
            except OSError:
                return False
        try:
            target.rmdir()
        except OSError:
            return False
        return True

    def delete(self, name: str) -> bool:
        p = self._path(name)
        if p.exists():
            p.unlink()
            return True
        return False

    def _load(self, p: Path) -> SkillDef:
        data = json.loads(p.read_text(encoding="utf-8"))
        exec_cfg = data.get("exec", {})
        return SkillDef(
            name=data["name"],
            description=data.get("description", ""),
            version=data.get("version", "0.1.0"),
            author=data.get("author", ""),
            tags=data.get("tags", []),
            exec_type=exec_cfg.get("type", "prompt"),
            source=exec_cfg.get("source", ""),
            parameters=data.get("parameters", []),
            installed_at=data.get("installed_at", 0),
            enabled=data.get("enabled", True),
            license=data.get("license", ""),
            compatibility=data.get("compatibility", ""),
            allowed_tools=data.get("allowed_tools", []),
            metadata=data.get("metadata", {}),
            attachments=data.get("attachments", []),
            source_dir=data.get("source_dir", ""),
            auto_inject=bool(data.get("auto_inject", True)),
            origin=str(data.get("origin", "") or ""),
        )
