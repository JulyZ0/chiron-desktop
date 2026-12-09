from __future__ import annotations

import os
from pathlib import Path

RESOURCES_DIR_ENV = "CHIRON_RESOURCES_DIR"
MIGRATIONS_DIR_ENV = "MIGRATIONS_DIR"

_MIGRATIONS_REL = Path("migrations") / "versions"


def engine_dir() -> Path:
    return Path(__file__).resolve().parent.parent


def install_root() -> Path:
    return engine_dir().parent


def resources_dir() -> Path | None:
    raw = (os.environ.get(RESOURCES_DIR_ENV) or "").strip()
    return Path(raw).expanduser() if raw else None


def _find_repo_root(starts: list[Path]) -> Path | None:
    for start in starts:
        try:
            current = start.resolve()
        except OSError:  # pragma: no cover - resolve 失败极罕见
            continue
        for candidate in (current, *current.parents):
            if (candidate / _MIGRATIONS_REL).is_dir():
                return candidate
    return None


def candidate_roots() -> list[Path]:
    roots: list[Path] = []
    seen: set[str] = set()

    def add(path: Path | None) -> None:
        if path is None:
            return
        try:
            resolved = path.expanduser().resolve()
        except OSError:  # pragma: no cover
            return
        key = str(resolved).lower() if os.name == "nt" else str(resolved)
        if key in seen:
            return
        seen.add(key)
        roots.append(resolved)

    add(resources_dir())
    add(install_root() / "resources")
    add(install_root())
    add(_find_repo_root([Path.cwd(), engine_dir()]))
    return roots


def resource_root() -> Path | None:
    for root in candidate_roots():
        if root.is_dir():
            return root
    return None


def resource_path(rel: str | Path) -> Path | None:
    relative = Path(rel)
    if relative.is_absolute():
        return relative
    if ".." in relative.parts:
        return None
    for root in candidate_roots():
        candidate = root / relative
        if candidate.exists():
            return candidate
    return None


def migrations_dir() -> Path | None:
    raw = (os.environ.get(MIGRATIONS_DIR_ENV) or "").strip()
    if raw:
        return Path(raw).expanduser()
    return resource_path(_MIGRATIONS_REL)


def web_root() -> Path | None:
    for root in candidate_roots():
        for rel in (Path("web"), Path("frontend-vue") / "dist"):
            directory = root / rel
            if (directory / "index.html").is_file():
                return directory
    return None


def data_dir(configured: str = "") -> Path:
    raw = (configured or "").strip()
    base = Path(raw).expanduser() if raw else Path.cwd() / "data"
    return base.resolve()


def log_dir(configured: str = "", data_root: str = "") -> Path:
    raw = (configured or "").strip()
    if raw:
        return Path(raw).expanduser().resolve()
    root = (data_root or "").strip()
    if root:
        return (Path(root).expanduser() / "logs").resolve()
    return (Path.cwd() / "logs").resolve()
