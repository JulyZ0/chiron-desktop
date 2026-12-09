from __future__ import annotations

import json
import logging
import re
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from app.config import settings
from app.hooks import audit, events
from app.hooks.manager import (
    HANDLER_COMMAND,
    HANDLER_PYTHON,
    HANDLER_WEBHOOK,
    OWNER_DEPLOYMENT,
    HookManager,
    hooks,
)

logger = logging.getLogger(__name__)

MAX_FILE_BYTES = 1 << 20
MAX_HOOKS_PER_LOAD = 64
MAX_CODE_BYTES = 64 << 10
MAX_COMMAND_BYTES = 64 << 10
MAX_URL_CHARS = 2048
MAX_MATCHER_CHARS = 256
SUPPORTED_TYPES: frozenset[str] = frozenset({HANDLER_PYTHON, HANDLER_COMMAND, HANDLER_WEBHOOK})
CONFIG_EVENT = "*"
CONFIG_HOOK = "<config>"


@dataclass(frozen=True)
class LoadResult:

    loaded: int = 0
    skipped: int = 0
    failed: bool = False
    reason: str = ""


def _audit(outcome: str, reason: str) -> None:
    audit.record_hook(
        event=CONFIG_EVENT,
        hook=CONFIG_HOOK,
        owner=OWNER_DEPLOYMENT,
        outcome=outcome,
        reason=reason,
    )


def _fail(reason: str) -> LoadResult:
    logger.error("hooks config rejected: %s", reason)
    _audit("config_failed", reason)
    return LoadResult(failed=True, reason=reason)


def _skip(reason: str) -> None:
    logger.warning("hooks config entry skipped: %s", reason)
    _audit("config_skipped", reason)


def _text(value: Any) -> str:
    return value if isinstance(value, str) else ""


def _register_group(
    manager: HookManager,
    event: str,
    entry: Any,
    *,
    budget: int,
) -> tuple[int, int]:
    if not isinstance(entry, dict):
        _skip(f"{event}: entry is not an object")
        return 0, 1
    raw_matcher = _text(entry.get("matcher"))
    if len(raw_matcher) > MAX_MATCHER_CHARS:
        _skip(f"{event}: matcher exceeds {MAX_MATCHER_CHARS} chars")
        return 0, 1
    if raw_matcher and not events.matcher_applies(event):
        _skip(f"{event}: matcher is only valid on tool events")
        return 0, 1
    if raw_matcher:
        try:
            re.compile(raw_matcher)
        except re.error as exc:
            _skip(f"{event}: invalid matcher regex: {exc}")
            return 0, 1

    items = entry.get("hooks")
    if not isinstance(items, list) or not items:
        _skip(f"{event}: missing non-empty 'hooks' array")
        return 0, 1

    loaded = 0
    skipped = 0
    for index, item in enumerate(items):
        if loaded >= budget:
            _skip(f"{event}: hook budget ({MAX_HOOKS_PER_LOAD}) reached; remaining entries ignored")
            skipped += len(items) - index
            break
        if not isinstance(item, dict):
            _skip(f"{event}[{index}]: hook is not an object")
            skipped += 1
            continue
        kind = _text(item.get("type")) or HANDLER_PYTHON
        if kind not in SUPPORTED_TYPES:
            supported = ", ".join(sorted(SUPPORTED_TYPES))
            _skip(f"{event}[{index}]: unsupported handler type {kind!r} (supported: {supported})")
            skipped += 1
            continue
        declared_owner = _text(item.get("owner"))
        if declared_owner and declared_owner != OWNER_DEPLOYMENT:
            _skip(f"{event}[{index}]: declaration files may not register {declared_owner!r} hooks")
            skipped += 1
            continue
        name = _text(item.get("name")) or f"{event}#{index}"
        if kind == HANDLER_COMMAND:
            command = _text(item.get("command"))
            if not command:
                _skip(f"{event}[{index}]: missing 'command'")
                skipped += 1
                continue
            if len(command.encode("utf-8")) > MAX_COMMAND_BYTES:
                _skip(f"{event}[{index}]: command exceeds {MAX_COMMAND_BYTES} bytes")
                skipped += 1
                continue
            registered = manager.register(
                event,
                name,
                owner=OWNER_DEPLOYMENT,
                matcher=raw_matcher,
                handler=HANDLER_COMMAND,
                command=command,
            )
        elif kind == HANDLER_WEBHOOK:
            url = _text(item.get("url"))
            if not url:
                _skip(f"{event}[{index}]: missing 'url'")
                skipped += 1
                continue
            if len(url) > MAX_URL_CHARS:
                _skip(f"{event}[{index}]: url exceeds {MAX_URL_CHARS} chars")
                skipped += 1
                continue
            registered = manager.register(
                event,
                name,
                owner=OWNER_DEPLOYMENT,
                matcher=raw_matcher,
                handler=HANDLER_WEBHOOK,
                url=url,
            )
        else:
            code = _text(item.get("code"))
            if not code:
                _skip(f"{event}[{index}]: missing 'code'")
                skipped += 1
                continue
            if len(code.encode("utf-8")) > MAX_CODE_BYTES:
                _skip(f"{event}[{index}]: code exceeds {MAX_CODE_BYTES} bytes")
                skipped += 1
                continue
            registered = manager.register(
                event, name, code, owner=OWNER_DEPLOYMENT, matcher=raw_matcher
            )
        if registered:
            loaded += 1
        else:
            skipped += 1
    return loaded, skipped


def load_hooks_config(
    path: str | None = None, *, manager: HookManager | None = None
) -> LoadResult:
    target = settings.hooks_config_path if path is None else path
    if not target:
        return LoadResult()
    sink = hooks if manager is None else manager

    source = Path(target)
    try:
        raw = source.read_bytes()
    except OSError as exc:
        return _fail(f"cannot read {target}: {exc}")
    if len(raw) > MAX_FILE_BYTES:
        return _fail(f"{target} exceeds {MAX_FILE_BYTES} bytes")
    try:
        document = json.loads(raw.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError) as exc:
        return _fail(f"{target} is not valid UTF-8 JSON: {exc}")
    if not isinstance(document, dict):
        return _fail(f"{target}: top level must be an object")
    group = document.get("hooks")
    if not isinstance(group, dict):
        return _fail(f"{target}: missing 'hooks' object")

    loaded = 0
    skipped = 0
    for event_name, entries in group.items():
        if not isinstance(event_name, str) or event_name not in events.ALL_EVENTS:
            _skip(f"unknown event {event_name!r} (ignored, config stays valid)")
            skipped += 1
            continue
        if not isinstance(entries, list):
            _skip(f"{event_name}: value must be an array")
            skipped += 1
            continue
        for entry in entries:
            group_loaded, group_skipped = _register_group(
                sink, event_name, entry, budget=MAX_HOOKS_PER_LOAD - loaded
            )
            loaded += group_loaded
            skipped += group_skipped

    logger.info(
        "hooks config loaded from %s: %d registered, %d skipped", target, loaded, skipped
    )
    _audit("config_loaded", f"{target}: loaded={loaded} skipped={skipped}")
    return LoadResult(loaded=loaded, skipped=skipped)
