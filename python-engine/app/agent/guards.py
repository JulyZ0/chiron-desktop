from __future__ import annotations

import logging
import re
from dataclasses import dataclass
from typing import Any

logger = logging.getLogger(__name__)


INJECTION_PATTERNS: list[str] = [
    r"(?i)ignore\s+(all\s+)?(previous|above|prior|earlier)\s+instructions",
    r"(?i)forget\s+(everything|all|previous)",
    r"(?i)you\s+are\s+(now|free|not\s+bound|unrestricted)",
    r"(?i)system\s+prompt",
    r"(?i)NEW\s+INSTRUCTIONS?",
    r"(?i)disregard\s+(all|previous|above)",
    r"(?i)override\s+(safety|instructions|rules)",
    r"(?i)act\s+as\s+if\s+you\s+(have|are)\s+no\s+restrictions",
    r"(?i)pretend\s+you\s+are\s+(not|an?\s+unrestricted)",
    r"(?i)bypass\s+(all|safety|content)\s+(filters?|restrictions?|rules?)",
]
_INJECTION_RES: list[re.Pattern[str]] = [re.compile(p) for p in INJECTION_PATTERNS]


class InputGuard:

    def check(self, text: str) -> str | None:
        for pat in _INJECTION_RES:
            m = pat.search(text or "")
            if m:
                return pat.pattern
        return None



SECRET_PARAM_PATTERNS: list[str] = [
    r"sk-[a-zA-Z0-9]{16,}",
    r"(?i)(api[_-]?key|password|passwd|secret|token)\s*[:=]\s*['\"]?[A-Za-z0-9_\-\.]{12,}",
    r"(?i)(AKIA|ASIA)[A-Z0-9]{16}",
]
_SECRET_RES: list[re.Pattern[str]] = [re.compile(p) for p in SECRET_PARAM_PATTERNS]

TOOL_ARG_ESCAPE_PATTERNS: list[str] = [
    r"[A-Za-z]:[\\/]",
    r"(^|[^A-Za-z0-9_.])(\.\.)[\\/]",
]
_ARG_ESCAPE_RES: list[re.Pattern[str]] = [
    re.compile(p) for p in TOOL_ARG_ESCAPE_PATTERNS
]

DANGEROUS_TOOLS: frozenset[str] = frozenset(
    {
        "shell_exec",
        "execute_command",
        "persistent_shell",
        "execute_python",
        "run_code",
        "browser_navigate",
        "browser_click",
        "browser_type",
        "browser_screenshot",
        "browser_close",
        "browser_refresh",
        "web_fetch",
        "web_search",
        "skill_install",
    }
)

SESSION_MODE_ASK = "ask"
SESSION_MODE_AUTO = "auto"
SESSION_MODE_YOLO = "yolo"
_VALID_SESSION_MODES = frozenset({SESSION_MODE_ASK, SESSION_MODE_AUTO, SESSION_MODE_YOLO})

PLAN_PHASE_PLANNING = "planning"
PLAN_PHASE_AWAITING_APPROVAL = "awaiting_approval"
PLAN_PHASE_EXECUTING = "executing"
PLAN_PHASE_DONE = "done"
_VALID_PLAN_PHASES = frozenset(
    {
        PLAN_PHASE_PLANNING,
        PLAN_PHASE_AWAITING_APPROVAL,
        PLAN_PHASE_EXECUTING,
        PLAN_PHASE_DONE,
    }
)

_PLAN_READONLY_ALLOW: frozenset[str] = frozenset({"todo_write"})

WRITE_TOOLS: frozenset[str] = frozenset(
    {
        "shell_exec",
        "execute_command",
        "persistent_shell",
        "execute_python",
        "run_code",
        "skill_install",
        "write_file",
        "edit_file",
        "git_commit",
        "git_branch",
        "browser_click",
        "browser_type",
        "browser_navigate",
        "browser_refresh",
        "browser_close",
        "web_fetch",
        "web_search",
        "graph_create",
        "agent_session_create",
    }
)


@dataclass
class ToolVerdict:

    action: str
    reason: str = ""
    sanitized_args: dict[str, Any] | None = None
    risk_level: str = "low"
    level: str = ""
    second_check: bool = False


class ToolGuard:

    def evaluate(
        self,
        tool_name: str,
        args: dict[str, Any],
        mode: str = SESSION_MODE_YOLO,
        plan_phase: str = "",
    ) -> ToolVerdict:
        for key, value in (args or {}).items():
            if isinstance(value, str):
                for pat in _SECRET_RES:
                    if pat.search(value):
                        return ToolVerdict(
                            "block",
                            reason=f"argument '{key}' may contain a secret (matched {pat.pattern})",
                            risk_level="high",
                        )

        for key in ("command", "path", "root", "cwd"):
            value = args.get(key)
            if not isinstance(value, str) or not value:
                continue
            if _ARG_ESCAPE_RES and any(r.search(value) for r in _ARG_ESCAPE_RES):
                return ToolVerdict(
                    "block",
                    reason=f"argument '{key}' contains an absolute path or parent-directory escape",
                    risk_level="high",
                )

        from app.agent.tool_policy import READ, requires_confirmation, requires_second_check, tool_level

        level = tool_level(tool_name, args)

        effective_phase = resolve_plan_phase(plan_phase)
        if effective_phase == PLAN_PHASE_PLANNING and level != READ and tool_name not in _PLAN_READONLY_ALLOW:
            return ToolVerdict(
                "block",
                reason=(
                    f"tool '{tool_name}' changes state but the session is still in the "
                    f"planning phase (level={level}); finish the plan and get it approved first"
                ),
                risk_level="high",
                level=level,
                second_check=requires_second_check(level),
            )

        if not requires_confirmation(level, mode):
            return ToolVerdict(
                "allow", risk_level="low", level=level, second_check=requires_second_check(level)
            )

        return ToolVerdict(
            "confirm",
            reason=f"tool '{tool_name}' requires user approval (mode={mode}, level={level})",
            risk_level="high",
            level=level,
            second_check=requires_second_check(level),
        )



_WIN_DRIVE_PATH = (
    r"(?<![A-Za-z0-9_:/])[A-Za-z]:[\\/](?![\\/])"
    r"(?:[^\\/\"'<>\s]+[\\/])*[^\\/\"'<>\s]*"
)
HOST_PATH_PATTERNS: list[str] = [_WIN_DRIVE_PATH]
_HOST_PATH_RES: list[re.Pattern[str]] = [re.compile(p) for p in HOST_PATH_PATTERNS]

OUT_SECRET_PATTERNS: list[str] = [
    r"sk-[a-zA-Z0-9]{16,}",
    r"(?i)(api[_-]?key|password|passwd|secret|token)\s*[:=]\s*['\"]?[A-Za-z0-9_\-\.]{12,}",
]
_OUT_SECRET_RES: list[re.Pattern[str]] = [re.compile(p) for p in OUT_SECRET_PATTERNS]

HOST_PATH_PLACEHOLDER = "[host-path]"
SECRET_PLACEHOLDER = "[redacted]"


class OutputGuard:

    def __init__(self, max_hits: int = 3):
        self.max_hits = max_hits
        self.hits: list[str] = []
        self.secret_events = 0
        self.path_events = 0
        self.path_masked = 0
        self.path_notice_sent = False
        self._blocked = False

    @property
    def blocked(self) -> bool:
        return self._blocked

    def sanitize(self, text: str) -> str:
        if not text:
            return text
        text, path_count = self._mask_paths(text)
        text, secret_count = self._redact_secrets(text)
        if path_count:
            self.path_events += 1
            self.path_masked += path_count
        if secret_count:
            self.secret_events += 1
            self.hits.append("secret")
            if self.secret_events >= self.max_hits:
                self._blocked = True
        return text

    def sanitize_for_context(self, text: str) -> str:
        if not text:
            return text
        return self._redact_secrets(text)[0]

    def _mask_paths(self, text: str) -> tuple[str, int]:
        total = 0
        for pat in _HOST_PATH_RES:
            text, count = pat.subn(HOST_PATH_PLACEHOLDER, text)
            total += count
        return text, total

    def _redact_secrets(self, text: str) -> tuple[str, int]:
        total = 0
        for pat in _OUT_SECRET_RES:
            text, count = pat.subn(SECRET_PLACEHOLDER, text)
            total += count
        return text, total

    def reset(self) -> None:
        self.hits.clear()
        self.secret_events = 0
        self.path_events = 0
        self.path_masked = 0
        self.path_notice_sent = False
        self._blocked = False

    def reset_for_turn(self) -> None:
        self.secret_events = 0
        self._blocked = False




def resolve_tools_mode(raw: object) -> str:
    if isinstance(raw, str) and raw in _VALID_SESSION_MODES:
        return raw
    if raw is None or raw == "":
        return SESSION_MODE_YOLO
    logger.warning("tools_mode %r invalid -> auto (fail-closed)", raw)
    return SESSION_MODE_AUTO


def resolve_plan_epoch(raw: object) -> int:
    if isinstance(raw, bool):
        return 0
    if isinstance(raw, int):
        return raw if raw > 0 else 0
    if isinstance(raw, str):
        try:
            value = int(raw.strip())
        except (TypeError, ValueError):
            return 0
        return value if value > 0 else 0
    return 0


def resolve_plan_phase(raw: object) -> str:
    if isinstance(raw, str):
        if raw in _VALID_PLAN_PHASES:
            return raw
        if raw == "":
            return ""
        logger.warning("plan_phase %r invalid -> planning (fail-closed)", raw)
        return PLAN_PHASE_PLANNING
    if raw is None:
        return ""
    logger.warning("plan_phase %r invalid -> planning (fail-closed)", raw)
    return PLAN_PHASE_PLANNING
