from __future__ import annotations

import logging
from pathlib import Path
from typing import Any

from app.backends.protocol import (
    DeleteResult,
    EditResult,
    FileStat,
    GlobResult,
    GrepResult,
    LsResult,
    ReadBytesResult,
    ReadResult,
    WriteResult,
)

logger = logging.getLogger(__name__)

MOUNT = "/skills/"

_READ_ONLY = "skills are read-only through the file backend; use the skill management API instead"


def _store() -> Any:
    from app.skill.store import SkillStore

    return SkillStore()


def _norm(path: str) -> str:
    text = (path or "").strip()
    if text.startswith(MOUNT):
        text = text[len(MOUNT) :]
    elif text.startswith("skills/"):
        text = text[len("skills/") :]
    return text.strip("/")


def _is_flat(skill: Any) -> bool:
    return not str(getattr(skill, "source_dir", "") or "")


def _flat_text(skill: Any) -> str:
    return str(getattr(skill, "source", "") or "")


class SkillBackend:

    def _resolve(self, path: str) -> tuple[Any, str, str]:
        rel = _norm(path)
        if not rel:
            return None, "", "path must be /skills/<skill-name>/<file>"
        parts = rel.split("/", 1)
        name = parts[0]
        inner = parts[1] if len(parts) > 1 else ""
        try:
            skill = _store().get(name)
        except Exception as exc:  # noqa: BLE001 — store 故障按"找不到"处理（工具会报明确错误）
            logger.warning("skill backend: store lookup failed for %r: %s", name, exc)
            return None, "", f"skill store unavailable: {str(exc)[:120]}"
        if skill is None:
            return None, "", f"skill not found: {name}"
        return skill, inner, ""

    def _file(self, skill: Any, inner: str) -> tuple[Path | None, str]:
        if not inner:
            return None, "path must point to a file inside the skill directory"
        root = Path(str(getattr(skill, "source_dir", ""))).resolve()
        try:
            candidate = (root / inner).resolve()
        except (OSError, ValueError) as exc:
            return None, f"invalid path: {str(exc)[:120]}"
        if candidate != root and root not in candidate.parents:
            return None, f"path escapes the skill directory: {inner}"
        if not candidate.is_file():
            return None, f"file not found: {inner}"
        return candidate, ""


    async def read(self, path: str, *, offset: int = 0, limit: int = 200) -> ReadResult:
        skill, inner, error = self._resolve(path)
        if error:
            return ReadResult(path=path, error=error)
        if _is_flat(skill):
            if inner.strip("/") != "SKILL.md":
                return ReadResult(path=path, error=f"skill {skill.name!r} has no attachment {inner!r}")
            text = _flat_text(skill)
            if limit <= 0:
                return ReadResult(path=path, content=text, total_lines=len(text.splitlines()))
            lines = text.splitlines()
            return ReadResult(
                path=path,
                content="\n".join(lines[offset : offset + limit]),
                total_lines=len(lines),
            )
        target, error = self._file(skill, inner)
        if target is None:
            return ReadResult(path=path, error=error)
        try:
            text = target.read_text(encoding="utf-8", errors="replace")
        except OSError as exc:
            return ReadResult(path=str(target), error=f"read failed: {str(exc)[:120]}")
        if limit <= 0:
            return ReadResult(path=str(target), content=text, total_lines=len(text.splitlines()))
        lines = text.splitlines()
        return ReadResult(
            path=str(target),
            content="\n".join(lines[offset : offset + limit]),
            total_lines=len(lines),
        )

    async def read_bytes(self, path: str) -> ReadBytesResult:
        skill, inner, error = self._resolve(path)
        if error:
            return ReadBytesResult(path=path, error=error)
        if _is_flat(skill):
            if inner.strip("/") != "SKILL.md":
                return ReadBytesResult(path=path, error=f"skill {skill.name!r} has no attachment {inner!r}")
            return ReadBytesResult(path=path, data=_flat_text(skill).encode("utf-8"))
        target, error = self._file(skill, inner)
        if target is None:
            return ReadBytesResult(path=path, error=error)
        try:
            return ReadBytesResult(path=str(target), data=target.read_bytes())
        except OSError as exc:
            return ReadBytesResult(path=str(target), error=f"read failed: {str(exc)[:120]}")

    async def stat(self, path: str) -> FileStat | None:
        skill, inner, error = self._resolve(path)
        if error:
            return None
        if _is_flat(skill):
            if inner.strip("/") != "SKILL.md":
                return None
            text = _flat_text(skill)
            return FileStat(path=path, size=len(text.encode("utf-8")), is_file=True, mtime=0.0)
        target, error = self._file(skill, inner)
        if target is None:
            return None
        try:
            info = target.stat()
        except OSError:
            return None
        return FileStat(
            path=str(target), size=info.st_size, is_file=True, mtime=float(info.st_mtime)
        )

    async def ls(self, path: str = ".") -> LsResult:
        rel = _norm(path)
        if not rel:
            try:
                entries = [f"{skill.name}/" for skill in _store().list()]
            except Exception as exc:  # noqa: BLE001
                return LsResult(error=f"skill store unavailable: {str(exc)[:120]}")
            return LsResult(entries=entries)
        skill, inner, error = self._resolve(rel)
        if error:
            return LsResult(error=error)
        if _is_flat(skill):
            if inner.strip("/"):
                return LsResult(error=f"not a directory: {rel}")
            return LsResult(entries=["SKILL.md"])
        root = Path(str(getattr(skill, "source_dir", "")))
        target = (root / inner).resolve() if inner else root.resolve()
        if target != root.resolve() and root.resolve() not in target.parents:
            return LsResult(error=f"path escapes the skill directory: {inner}")
        if not target.is_dir():
            return LsResult(error=f"not a directory: {rel}")
        try:
            entries = [
                f"{item.name}/" if item.is_dir() else item.name for item in sorted(target.iterdir())
            ]
        except OSError as exc:
            return LsResult(error=f"list failed: {str(exc)[:120]}")
        return LsResult(entries=entries)


    async def glob(self, pattern: str, *, path: str = ".") -> GlobResult:
        return GlobResult(error="glob is not supported on /skills/ (use ls or read)")

    async def grep(
        self, pattern: str, *, path: str = ".", max_results: int = 100
    ) -> GrepResult:
        return GrepResult(error="grep is not supported on /skills/ (use read)")


    async def write(self, path: str, content: str) -> WriteResult:
        return WriteResult(path=path, error=_READ_ONLY)

    async def edit(self, path: str, old: str, new: str) -> EditResult:
        return EditResult(path=path, error=_READ_ONLY)

    async def delete(self, path: str) -> DeleteResult:
        return DeleteResult(path=path, error=_READ_ONLY)

    def supports_execution(self) -> bool:
        return False
