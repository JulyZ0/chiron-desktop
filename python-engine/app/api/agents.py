from __future__ import annotations

import logging
from typing import TYPE_CHECKING, Any

from fastapi import APIRouter
from pydantic import BaseModel

if TYPE_CHECKING:
    from app.agent.runtime import ApprovalDecision

logger = logging.getLogger(__name__)

router = APIRouter(tags=["agents"])


class AgentDispatchRequest(BaseModel):
    task: str
    agent_type: str = ""
    name: str = ""
    description: str = ""
    system_prompt: str = ""
    tools: list[dict[str, Any]] = []
    model: str = ""
    max_turns: int = 40
    max_tokens: int = 0
    temperature: float = 0.7
    tenant_id: int = 0
    user_id: str = ""
    session_id: str = ""
    kb_id: str = ""
    skills: list[str] = []


@router.post("/v1/agents/dispatch")
async def dispatch_agent(body: AgentDispatchRequest) -> dict[str, Any]:
    if body.system_prompt.strip():
        from app.main import touch_user

        touch_user(str(body.tenant_id))

        from app.agent.multi_agent import SubAgent
        from app.main import get_gateway

        try:
            gateway = await get_gateway()
        except RuntimeError:
            gateway = None
        if gateway is None:
            return {
                "success": False,
                "error": "LLM gateway not initialized",
                "output": "",
            }

        binding = await _workbench_binding(body, gateway)
        system_prompt = f"{body.system_prompt}\n\n{binding}" if binding else body.system_prompt

        agent = SubAgent(
            name=body.name or body.agent_type or "agent",
            description=body.description or "",
            system_prompt=system_prompt,
            tools=body.tools or None,
            gateway=gateway,
            model=body.model or "deepseek-chat",
            max_turns=body.max_turns or 40,
            max_tokens=body.max_tokens,
            temperature=body.temperature or 0.7,
        )
        from app.providers.session_context import (
            reset_llm_session_id,
            set_llm_session_id,
            stable_key,
        )

        _session_token = set_llm_session_id(
            str(body.session_id or f"agent-dispatch:{body.tenant_id}:{stable_key(body.task)}")
        )
        try:
            result = await agent.run(
                task=body.task,
                context={"session_id": body.session_id} if body.session_id else None,
                tenant_id=body.tenant_id,
            )
        finally:
            reset_llm_session_id(_session_token)
        return {
            "success": result.success,
            "output": result.output,
            "error": result.error,
            "tool_calls": result.tool_calls,
            "token_usage": result.token_usage,
            "duration": result.duration,
            "session_id": body.session_id,
        }

    return {
        "success": False,
        "error": (
            "agent dispatch needs a configured agent: system_prompt is empty. "
            "Supply the agent configuration (the gateway reads it from the agents table), "
            "or use the `subagent` tool for ad-hoc delegation."
        ),
        "output": "",
    }


async def _workbench_binding(body: AgentDispatchRequest, gateway: Any) -> str:
    sections: list[str] = []

    if body.skills:
        try:
            from app.skill.store import SkillStore

            store = SkillStore(tenant_id=body.tenant_id, user_id=body.user_id)
            wanted = {s.strip() for s in body.skills if isinstance(s, str) and s.strip()}
            lines = [
                f"- {skill.name}: {skill.description}" if skill.description else f"- {skill.name}"
                for skill in store.list()
                if skill.name in wanted
            ]
            if lines:
                sections.append("## 可用技能\n\n" + "\n".join(lines))
        except Exception as exc:  # pragma: no cover - 降级路径
            logger.warning("agent binding: skill lookup failed: %s", exc)

    if body.kb_id:
        try:
            from app.db import get_pool
            from app.knowledge.service import answer_question

            pool = get_pool()
            kb_row = await pool.fetchrow(
                "SELECT id, tenant_id, user_id, COALESCE(visibility, '') AS visibility "
                "FROM knowledge_bases WHERE id = $1",
                body.kb_id,
            )
            if kb_row is not None:
                from app.kb_access import kb_access_allowed

                caller_tenant = int(body.tenant_id or 0)
                if not kb_access_allowed(kb_row, str(body.user_id or ""), caller_tenant):
                    logger.warning(
                        "agent binding: knowledge base not accessible (kb_id=%s caller=%s)",
                        body.kb_id,
                        body.user_id,
                    )
                else:
                    answer, _provider = await answer_question(
                        kb_id=body.kb_id,
                        user_id=str(kb_row["user_id"]),
                        question=body.task,
                        caller_user_id=str(body.user_id or ""),
                        caller_tenant_id=caller_tenant,
                    )
                text = (answer.answer or "").strip()
                if text:
                    if len(text) > 1500:
                        text = text[:1500] + "…"
                    section = "## 知识库参考\n\n" + text
                    refs = [
                        f"- {c.doc_name}"
                        + (f" 第 {c.page} 页" if isinstance(c.page, int) and c.page > 0 else "")
                        for c in (answer.citations or [])[:5]
                        if c.doc_name or c.page
                    ]
                    if refs:
                        section += "\n\n引用：\n" + "\n".join(refs)
                    sections.append(section)
        except Exception as exc:  # pragma: no cover - 降级路径
            logger.warning("agent binding: knowledge query failed: %s", exc)

    return "\n\n".join(sections)


class AgentApprovalRequest(BaseModel):

    tool_call_id: str
    approved: bool | None = None
    decision: str = ""
    arguments: str = ""
    reason: str = ""
    session_id: str = ""
    user_id: str = ""


def _parse_approval_decision(body: AgentApprovalRequest) -> ApprovalDecision | str:
    from app.agent.runtime import parse_approval_payload

    return parse_approval_payload(
        approved=body.approved,
        decision=body.decision,
        arguments=body.arguments,
        reason=body.reason,
    )


@router.post("/v1/agent/approval")
async def submit_agent_approval(body: AgentApprovalRequest) -> dict[str, Any]:
    from app.agent.runtime import submit_approval_global

    if not body.tool_call_id:
        return {"ok": False, "error": "tool_call_id is required"}

    decision = _parse_approval_decision(body)
    if isinstance(decision, str):
        return {"ok": False, "error": decision}

    ok = await submit_approval_global(body.tool_call_id, decision, body.user_id)
    return {
        "ok": ok,
        "tool_call_id": body.tool_call_id,
        "decision": decision.decision,
        "approved": decision.approved,
    }
