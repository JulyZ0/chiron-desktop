from __future__ import annotations

import re
from typing import Any

REDACTED_TEMPLATE = "[REDACTED:{kind}]"

PATTERNS: list[tuple[str, re.Pattern[str]]] = [
    ("anthropic_key", re.compile(r"sk-ant-[A-Za-z0-9_\-]{16,}")),
    ("openai_key", re.compile(r"\bsk-[A-Za-z0-9_\-]{16,}")),
    ("github_token", re.compile(r"\bgh[pousr]_[A-Za-z0-9]{20,}")),
    ("aws_access_key", re.compile(r"\b(?:AKIA|ASIA)[0-9A-Z]{16}\b")),
    ("google_api_key", re.compile(r"\bAIza[0-9A-Za-z_\-]{30,}")),
    ("slack_token", re.compile(r"\bxox[abprs]-[A-Za-z0-9\-]{10,}")),
    ("bearer_token", re.compile(r"\bBearer\s+[A-Za-z0-9._\-]{20,}")),
    ("jwt", re.compile(r"\beyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}")),
    ("private_key_block", re.compile(
        r"-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----"
    )),
    ("json_secret_field", re.compile(
        r"(?i)\"(?:api[_-]?key|access[_-]?token|refresh[_-]?token|auth[_-]?token|client[_-]?secret"
        r"|secret|token|password|passwd|pwd)\"\s*:\s*\"[^\"]{8,}\""
    )),
    ("password_assignment", re.compile(
        r"(?i)\b(?:password|passwd|pwd)['\"]?\s*[:=]\s*[\"']?([^\s\"',]{8,})"
    )),
]


def redact_text(text: str | None) -> tuple[str, int]:
    if not text or not isinstance(text, str):
        return text or "", 0
    hits = 0
    out = text
    for kind, pattern in PATTERNS:
        out, replaced = pattern.subn(REDACTED_TEMPLATE.format(kind=kind), out)
        hits += replaced
    try:
        from app.mcp.credential_projection import redact as _redact_known
        from app.mcp.credential_projection import registered_secrets

        secrets = registered_secrets()
        if secrets:
            before = out
            out = _redact_known(out, secrets)
            if out != before:
                hits += 1
    except Exception:  # noqa: BLE001
        pass
    return out, hits


def redact_payload(value: Any) -> Any:
    if isinstance(value, str):
        return redact_text(value)
    if isinstance(value, dict):
        total = 0
        out: dict[Any, Any] = {}
        for k, v in value.items():
            out[k], n = redact_payload(v)
            total += n
        return out, total
    if isinstance(value, list):
        total = 0
        out_list: list[Any] = []
        for item in value:
            redacted, n = redact_payload(item)
            out_list.append(redacted)
            total += n
        return out_list, total
    return value, 0
