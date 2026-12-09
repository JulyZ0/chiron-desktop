from __future__ import annotations

import json
import time
from dataclasses import dataclass, field
from typing import Any


@dataclass
class AgentTask:

    id: str
    tenant_id: int
    user_id: str
    session_id: str
    content: str
    turn_id: str = ""
    system_prompt: str = ""
    history: list[dict[str, Any]] = field(default_factory=list)
    tools: list[dict[str, Any]] = field(default_factory=list)
    llm_config: dict[str, Any] = field(default_factory=dict)
    max_turns: int = 40
    subagent_depth: int = 0
    subagent_line: str = ""
    run_token: str = ""
    workbench_context: dict[str, Any] = field(default_factory=dict)
    memory_context: str = ""
    hook_contexts: list[str] = field(default_factory=list)
    report_context: str = ""
    knowledge_context: str = ""
    attachments: list[dict[str, Any]] = field(default_factory=list)

    @classmethod
    def parse(cls, data: dict[str, Any]) -> AgentTask:
        return cls(
            id=data.get("task_id", ""),
            tenant_id=data.get("tenant_id", ""),
            user_id=data.get("user_id", ""),
            session_id=data.get("session_id", ""),
            content=data.get("content", ""),
            turn_id=str(data.get("turn_id", "") or ""),
            system_prompt=data.get("system_prompt", ""),
            history=data.get("history", []),
            tools=data.get("tools", []),
            llm_config=data.get("llm_config", {}),
            max_turns=data.get("max_turns", 40),
            attachments=data.get("attachments") or [],
        )


@dataclass
class AgentEvent:

    type: str
    content: str = ""
    tool_call_id: str = ""
    tool_name: str = ""
    tool_arguments: str = ""
    options: list[str] = field(default_factory=list)
    input_tokens: int = 0
    output_tokens: int = 0
    cached_tokens: int = 0
    model: str = ""
    budget: dict[str, Any] = field(default_factory=dict)
    context: dict[str, Any] = field(default_factory=dict)
    cache: dict[str, Any] = field(default_factory=dict)
    verification: dict[str, Any] = field(default_factory=dict)
    error: str = ""
    timestamp: float = field(default_factory=time.time)
    trace_id: str = ""
    span_name: str = ""
    duration_ms: int = 0
    revision: int = 0


@dataclass
class ApprovalTicket:

    tool_call_id: str
    tool_name: str
    args_hash: str
    turn_id: str

    def to_json(self) -> str:
        return json.dumps(
            {
                "tool_call_id": self.tool_call_id,
                "tool_name": self.tool_name,
                "args_hash": self.args_hash,
                "turn_id": self.turn_id,
            },
            ensure_ascii=False,
            sort_keys=True,
        )

    @classmethod
    def from_json(cls, raw: str) -> ApprovalTicket | None:
        try:
            data = json.loads(raw or "{}")
        except Exception:  # noqa: BLE001 - 票据损坏按"无票据"处理（fail-closed）
            return None
        if not isinstance(data, dict) or not data.get("tool_call_id"):
            return None
        return cls(
            tool_call_id=str(data.get("tool_call_id", "")),
            tool_name=str(data.get("tool_name", "")),
            args_hash=str(data.get("args_hash", "")),
            turn_id=str(data.get("turn_id", "")),
        )



DECISION_APPROVE = "approve"
DECISION_REJECT = "reject"
DECISION_EDIT = "edit"
VALID_DECISIONS: frozenset[str] = frozenset({DECISION_APPROVE, DECISION_REJECT, DECISION_EDIT})


@dataclass
class ApprovalDecision:

    decision: str
    arguments: dict[str, Any] | None = None
    reason: str = ""
    user_id: str = ""

    @property
    def approved(self) -> bool:
        return self.decision in (DECISION_APPROVE, DECISION_EDIT)

    def to_json(self) -> str:
        payload: dict[str, Any] = {"decision": self.decision}
        if self.arguments is not None:
            payload["arguments"] = self.arguments
        if self.reason:
            payload["reason"] = self.reason
        if self.user_id:
            payload["user_id"] = self.user_id
        return json.dumps(payload, ensure_ascii=False)

    @classmethod
    def from_raw(cls, raw: Any) -> ApprovalDecision | None:
        if raw is None:
            return None
        text = raw.decode() if isinstance(raw, (bytes, bytearray)) else str(raw)
        text = text.strip()
        if not text:
            return None
        if text[0] == "{":
            try:
                data = json.loads(text)
            except (json.JSONDecodeError, TypeError):
                return None
            if not isinstance(data, dict):
                return None
            decision = str(data.get("decision", "") or "")
            if decision not in VALID_DECISIONS:
                return None
            args = data.get("arguments")
            return cls(
                decision=decision,
                arguments=args if isinstance(args, dict) else None,
                reason=str(data.get("reason", "") or ""),
                user_id=str(data.get("user_id", "") or ""),
            )
        lowered = text.lower()
        if lowered in ("1", "true"):
            return cls(decision=DECISION_APPROVE)
        if lowered in ("0", "false"):
            return cls(decision=DECISION_REJECT)
        return None
