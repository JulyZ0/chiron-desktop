from __future__ import annotations

import logging
import re
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from app.plugins.zcode_packages import ZcodePackage, load_packages

logger = logging.getLogger(__name__)

MAX_NAME_CHARS = 64

_NAME_RE = re.compile(r"^[a-z0-9][a-z0-9_:-]{0,63}$")

_FRONTMATTER_DELIM = "---"

_INLINE_SHELL_RE = re.compile(r"!\s*`")
_FENCE_SHELL_RE = re.compile(r"^\s*```!\s*$", re.MULTILINE)


class ZcodeCommandError(ValueError):
    pass


@dataclass(frozen=True)
class ZcodeCommand:

    name: str
    plugin: str
    version: str
    description: str
    argument_hint: str
    skills: tuple[str, ...]
    template: str
    source: str

    def descriptor(self) -> dict[str, Any]:
        return {
            "name": self.name,
            "plugin": self.plugin,
            "version": self.version,
            "description": self.description,
            "argument_hint": self.argument_hint,
            "skills": list(self.skills),
            "template": self.template,
            "source": self.source,
        }


def _strip_quotes(value: str) -> str:
    if len(value) >= 2 and value[0] == value[-1] and value[0] in "\"'":
        return value[1:-1]
    return value


def _split_frontmatter(text: str) -> tuple[dict[str, str], str]:
    norm = text.replace("\r\n", "\n").replace("\r", "\n")
    lines = norm.split("\n")
    if not lines or lines[0].strip() != _FRONTMATTER_DELIM:
        return {}, norm
    end = next(
        (i for i in range(1, len(lines)) if lines[i].strip() == _FRONTMATTER_DELIM),
        None,
    )
    if end is None:
        raise ZcodeCommandError("frontmatter is not closed by a second '---'")

    meta: dict[str, str] = {}
    for raw in lines[1:end]:
        if not raw.strip() or raw.lstrip().startswith("#"):
            continue
        if raw[:1].isspace():
            continue
        key, sep, value = raw.partition(":")
        if not sep:
            continue
        key = key.strip().lower()
        if key:
            meta[key] = _strip_quotes(value.strip())
    body = "\n".join(lines[end + 1 :]).lstrip("\n")
    return meta, body


def _parse_skills(raw: str) -> tuple[str, ...]:
    value = raw.strip()
    if not value:
        return ()
    if value.startswith("[") and value.endswith("]"):
        value = value[1:-1]
    return tuple(part.strip().strip("\"'") for part in value.split(",") if part.strip())


def _first_body_line(body: str) -> str:
    for line in body.splitlines():
        text = line.strip()
        if text:
            return text
    return ""


def parse_command_text(
    text: str,
    *,
    name: str,
    plugin: str,
    version: str,
    source: str,
) -> ZcodeCommand:
    if len(name) > MAX_NAME_CHARS or not _NAME_RE.match(name):
        raise ZcodeCommandError(f"invalid command name {name!r}")

    meta, body = _split_frontmatter(text)
    template = body.strip()
    description = (meta.get("description") or "").strip() or _first_body_line(template)
    if not description:
        raise ZcodeCommandError("command has neither a description nor a non-empty body")

    if _INLINE_SHELL_RE.search(template) or _FENCE_SHELL_RE.search(template):
        raise ZcodeCommandError("dynamic shell blocks are not allowed in plugin commands")

    return ZcodeCommand(
        name=name,
        plugin=plugin,
        version=version,
        description=description,
        argument_hint=(meta.get("argument-hint") or "").strip(),
        skills=_parse_skills(meta.get("skills") or ""),
        template=template,
        source=source,
    )


def _commands_root(package: ZcodePackage) -> Path | None:
    if package.path is None or not package.commands:
        return None
    raw = Path(package.commands)
    if raw.is_absolute() or ".." in raw.parts:
        logger.warning(
            "ZCode 插件 %s@%s 的 commands=%r 越界，已忽略",
            package.name,
            package.version,
            package.commands,
        )
        return None
    target = (package.path / raw).resolve()
    try:
        target.relative_to(package.path.resolve())
    except ValueError:
        logger.warning(
            "ZCode 插件 %s@%s 的 commands=%r 越界，已忽略",
            package.name,
            package.version,
            package.commands,
        )
        return None
    if not target.is_dir():
        logger.warning(
            "ZCode 插件 %s@%s 声明了 commands=%r，但目录不存在：%s",
            package.name,
            package.version,
            package.commands,
            target,
        )
        return None
    return target


def _command_files(commands_root: Path) -> list[Path]:
    return sorted(
        (p for p in commands_root.rglob("*.md") if p.is_file()),
        key=lambda p: p.relative_to(commands_root).as_posix(),
    )


def _command_name(path: Path, commands_root: Path) -> str:
    rel = path.relative_to(commands_root).with_suffix("")
    raw = ":".join(rel.parts)
    if len(raw) > MAX_NAME_CHARS or not _NAME_RE.match(raw):
        raise ZcodeCommandError(f"invalid command file name {raw!r}")
    return raw.lower()


def load_commands(root: Path | None = None) -> list[ZcodeCommand]:
    out: list[ZcodeCommand] = []
    seen: set[str] = set()
    for package in load_packages(root):
        if not package.loadable:
            continue
        commands_root = _commands_root(package)
        if commands_root is None:
            continue
        for path in _command_files(commands_root):
            try:
                name = _command_name(path, commands_root)
                command = parse_command_text(
                    path.read_text(encoding="utf-8"),
                    name=name,
                    plugin=package.name,
                    version=package.version,
                    source=path.relative_to(commands_root).as_posix(),
                )
            except (OSError, UnicodeDecodeError, ZcodeCommandError) as exc:
                logger.warning(
                    "ZCode 插件命令 %s 解析失败，已跳过：%s",
                    path.name,
                    exc,
                )
                continue
            if command.name in seen:
                logger.warning(
                    "ZCode 插件命令 /%s 重复（%s），保留先加载的那条",
                    command.name,
                    package.name,
                )
                continue
            seen.add(command.name)
            out.append(command)
    return out


def command_descriptors(root: Path | None = None) -> list[dict[str, Any]]:
    return [command.descriptor() for command in load_commands(root)]
