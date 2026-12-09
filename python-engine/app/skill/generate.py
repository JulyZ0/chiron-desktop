from __future__ import annotations

import logging
from dataclasses import dataclass, field
from typing import Any

logger = logging.getLogger(__name__)

DEFAULT_MAX_TOKENS = 1200
MAX_NAME_CHARS = 64
SLUG_MAX_CHARS = 32


@dataclass
class GenerateOutcome:

    ok: bool
    name: str = ""
    text: str = ""
    skill: dict[str, Any] = field(default_factory=dict)
    path: str = ""
    error: str = ""


def slugify(description: str) -> str:
    raw = (description or "").strip().lower()
    out = []
    for ch in raw:
        if ch.isascii() and (ch.isalnum() or ch in "-_"):
            out.append(ch)
        elif ch in " \t\r\n":
            out.append("_")
    slug = "".join(out).strip("_")
    while "__" in slug:
        slug = slug.replace("__", "_")
    slug = slug[:SLUG_MAX_CHARS].strip("_")
    return slug or "generated_skill"


def _name_is_safe(name: str) -> bool:
    from app.skill.store import validate_skill_name

    try:
        validate_skill_name(name)
    except ValueError:
        return False
    return True


def extract_markdown(text: str) -> str:
    raw = (text or "").strip()
    if not raw.startswith("```"):
        return raw
    lines = raw.splitlines()
    body = lines[1:]
    if body and body[-1].strip().startswith("```"):
        body = body[:-1]
    return "\n".join(body).strip()


async def _llm_generate(*, name: str, description: str, model: str, max_tokens: int) -> str:
    from app.main import get_gateway

    try:
        gateway = await get_gateway()
    except Exception:  # noqa: BLE001 — 引擎未初始化
        gateway = None
    if gateway is None:
        logger.warning("skill generate: LLM gateway unavailable")
        return ""

    from app.config import settings

    prompt = [
        {
            "role": "system",
            "content": (
                "You write agent skills as ONE SKILL.md file. Reply with the file content ONLY "
                "(no commentary, no code fences). The file MUST begin with a YAML frontmatter "
                "block delimited by '---' lines, containing at least `name` and `description`. "
                f"Use exactly this name: {name}. Keep `description` under 1024 characters. "
                "Then write a concise, actionable body (what the skill does, when to use it, "
                "the steps to follow)."
            ),
        },
        {
            "role": "user",
            "content": f"name: {name}\ndescription: {description}\n\nWrite the SKILL.md now.",
        },
    ]
    try:
        from app.providers.session_context import llm_session_scope, stable_key

        with llm_session_scope("skill-generate", key=stable_key(f"{name}\n{description}")):
            response = await gateway.chat(
                messages=prompt, model=model or settings.default_model, max_tokens=max_tokens
            )
    except Exception as exc:  # noqa: BLE001 — 生成失败以结构化结果返回
        logger.info("skill generate: LLM call failed: %s", str(exc)[:160])
        return ""
    return str(getattr(response, "content", "") or "")


async def generate_skill_md(
    *,
    description: str,
    name: str = "",
    install: bool = False,
    store: Any = None,
    model: str = "",
    max_tokens: int = DEFAULT_MAX_TOKENS,
) -> GenerateOutcome:
    text_description = (description or "").strip()
    if not text_description:
        return GenerateOutcome(ok=False, error="description is required")

    skill_name = (name or "").strip() or slugify(text_description)
    if not _name_is_safe(skill_name):
        return GenerateOutcome(ok=False, error=f"invalid skill name: {skill_name!r}")

    raw = await _llm_generate(
        name=skill_name, description=text_description, model=model, max_tokens=max_tokens
    )
    generated = extract_markdown(raw)
    if not generated:
        return GenerateOutcome(ok=False, name=skill_name, error="LLM returned no content")

    from app.skill.skillmd import MAX_DESCRIPTION_CHARS, SkillMdError, parse_frontmatter

    try:
        meta, body = parse_frontmatter(generated)
    except SkillMdError as exc:
        return GenerateOutcome(
            ok=False, name=skill_name, text=generated, error=f"invalid frontmatter: {exc}"
        )

    declared = str(meta.get("name") or "").strip()
    if declared != skill_name:
        return GenerateOutcome(
            ok=False,
            name=skill_name,
            text=generated,
            error=f"frontmatter name {declared!r} != requested {skill_name!r}",
        )
    declared_description = str(meta.get("description") or "").strip()
    if not declared_description:
        return GenerateOutcome(
            ok=False, name=skill_name, text=generated, error="frontmatter is missing description"
        )
    if len(declared_description) > MAX_DESCRIPTION_CHARS:
        return GenerateOutcome(
            ok=False,
            name=skill_name,
            text=generated,
            error=f"description too long ({len(declared_description)} > {MAX_DESCRIPTION_CHARS})",
        )
    if not body.strip():
        return GenerateOutcome(ok=False, name=skill_name, text=generated, error="body is empty")

    outcome = GenerateOutcome(ok=True, name=skill_name, text=generated)
    outcome.skill = {
        "name": skill_name,
        "description": declared_description,
        "version": str(meta.get("version") or "0.1.0"),
        "exec": {"type": "prompt", "source": ""},
    }

    if not install or store is None:
        return outcome

    from app.skill.skillmd import load_skill_dir
    from app.skill.store import ORIGIN_GENERATED

    try:
        path = store.save_skill_md(skill_name, generated)
    except Exception as exc:  # noqa: BLE001
        return GenerateOutcome(
            ok=False, name=skill_name, text=generated, error=f"failed to write SKILL.md: {exc}"
        )

    try:
        skill = load_skill_dir(path.parent)
    except Exception as exc:  # noqa: BLE001 — 复查不通过 ⇒ 回滚，不留半个坏技能
        store.delete_skill_dir(skill_name)
        return GenerateOutcome(
            ok=False,
            name=skill_name,
            text=generated,
            error=f"generated skill failed validation on load: {exc}",
        )

    outcome.path = str(path)
    try:
        store.update_meta(skill_name, origin=ORIGIN_GENERATED)
        refreshed = store.get(skill_name)
        if refreshed is not None:
            skill = refreshed
    except Exception as exc:  # noqa: BLE001
        logger.warning("skill generate: failed to tag origin for %r: %s", skill_name, exc)
    outcome.skill = skill.to_dict()
    return outcome
