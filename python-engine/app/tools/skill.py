from __future__ import annotations

import json
import logging
import os
import re
from typing import Any

from app.skill.manager import SkillType
from app.skill.store import SkillDef, SkillStore
from app.tools.registry import registry

logger = logging.getLogger(__name__)

_skill_root = os.getenv("SKILL_STORE_PATH", os.path.join(".", "data", "skills"))
_store: SkillStore | None = None


def _shared_store() -> SkillStore:
    global _store
    if _store is None:
        _store = SkillStore()
    return _store


def _get_store() -> SkillStore:
    from app.tools.context import get_tenant_id_int, get_user_id

    uid = get_user_id()
    tid = get_tenant_id_int()
    if uid or tid:
        try:
            return SkillStore(tenant_id=tid, user_id=uid)
        except ValueError as e:
            logger.warning(
                "skill store: invalid identity from context, fallback to shared: %s", e
            )
    return _shared_store()


async def skill_list() -> dict[str, Any]:
    store = _get_store()
    skills = store.list()
    if not skills:
        return {
            "output": "No skills installed.",
            "count": 0,
            "skills": [],
            "load_warnings": store.last_warnings,
        }
    lines = [
        f"  - {s.name}: {s.description} (v{s.version}, {s.exec_type})" for s in skills
    ]
    payload = []
    for s in skills:
        item = s.to_dict()
        item["source"] = s.scope
        payload.append(item)
    return {
        "output": "\n".join(lines),
        "count": len(skills),
        "skills": payload,
        "load_warnings": store.last_warnings,
    }


_SKILL_FETCH_MAX_BYTES = 1_048_576


async def _fetch_skill_json(url: str) -> Any:
    from app.config import settings
    from app.tools.ssrf import assert_safe_url

    assert_safe_url(url)

    from app.http_client import shared_client

    total = 0
    chunks: list[bytes] = []
    async with shared_client(timeout=settings.http_timeout_default) as client:
        async with client.stream("GET", url) as resp:
            resp.raise_for_status()
            async for chunk in resp.aiter_bytes():
                total += len(chunk)
                if total > _SKILL_FETCH_MAX_BYTES:
                    msg = f"remote skill payload too large (max {_SKILL_FETCH_MAX_BYTES} bytes)"
                    raise RuntimeError(msg)
                chunks.append(chunk)
    return json.loads(b"".join(chunks))


async def skill_install(
    url: str = "", file: str = "", inline: str = ""
) -> dict[str, Any]:
    if not url and not file and not inline:
        return {"error": "one of url, file, or inline is required"}

    try:
        if inline:
            if len(inline) > 1_048_576:
                return {"error": "inline skill definition too large (max 1MB)"}
            data = json.loads(inline)
        elif file:
            from app.tools.core import _safe_path

            safe_file = _safe_path(file, str(_get_store().root))
            if safe_file.stat().st_size > 1_048_576:
                return {"error": "skill file too large (max 1MB)"}
            data = json.loads(safe_file.read_text(encoding="utf-8"))
        else:
            payload = await _fetch_skill_json(url)
            if not isinstance(payload, dict):
                return {"error": "remote skill definition must be a JSON object"}
            data = payload
    except ValueError as e:
        return {"error": str(e)}
    except Exception as e:
        return {"error": f"failed to load skill definition: {e}"}

    name = data.get("name", "")
    if not name or not isinstance(name, str):
        return {"error": "skill name is required"}
    if not re.match(r"^[a-z0-9][a-z0-9-]{0,63}$", name):
        return {"error": "skill name must match [a-z0-9][a-z0-9-]{0,63}"}
    if not data.get("description"):
        return {"error": "skill description is required"}

    exec_cfg = data.get("exec", {})
    skill = SkillDef(
        name=name,
        description=data.get("description", ""),
        version=data.get("version", "0.1.0"),
        author=data.get("author", ""),
        tags=data.get("tags", []),
        exec_type=exec_cfg.get("type", "prompt"),
        source=exec_cfg.get("source", ""),
        parameters=data.get("parameters", []),
    )
    _get_store().save(skill)
    return {
        "output": f"Skill installed: {skill.name} (v{skill.version})\n{json.dumps(skill.to_dict(), ensure_ascii=False, indent=2)}",
        "skill": skill.name,
        "version": skill.version,
    }


async def skill_generate(
    description: str, install: bool = False, name: str = ""
) -> dict[str, Any]:
    from app.skill.generate import generate_skill_md

    outcome = await generate_skill_md(
        description=description,
        name=name,
        install=bool(install),
        store=_get_store() if install else None,
    )
    if not outcome.ok:
        return {"error": outcome.error}

    result: dict[str, Any] = {
        "output": (
            f"Generated skill: {outcome.name}\n"
            f"{json.dumps(outcome.skill, ensure_ascii=False, indent=2)}"
        ),
        "skill": outcome.skill,
        "name": outcome.name,
        "type": "prompt",
    }
    if install:
        result["installed"] = True
        result["path"] = outcome.path
    return result


async def skill_discover(url: str = "") -> dict[str, Any]:
    results: list[dict[str, Any]] = []

    if url:
        try:
            payload = await _fetch_skill_json(url)
            if not isinstance(payload, list):
                return {"error": "remote skill catalog must be a JSON array"}
            items = payload
            installed_names = {s.name for s in _get_store().list()}
            for item in items:
                name = item.get("name", "")
                results.append(
                    {
                        "name": name,
                        "description": item.get("description", ""),
                        "version": item.get("version", ""),
                        "author": item.get("author", ""),
                        "source": item.get("source", url),
                            "installed": name in installed_names,
                        }
                    )
        except Exception as e:
            return {"error": f"discover remote failed: {e}"}
    else:
        for s in _get_store().list():
            results.append(
                {
                    "name": s.name,
                    "description": s.description,
                    "version": s.version,
                    "author": s.author,
                    "source": s.source,
                    "installed": True,
                }
            )

    lines = [
        f"  [{'✓' if r['installed'] else ' '}] {r['name']}: {r['description']} (v{r['version']})"
        for r in results
    ]
    return {
        "output": f"Available skills ({len(results)})\n" + "\n".join(lines),
        "count": len(results),
        "results": results,
    }


async def skill_run(name: str, params: str | dict[str, Any] = "{}") -> dict[str, Any]:
    skill = _get_store().get(name)
    if not skill:
        return {"error": f"Skill not found: {name}"}
    if not skill.enabled:
        return {"error": f"Skill '{name}' is disabled"}

    try:
        param_dict = json.loads(params) if isinstance(params, str) else (params or {})
    except json.JSONDecodeError:
        param_dict = {"input": params}
    if not isinstance(param_dict, dict):
        param_dict = {"input": param_dict}

    try:
        if skill.exec_type == SkillType.PROMPT:
            output = await _run_prompt_skill(skill, param_dict)
        elif skill.exec_type == SkillType.PYTHON_SCRIPT:
            output = await _run_python_skill(skill, param_dict)
        elif skill.exec_type == SkillType.SHELL_COMMAND:
            output = await _run_shell_skill(skill, param_dict)
        elif skill.exec_type == SkillType.HTTP_REQUEST:
            output = await _run_http_skill(skill, param_dict)
        else:
            return {"error": f"Unsupported skill type: {skill.exec_type}"}
    except Exception as e:  # noqa: BLE001 — 执行异常以结构化结果返回，便于模型自纠
        return {"error": f"skill execution failed: {e}"}

    return {"output": output, "skill": name, "exec_type": skill.exec_type}


def _render_template(
    source: str, params: dict[str, Any], parameters: list[dict[str, Any]]
) -> str:
    merged: dict[str, Any] = {}
    for p in parameters or []:
        if "default" in p:
            merged[p.get("name", "")] = p.get("default")
    merged.update(params or {})
    rendered = source
    for key, value in merged.items():
        rendered = rendered.replace("{" + key + "}", str(value))
    return rendered


async def _run_prompt_skill(skill: SkillDef, params: dict[str, Any]) -> str:
    from app.main import get_gateway

    try:
        gateway = await get_gateway()
    except Exception:  # noqa: BLE001 — 引擎未初始化时明确报错
        return "error: LLM gateway not initialized"
    if gateway is None:
        return "error: LLM gateway not initialized"

    prompt = _render_template(skill.source, params, skill.parameters)
    messages: list[dict[str, str]] = [{"role": "user", "content": prompt}]
    text = ""
    async for chunk in gateway.chat_stream(messages=messages):
        if chunk.content:
            text += chunk.content
    return text or "(empty response)"


async def _run_python_skill(skill: SkillDef, params: dict[str, Any]) -> str:
    from app.tools.run_code import run_code

    code = _render_template(skill.source, params, skill.parameters)
    result = await run_code(code, description=f"skill:{skill.name}")
    if result.get("isError"):
        return f"error: {result.get('message', 'execution failed')}"
    value = result.get("result", result.get("output", ""))
    if value is None or value == "":
        logs = (result.get("logs") or "").strip()
        return logs or "(no output)"
    return str(value)


async def _run_shell_skill(skill: SkillDef, params: dict[str, Any]) -> str:
    from app.tools.sandbox import run_in_sandbox

    command = _render_template(skill.source, params, skill.parameters)
    result = await run_in_sandbox(command)
    if result.get("error"):
        return f"error: {result['error']}"
    stdout = (result.get("stdout") or "").strip()
    stderr = (result.get("stderr") or "").strip()
    parts = []
    if stdout:
        parts.append(stdout)
    if stderr:
        parts.append(f"[stderr] {stderr}")
    return "\n".join(parts) or "(empty output)"


async def _run_http_skill(skill: SkillDef, params: dict[str, Any]) -> str:
    from app.config import settings
    from app.tools.ssrf import fetch_url_safe

    url = _render_template(skill.source, params, skill.parameters).strip()
    if not url.startswith(("http://", "https://")):
        return f"error: invalid url: {url}"
    from app.http_client import shared_client

    async with shared_client(timeout=settings.http_timeout_web) as client:
        resp = await fetch_url_safe(client, url)
        text = resp.text[:20000]
    return f"[HTTP {resp.status_code}]\n{text}"


registry.register(
    name="skill_list",
    description="List all installed skills with their descriptions and versions.",
    parameters={"type": "object", "properties": {}},
    handler=skill_list,
    concurrency_safe=True,
)

registry.register(
    name="skill_install",
    description="Install a skill from a URL, local file path, or inline JSON definition.",
    parameters={
        "type": "object",
        "properties": {
            "url": {"type": "string", "default": ""},
            "file": {"type": "string", "default": ""},
            "inline": {"type": "string", "default": ""},
        },
    },
    handler=skill_install,
)

registry.register(
    name="skill_generate",
    description=(
        "Generate a new skill (SKILL.md) from a natural language description with the LLM, "
        "validating the result before anything is written; optionally install it. "
        "Rejects invalid output with the concrete reason."
    ),
    parameters={
        "type": "object",
        "properties": {
            "description": {"type": "string"},
            "install": {"type": "boolean", "default": False},
            "name": {
                "type": "string",
                "default": "",
                "description": (
                    "Optional skill name (directory name). Omit to derive it from the "
                    "description. Must match the generated frontmatter `name`."
                ),
            },
        },
        "required": ["description"],
    },
    handler=skill_generate,
)

registry.register(
    name="skill_discover",
    description="Discover available skills from local directory or remote index.",
    parameters={
        "type": "object",
        "properties": {
            "url": {"type": "string", "default": ""},
        },
    },
    handler=skill_discover,
    concurrency_safe=True,
)

registry.register(
    name="skill_run",
    description="Execute an installed skill: render its prompt template with provided parameters and return the result.",
    parameters={
        "type": "object",
        "properties": {
            "name": {"type": "string", "description": "Name of the installed skill"},
            "params": {
                "type": "string",
                "default": "{}",
                "description": "JSON string of parameters to inject into the skill template",
            },
        },
        "required": ["name"],
    },
    handler=skill_run,
)
