from __future__ import annotations

import json
import logging
from collections.abc import Mapping
from dataclasses import dataclass
from typing import Any

from app.tools.context import to_tenant_int

logger = logging.getLogger(__name__)

DEFAULT_MAX_TURNS = 5
DEFAULT_TIMEOUT_SECONDS = 120
DEFAULT_MAX_DEPTH = 1
DEFAULT_OUTPUT_MAX_CHARS = 2000
DEFAULT_SUMMARY_MAX_CHARS = 4000
PROFILE_KIND = "subagent"

LOAD_PROFILE_SQL = """
SELECT id, name, description, system_prompt, llm_config, max_turns, timeout_seconds,
       skills, plugins, kb_id
  FROM agents
 WHERE kind = $1
   AND (id = $2 OR name = $2)
   AND tenant_id = $3
   AND (user_id = $4 OR user_id IS NULL OR visibility = 'public')
 LIMIT 1
"""


@dataclass(frozen=True)
class ProfileSpec:

    id: str = ""
    name: str = ""
    description: str = ""
    system_prompt: str = ""
    allowed_tools: tuple[str, ...] = ()
    disallowed_tools: tuple[str, ...] = ()
    read_only: bool = False
    write_paths: tuple[str, ...] = ()
    model: str = ""
    effort: str = ""
    max_turns: int = DEFAULT_MAX_TURNS
    timeout_seconds: int = DEFAULT_TIMEOUT_SECONDS
    max_depth: int = DEFAULT_MAX_DEPTH
    output_max_chars: int = DEFAULT_OUTPUT_MAX_CHARS
    summary_max_chars: int = DEFAULT_SUMMARY_MAX_CHARS
    isolation: str = "none"
    skills: tuple[str, ...] = ()
    plugins: tuple[str, ...] = ()
    kb_id: str = ""

    def llm_config(self) -> dict[str, Any]:
        cfg: dict[str, Any] = {}
        if self.model:
            cfg["model"] = self.model
        if self.effort:
            cfg["effort"] = self.effort
        return cfg




def _as_tuple(value: Any) -> tuple[str, ...]:
    if value is None:
        return ()
    if isinstance(value, str):
        items = value.split(",")
    elif isinstance(value, (list, tuple, set)):
        items = [str(v) for v in value]
    else:
        return ()
    return tuple(v.strip() for v in items if str(v).strip())


def _as_int(value: Any, default: int, *, minimum: int = 1) -> int:
    try:
        n = int(value)
    except (TypeError, ValueError):
        return default
    return n if n >= minimum else default


def _as_bool(value: Any, default: bool = False) -> bool:
    if isinstance(value, bool):
        return value
    if isinstance(value, str):
        lowered = value.strip().lower()
        if lowered in ("true", "1", "yes", "on"):
            return True
        if lowered in ("false", "0", "no", "off"):
            return False
    return default


def _as_mapping(value: Any) -> dict[str, Any]:
    if isinstance(value, Mapping):
        return dict(value)
    if isinstance(value, str) and value.strip():
        try:
            parsed = json.loads(value)
        except ValueError:
            return {}
        return dict(parsed) if isinstance(parsed, Mapping) else {}
    return {}


def parse_profile_row(row: Mapping[str, Any]) -> ProfileSpec:
    llm = _as_mapping(row.get("llm_config"))
    sub = _as_mapping(llm.get("subagent"))

    def pick(key: str, default: Any = None) -> Any:
        if key in sub:
            return sub[key]
        return llm.get(key, default)

    return ProfileSpec(
        id=str(row.get("id") or ""),
        name=str(row.get("name") or ""),
        description=str(row.get("description") or ""),
        system_prompt=str(row.get("system_prompt") or ""),
        allowed_tools=_as_tuple(pick("allowed_tools")),
        disallowed_tools=_as_tuple(pick("disallowed_tools")),
        read_only=_as_bool(pick("read_only"), False),
        write_paths=_as_tuple(pick("write_paths")),
        model=str(pick("model") or ""),
        effort=str(pick("effort") or ""),
        max_turns=_as_int(row.get("max_turns"), DEFAULT_MAX_TURNS),
        timeout_seconds=_as_int(row.get("timeout_seconds"), DEFAULT_TIMEOUT_SECONDS),
        max_depth=_as_int(pick("max_depth"), DEFAULT_MAX_DEPTH, minimum=0),
        output_max_chars=_as_int(pick("output_max_chars"), DEFAULT_OUTPUT_MAX_CHARS),
        summary_max_chars=_as_int(pick("summary_max_chars"), DEFAULT_SUMMARY_MAX_CHARS),
        isolation=str(pick("isolation") or "none"),
        skills=_as_tuple(row.get("skills")),
        plugins=_as_tuple(row.get("plugins")),
        kb_id=str(row.get("kb_id") or ""),
    )


async def load_profile(
    pool: Any,
    *,
    ref: str,
    tenant_id: int = 0,
    user_id: str = "",
) -> ProfileSpec | None:
    ref = (ref or "").strip()
    if not ref:
        return None
    if pool is None:
        logger.debug("load_profile 跳过：无数据库连接池")
        return None
    try:
        row = await pool.fetchrow(
            LOAD_PROFILE_SQL, PROFILE_KIND, ref, to_tenant_int(tenant_id), user_id or ""
        )
    except Exception as exc:  # noqa: BLE001 - Profile 解析失败不应阻断委派
        logger.warning("load_profile 失败（ref=%s）: %s", ref, str(exc)[:200])
        return None
    if not row:
        return None
    spec = parse_profile_row(dict(row))
    if not spec.name:
        spec = ProfileSpec(**{**spec.__dict__, "name": spec.id})
    return spec
