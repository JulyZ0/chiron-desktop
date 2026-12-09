from __future__ import annotations

import contextlib
import hashlib
import os
import re
from collections.abc import Iterator
from contextvars import ContextVar
from pathlib import Path

_SAFE_COMPONENT = re.compile(r"[^A-Za-z0-9_.-]+")

_SCOPE_ROOT: ContextVar[str] = ContextVar("chiron_shadow_root", default="")


def set_scope_root(raw: str | None) -> str:
    value = (raw or "").strip()
    if not value:
        _SCOPE_ROOT.set("")
        return ""
    problem = validate_shadow_root(value)
    if problem:
        _SCOPE_ROOT.set("")
        _LAST_INVALID.set(problem)
        return ""
    resolved = str(Path(value).expanduser())
    _SCOPE_ROOT.set(resolved)
    return resolved


_LAST_INVALID: ContextVar[str] = ContextVar("chiron_shadow_root_error", default="")


def invalid_scope_reason() -> str:
    return _LAST_INVALID.get()


@contextlib.contextmanager
def shadow_root_scope(raw: str | None) -> Iterator[str]:
    token_root = _SCOPE_ROOT.set(_SCOPE_ROOT.get())
    token_err = _LAST_INVALID.set(_LAST_INVALID.get())
    try:
        normalized = set_scope_root(raw)
        yield normalized
    finally:
        _SCOPE_ROOT.reset(token_root)
        _LAST_INVALID.reset(token_err)


def validate_shadow_root(raw: str, *, project_root: str | Path | None = None) -> str | None:
    value = (raw or "").strip()
    if not value:
        return None
    candidate = Path(value).expanduser()
    if not candidate.is_absolute():
        return "shadow root must be an absolute path"
    try:
        resolved = candidate.resolve()
    except OSError as exc:
        return f"shadow root is not resolvable: {exc}"

    if project_root:
        try:
            project = Path(project_root).expanduser().resolve()
        except OSError:
            project = None
        if project is not None:
            try:
                resolved.relative_to(project / ".git")
                return "shadow root must not be inside the project .git directory"
            except ValueError:
                pass
            try:
                resolved.relative_to(project)
                return "shadow root must not be inside the project root"
            except ValueError:
                pass

    try:
        resolved.mkdir(parents=True, exist_ok=True)
    except OSError as exc:
        return f"shadow root is not creatable: {exc}"
    probe = resolved / ".chiron-write-probe"
    try:
        probe.write_text("ok", encoding="utf-8")
        probe.unlink()
    except OSError as exc:
        return f"shadow root is not writable: {exc}"
    return None


def shadow_root() -> Path:
    scoped = _SCOPE_ROOT.get()
    if scoped:
        return Path(scoped)
    env = (os.environ.get("CHIRON_SHADOW_ROOT") or "").strip()
    if env:
        return Path(env).expanduser().resolve()
    from app.tools.sandbox import get_sandbox_dir

    return (get_sandbox_dir() / "shadows").resolve()


def safe_component(value: str) -> str:
    raw = (value or "").strip() or "default"
    cleaned = _SAFE_COMPONENT.sub("_", raw)[:80].strip("._-") or "default"
    if cleaned != raw:
        digest = hashlib.sha256(raw.encode("utf-8")).hexdigest()[:12]
        cleaned = f"{cleaned}-{digest}"
    return cleaned


def project_shadow_dir(project_id: str) -> Path:
    return shadow_root() / safe_component(project_id)


def shadow_worktree(project_id: str) -> Path:
    return project_shadow_dir(project_id) / "worktree"


def shadow_meta_path(project_id: str) -> Path:
    return project_shadow_dir(project_id) / "meta.json"


def shadow_manifest_path(project_id: str) -> Path:
    return project_shadow_dir(project_id) / "manifest.json"


def shadow_journal_dir(project_id: str) -> Path:
    return project_shadow_dir(project_id) / "journal"
