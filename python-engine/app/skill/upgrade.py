from __future__ import annotations

import json
import logging
import re
import time
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from app.skill.store import (
    ORIGIN_MARKET_PREFIX,
    SkillDef,
    SkillStore,
    _atomic_write_text,
    parse_market_origin,
)

logger = logging.getLogger(__name__)

REASON_ALREADY_LATEST = "already_latest"
REASON_NOT_MARKET = "not_market"
REASON_NO_SOURCE = "no_source"
REASON_BUNDLED = "bundled_with_app"
REASON_FETCH_FAILED = "fetch_failed"
REASON_INVALID = "invalid_definition"
REASON_NAME_MISMATCH = "name_mismatch"
REASON_WRITE_FAILED = "write_failed"

_VERSION_PART_RE = re.compile(r"[.+-]")


def version_key(version: str) -> tuple[tuple[int, ...], tuple[str, ...]]:
    raw = str(version or "").strip()
    if raw[:1] in ("v", "V"):
        raw = raw[1:]
    core: list[int] = []
    pre: list[str] = []
    for part in _VERSION_PART_RE.split(raw):
        if not part:
            continue
        if part.isdigit():
            core.append(int(part))
        else:
            pre.append(part)
    return tuple(core), tuple(pre)


def compare_versions(a: str, b: str) -> int:
    core_a, pre_a = version_key(a)
    core_b, pre_b = version_key(b)
    for i in range(max(len(core_a), len(core_b))):
        x = core_a[i] if i < len(core_a) else 0
        y = core_b[i] if i < len(core_b) else 0
        if x != y:
            return 1 if x > y else -1
    if pre_a == pre_b:
        return 0
    if not pre_a:
        return 1
    if not pre_b:
        return -1
    return 1 if pre_a > pre_b else -1


def is_newer(remote: str, current: str) -> bool:
    return compare_versions(remote, current) > 0


@dataclass
class UpgradeOutcome:

    ok: bool
    updated: bool = False
    reason: str = ""
    current: str = ""
    latest: str = ""
    error: str = ""
    skill: dict[str, Any] = field(default_factory=dict)


def pick_definition(manifest: Any, name: str) -> dict[str, Any] | None:
    if isinstance(manifest, dict):
        return manifest
    if isinstance(manifest, list):
        for item in manifest:
            if isinstance(item, dict) and str(item.get("name") or "") == name:
                return item
    return None


def build_upgraded_skill(
    data: dict[str, Any], *, name: str, previous: SkillDef
) -> tuple[SkillDef | None, str]:
    remote_name = str(data.get("name") or "").strip()
    if not remote_name:
        return None, REASON_INVALID
    if remote_name != name:
        return None, REASON_NAME_MISMATCH

    exec_cfg = data.get("exec") or {}
    if not isinstance(exec_cfg, dict):
        return None, REASON_INVALID

    version = str(data.get("version") or "0.1.0").strip() or "0.1.0"
    description = data.get("description")
    if description is None:
        description = ""
    if not isinstance(description, str) or not description.strip():
        return None, REASON_INVALID

    try:
        tags = [str(t) for t in (data.get("tags") or [])]
        parameters = data.get("parameters") or []
        if not isinstance(parameters, list):
            parameters = []
        raw_metadata = data.get("metadata")
        metadata: dict[str, Any] = raw_metadata if isinstance(raw_metadata, dict) else {}
        if not str(metadata.get("source_url") or "").strip():
            inherited = str((previous.metadata or {}).get("source_url") or "").strip()
            if inherited:
                metadata = {**metadata, "source_url": inherited}
        return (
            SkillDef(
                name=name,
                description=description.strip(),
                version=version,
                author=str(data.get("author") or ""),
                tags=tags,
                exec_type=str(exec_cfg.get("type") or "prompt"),
                source=str(exec_cfg.get("source") or ""),
                parameters=parameters,
                installed_at=time.time(),
                enabled=previous.enabled,
                license=str(data.get("license") or ""),
                compatibility=str(data.get("compatibility") or ""),
                allowed_tools=[str(t) for t in (data.get("allowed_tools") or [])],
                metadata=metadata,
                auto_inject=previous.auto_inject,
                origin=previous.origin,
            ),
            "",
        )
    except (TypeError, ValueError) as exc:
        logger.info("skill upgrade: bad definition for %r: %s", name, exc)
        return None, REASON_INVALID


def write_upgrade(store: SkillStore, skill: SkillDef) -> Path:
    path = store.root / f"{skill.name}.skill.json"
    _atomic_write_text(path, json.dumps(skill.to_dict(), ensure_ascii=False, indent=2))
    return path


async def upgrade_skill(
    store: SkillStore,
    name: str,
    *,
    source_url: str = "",
) -> UpgradeOutcome:
    previous = store.get(name)
    if previous is None:
        return UpgradeOutcome(ok=False, reason=REASON_NO_SOURCE, error=f"skill {name!r} not found")

    current = previous.version or "0.1.0"
    if not str(previous.origin or "").startswith(ORIGIN_MARKET_PREFIX):
        return UpgradeOutcome(
            ok=False,
            reason=REASON_NOT_MARKET,
            current=current,
            error=(
                f"skill {name!r} is not market-installed (origin={previous.origin or '<empty>'}); "
                "only market skills can be upgraded"
            ),
        )
    parsed_origin = parse_market_origin(previous.origin)
    if parsed_origin is None:
        return UpgradeOutcome(
            ok=False, reason=REASON_NO_SOURCE, current=current,
            error=f"malformed market origin: {previous.origin!r}",
        )

    url = (source_url or "").strip() or str(previous.metadata.get("source_url") or "").strip()
    if not url and parsed_origin[0] == "builtin":
        return UpgradeOutcome(
            ok=True, updated=False, reason=REASON_BUNDLED, current=current, latest=current,
        )
    if not url:
        return UpgradeOutcome(
            ok=False,
            reason=REASON_NO_SOURCE,
            current=current,
            error=(
                "no upgrade source: pass `source_url` (the market catalog or skill definition "
                "URL) or reinstall the skill so its source is recorded"
            ),
        )

    from app.tools.skill import _fetch_skill_json

    try:
        manifest = await _fetch_skill_json(url)
    except Exception as exc:  # noqa: BLE001 — 上游/校验失败都以结构化结果返回
        logger.info("skill upgrade: fetch %s failed: %s", url, str(exc)[:200])
        return UpgradeOutcome(
            ok=False, reason=REASON_FETCH_FAILED, current=current,
            error=f"failed to fetch {url}: {exc}",
        )

    data = pick_definition(manifest, name)
    if data is None:
        return UpgradeOutcome(
            ok=False, reason=REASON_INVALID, current=current,
            error=f"source manifest has no definition for {name!r}",
        )

    latest = str(data.get("version") or "0.1.0").strip() or "0.1.0"
    if not is_newer(latest, current):
        return UpgradeOutcome(
            ok=True, updated=False, reason=REASON_ALREADY_LATEST, current=current, latest=latest,
        )

    skill, reason = build_upgraded_skill(data, name=name, previous=previous)
    if skill is None:
        return UpgradeOutcome(
            ok=False, reason=reason, current=current, latest=latest,
            error=f"remote definition rejected: {reason}",
        )

    try:
        write_upgrade(store, skill)
    except OSError as exc:
        return UpgradeOutcome(
            ok=False, reason=REASON_WRITE_FAILED, current=current, latest=latest,
            error=f"failed to write upgraded skill: {exc}",
        )

    return UpgradeOutcome(
        ok=True, updated=True, current=current, latest=latest, skill=skill.to_dict(),
    )
