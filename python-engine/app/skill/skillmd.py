from __future__ import annotations

import json
import logging
import os
import re
from pathlib import Path
from typing import Any

from app.skill.store import META_FILE, SkillDef

logger = logging.getLogger(__name__)

MAX_DESCRIPTION_CHARS = 1024
MAX_COMPATIBILITY_CHARS = 500
MAX_FILE_BYTES = 10 * 1024 * 1024

_FRONTMATTER_DELIM = "---"

_BLOCK_SCALAR_RE = re.compile(r"^([|>])([+-]?)$")

BUILTIN_SKILLS_ENV = "CHIRON_BUILTIN_SKILLS_PATH"

_MISSING_WARNED: set[str] = set()


class SkillMdError(ValueError):
    pass


def parse_frontmatter(text: str) -> tuple[dict[str, Any], str]:
    norm = text.replace("\r\n", "\n").replace("\r", "\n")
    lines = norm.split("\n")
    if not lines or lines[0].strip() != _FRONTMATTER_DELIM:
        raise SkillMdError("frontmatter must start with '---' on the first line")
    end = next(
        (i for i in range(1, len(lines)) if lines[i].strip() == _FRONTMATTER_DELIM),
        None,
    )
    if end is None:
        raise SkillMdError("frontmatter is not closed by a second '---'")
    mapping = _parse_block(lines[1:end])
    body = "\n".join(lines[end + 1 :]).lstrip("\n")
    return mapping, body


def _parse_block(lines: list[str]) -> dict[str, Any]:
    result: dict[str, Any] = {}
    i = 0
    while i < len(lines):
        raw = lines[i]
        stripped = raw.strip()
        if not stripped or stripped.startswith("#"):
            i += 1
            continue
        if ":" not in stripped:
            raise SkillMdError(f"invalid frontmatter line (expected 'key: value'): {raw!r}")
        indent = len(raw) - len(raw.lstrip(" "))
        key, _, value = stripped.partition(":")
        key = key.strip()
        if not key:
            raise SkillMdError(f"invalid frontmatter key: {raw!r}")
        value = value.strip()
        if value:
            indicator = _BLOCK_SCALAR_RE.match(value)
            if indicator:
                j = i + 1
                block: list[str] = []
                while j < len(lines):
                    nxt = lines[j]
                    if nxt.strip() and len(nxt) - len(nxt.lstrip(" ")) <= indent:
                        break
                    block.append(nxt)
                    j += 1
                result[key] = _render_block_scalar(block, style=indicator.group(1))
                i = j
                continue
            result[key] = _coerce(_strip_quotes(value))
            i += 1
            continue
        j = i + 1
        nested: list[str] = []
        while j < len(lines):
            nxt = lines[j]
            if not nxt.strip():
                nested.append(nxt)
                j += 1
                continue
            if len(nxt) - len(nxt.lstrip(" ")) <= indent:
                break
            nested.append(nxt)
            j += 1
        result[key] = _parse_nested(nested)
        i = j
    return result


def _parse_nested(block: list[str]) -> Any:
    entries = [b for b in block if b.strip()]
    if not entries:
        return None
    if entries[0].strip().startswith("-"):
        items: list[Any] = []
        for b in entries:
            s = b.strip()
            if not s.startswith("-"):
                raise SkillMdError(f"mixed list/mapping in frontmatter block: {b!r}")
            items.append(_coerce(_strip_quotes(s[1:].strip())))
        return items
    min_indent = min(len(b) - len(b.lstrip(" ")) for b in entries)
    return _parse_block([b[min_indent:] for b in block])


def _render_block_scalar(block: list[str], *, style: str) -> str:
    entries = [b for b in block if b.strip()]
    if not entries:
        return ""
    indent = min(len(b) - len(b.lstrip(" ")) for b in entries)
    rendered = [(b[indent:] if len(b) > indent else "").rstrip() for b in block]
    nl = chr(10)
    if style == "|":
        return nl.join(rendered).strip(nl)
    parts: list[str] = []
    for line in rendered:
        if not line.strip():
            parts.append(nl)
        elif parts and not parts[-1].endswith(nl):
            parts.append(" ")
            parts.append(line)
        else:
            parts.append(line)
    return "".join(parts).strip(nl)


def _strip_quotes(value: str) -> str:
    if len(value) >= 2 and value[0] == value[-1] and value[0] in "\"'":
        return value[1:-1]
    return value


def _coerce(value: str) -> Any:
    low = value.lower()
    if low in ("true", "yes"):
        return True
    if low in ("false", "no"):
        return False
    if low in ("null", "none", "~"):
        return None
    try:
        return int(value)
    except ValueError:
        pass
    try:
        return float(value)
    except ValueError:
        pass
    return value


def _normalize_allowed_tools(value: Any) -> list[str]:
    if value is None:
        return []
    if isinstance(value, str):
        return [t.strip() for t in value.split(",") if t.strip()]
    if isinstance(value, list):
        return [str(t) for t in value if str(t).strip()]
    return [str(value)]


def _collect_attachments(skill_dir: Path) -> list[str]:
    attachments: list[str] = []
    for p in sorted(skill_dir.rglob("*")):
        if not p.is_file() or p.name in ("SKILL.md", META_FILE):
            continue
        size = p.stat().st_size
        if size > MAX_FILE_BYTES:
            raise SkillMdError(
                f"attachment {p.relative_to(skill_dir)} exceeds {MAX_FILE_BYTES} bytes"
            )
        attachments.append(p.relative_to(skill_dir).as_posix())
    return attachments


def load_skill_dir(skill_dir: Path) -> SkillDef:
    md_path = skill_dir / "SKILL.md"
    if not md_path.is_file():
        raise SkillMdError(f"SKILL.md not found in {skill_dir}")
    size = md_path.stat().st_size
    if size > MAX_FILE_BYTES:
        raise SkillMdError(f"SKILL.md exceeds {MAX_FILE_BYTES} bytes ({size})")
    frontmatter, body = parse_frontmatter(md_path.read_text(encoding="utf-8"))

    name = frontmatter.get("name")
    if not isinstance(name, str) or not name:
        raise SkillMdError("frontmatter 'name' is required and must be a string")
    if name != skill_dir.name:
        raise SkillMdError(
            f"frontmatter name {name!r} must equal directory name {skill_dir.name!r}"
        )

    description = frontmatter.get("description")
    if not isinstance(description, str) or not description:
        raise SkillMdError("frontmatter 'description' is required and must be a string")
    if len(description) > MAX_DESCRIPTION_CHARS:
        raise SkillMdError(
            f"description exceeds {MAX_DESCRIPTION_CHARS} chars ({len(description)})"
        )

    compatibility = frontmatter.get("compatibility", "")
    if compatibility is None:
        compatibility = ""
    if not isinstance(compatibility, str):
        compatibility = str(compatibility)
    if len(compatibility) > MAX_COMPATIBILITY_CHARS:
        raise SkillMdError(
            f"compatibility exceeds {MAX_COMPATIBILITY_CHARS} chars ({len(compatibility)})"
        )

    metadata = frontmatter.get("metadata")
    if not isinstance(metadata, dict):
        metadata = {} if metadata is None else {"value": metadata}

    license_value = frontmatter.get("license", "")
    if license_value is None:
        license_value = ""

    version_value = str(frontmatter.get("version") or "0.1.0").strip() or "0.1.0"
    auto_inject = True
    origin = ""
    sidecar = skill_dir / META_FILE
    if sidecar.is_file():
        try:
            meta = json.loads(sidecar.read_text(encoding="utf-8"))
        except (OSError, ValueError) as exc:
            logger.warning("skill meta sidecar invalid %s: %s", sidecar, exc)
            meta = {}
        if isinstance(meta, dict):
            if "auto_inject" in meta:
                auto_inject = bool(meta.get("auto_inject"))
            if isinstance(meta.get("origin"), str):
                origin = meta["origin"]
            if isinstance(meta.get("version"), str) and meta["version"].strip():
                version_value = meta["version"].strip()

    return SkillDef(
        name=name,
        description=description,
        version=version_value,
        exec_type="prompt",
        source=body,
        license=str(license_value),
        compatibility=compatibility,
        allowed_tools=_normalize_allowed_tools(frontmatter.get("allowed-tools")),
        metadata=metadata,
        attachments=_collect_attachments(skill_dir),
        source_dir=str(skill_dir),
        auto_inject=auto_inject,
        origin=origin,
    )


def iter_skill_dirs(root: Path) -> list[Path]:
    if not root.is_dir():
        return []
    return [
        d for d in sorted(root.iterdir()) if d.is_dir() and (d / "SKILL.md").is_file()
    ]


def builtin_skills_root() -> Path | None:
    override = os.getenv(BUILTIN_SKILLS_ENV, "").strip()
    if override:
        candidate = Path(override)
        if candidate.is_dir():
            return candidate
        _warn_missing_source(candidate, explicit=True)
        return None
    candidate = Path(__file__).resolve().parents[3] / "market" / "skills"
    if candidate.is_dir():
        return candidate
    _warn_missing_source(candidate, explicit=False)
    return None


def builtin_skill_roots() -> list[Path]:
    override = os.getenv(BUILTIN_SKILLS_ENV, "").strip()
    roots: list[Path] = []
    base = builtin_skills_root()
    if base is not None:
        roots.append(base)
    if not override:
        from app.plugins.zcode_packages import enabled_skill_roots

        roots.extend(enabled_skill_roots())

    out: list[Path] = []
    seen: set[str] = set()
    for root in roots:
        key = str(root.resolve())
        if key in seen:
            continue
        seen.add(key)
        out.append(root)
    return out


def _warn_missing_source(path: Path, *, explicit: bool) -> None:
    key = str(path)
    if key in _MISSING_WARNED:
        return
    _MISSING_WARNED.add(key)
    reason = (
        f"{BUILTIN_SKILLS_ENV} 指向的目录不存在"
        if explicit
        else "默认内置技能源（仓库根的 market/skills）不存在"
    )
    logger.warning(
        "内置技能源缺失：%s（%s）—— 本次运行的技能列表**不含内置技能**。"
        "容器部署请挂载 market/skills 并设置 %s 指向它。",
        path, reason, BUILTIN_SKILLS_ENV,
    )
