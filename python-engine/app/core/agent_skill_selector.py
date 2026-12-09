from __future__ import annotations

import logging
import time
from dataclasses import dataclass, field
from enum import StrEnum
from typing import Any

from app.core.capabilities import Capability, WorkstationType, get_registry

logger = logging.getLogger(__name__)


class AgentRole(StrEnum):

    RESEARCHER = "researcher"
    CODER = "coder"
    REVIEWER = "reviewer"
    PLANNER = "planner"
    ORCHESTRATOR = "orchestrator"
    ANALYST = "analyst"
    TECHNICIAN = "technician"
    DOCUMENTER = "documenter"


@dataclass
class RoleProfile:

    role_id: str
    name: str
    description: str

    allowed_workstations: list[WorkstationType] = field(default_factory=list)
    preferred_capabilities: list[str] = field(default_factory=list)
    forbidden_capabilities: list[str] = field(default_factory=list)

    can_collaborate_with: list[AgentRole] = field(default_factory=list)
    leader_roles: list[AgentRole] = field(default_factory=list)
    follower_roles: list[AgentRole] = field(default_factory=list)

    version: str = "1.0.0"
    tags: list[str] = field(default_factory=list)


@dataclass
class AgentContext:

    agent_id: str
    role: AgentRole
    tenant_id: int
    task_description: str

    memory: dict[str, Any] = field(default_factory=dict)
    shared_data: dict[str, Any] = field(default_factory=dict)

    execution_log: list[dict[str, Any]] = field(default_factory=list)

    current_task: str | None = None
    status: str = "pending"

    created_at: float = field(default_factory=time.time)
    updated_at: float = 0


class RoleSkillMatcher:

    def __init__(self) -> None:
        self.registry = get_registry()
        self._roles: dict[str, RoleProfile] = {}
        self._index_by_tags: dict[str, list[str]] = {}

    async def register_role(self, profile: RoleProfile) -> None:
        self._roles[profile.role_id] = profile

        for tag in profile.tags:
            self._index_by_tags.setdefault(tag, []).append(profile.role_id)

        logger.info(f"Registered role profile: {profile.role_id} ({profile.name})")

    async def get_role_profile(self, role: AgentRole) -> RoleProfile | None:
        return self._roles.get(role.value)

    async def match_skills(
        self,
        role: AgentRole,
        task_description: str,
        tenant_id: int,
        top_k: int = 5,
    ) -> list[Capability]:
        profile = await self.get_role_profile(role)
        if not profile:
            logger.warning(f"Role profile not found: {role}")
            return []

        matched_caps = []

        for cap_id in profile.preferred_capabilities:
            cap = await self.registry.get_by_id(cap_id, tenant_id)
            if cap:
                matched_caps.append(cap)

        query = task_description

        caps = await self.registry.search(
            query=query,
            workstation_type=(
                profile.allowed_workstations[0]
                if profile.allowed_workstations
                else None
            ),
            limit=top_k * 2,
        )

        existing_ids = {c.capability_id for c in matched_caps}
        for cap in caps:
            if cap.capability_id not in existing_ids:
                if cap.capability_id not in profile.forbidden_capabilities:
                    matched_caps.append(cap)

        matched_caps.sort(key=lambda c: c.call_count, reverse=True)

        return matched_caps[:top_k]

    async def recommend_skills_for_task(
        self,
        task_description: str,
        tenant_id: int,
        available_roles: list[AgentRole] | None = None,
        top_k: int = 10,
    ) -> dict[str, Any]:
        if not available_roles:
            available_roles = await self._infer_roles(task_description)

        result: dict[str, Any] = {
            "recommended_roles": available_roles,
            "role_skill_mapping": {},
            "coordination_plan": {},
        }

        for role in available_roles:
            skills = await self.match_skills(role, task_description, tenant_id, top_k=3)
            result["role_skill_mapping"][role.value] = [
                {
                    "capability_id": cap.capability_id,
                    "name": cap.name,
                    "usage_count": cap.call_count,
                }
                for cap in skills
            ]

        result["coordination_plan"] = await self._generate_coordination_plan(
            available_roles, result["role_skill_mapping"]
        )

        return result

    async def _infer_roles(self, task_description: str) -> list[AgentRole]:
        text = task_description.lower()
        roles = []

        if any(keyword in text for keyword in ["分析", "analyze", "报告", "report"]):
            roles.append(AgentRole.ANALYST)

        if any(keyword in text for keyword in ["代码", "code", "写", "implement"]):
            roles.append(AgentRole.CODER)
            roles.append(AgentRole.REVIEWER)

        if any(keyword in text for keyword in ["研究", "research", "搜索", "search"]):
            roles.append(AgentRole.RESEARCHER)

        if any(keyword in text for keyword in ["计划", "plan", "规划", "拆解"]):
            roles.append(AgentRole.PLANNER)

        if any(keyword in text for keyword in ["生成", "generate", "创建", "create"]):
            roles.append(AgentRole.DOCUMENTER)

        if not roles:
            roles.append(AgentRole.ORCHESTRATOR)

        return roles

    async def _generate_coordination_plan(
        self,
        roles: list[AgentRole],
        skill_mapping: dict[str, list[Any]],
    ) -> dict[str, Any]:
        plan: dict[str, Any] = {
            "execution_order": [],
            "dependencies": {},
        }

        for idx, role in enumerate(roles):
            role_key = role.value
            plan["execution_order"].append(role_key)

            if idx > 0:
                plan["dependencies"][role_key] = [roles[idx - 1].value]
            else:
                plan["dependencies"][role_key] = []

        return plan

    async def preload_default_roles(self) -> None:

        await self.register_role(
            RoleProfile(
                role_id=AgentRole.RESEARCHER.value,
                name="研究员",
                description="负责信息收集、研究、资料整理",
                allowed_workstations=[WorkstationType.KNOWLEDGE, WorkstationType.SKILL],
                preferred_capabilities=[
                    "knowledge:kb_search",
                    "skill:read_file",
                    "skill:grep_files",
                ],
                tags=["研究", "信息收集", "搜索"],
                can_collaborate_with=[
                    AgentRole.PLANNER,
                    AgentRole.ANALYST,
                    AgentRole.CODER,
                ],
                leader_roles=[AgentRole.PLANNER],
            )
        )

        await self.register_role(
            RoleProfile(
                role_id=AgentRole.CODER.value,
                name="编码者",
                description="负责代码生成、脚本编写、功能实现",
                allowed_workstations=[WorkstationType.SKILL],
                preferred_capabilities=["skill:execute_python", "skill:write_file"],
                forbidden_capabilities=["knowledge:kb_search"],
                tags=["编码", "开发", "Python"],
                can_collaborate_with=[
                    AgentRole.REVIEWER,
                    AgentRole.TECHNICIAN,
                ],
                leader_roles=[AgentRole.REVIEWER],
                follower_roles=[AgentRole.TECHNICIAN],
            )
        )

        await self.register_role(
            RoleProfile(
                role_id=AgentRole.REVIEWER.value,
                name="审查者",
                description="负责代码审查、测试验证、质量保证",
                allowed_workstations=[WorkstationType.SKILL],
                preferred_capabilities=["skill:execute_python", "skill:test_runner"],
                tags=["审查", "测试", "质量"],
                can_collaborate_with=[
                    AgentRole.CODER,
                    AgentRole.ANALYST,
                ],
                leader_roles=[AgentRole.CODER],
            )
        )

        await self.register_role(
            RoleProfile(
                role_id=AgentRole.PLANNER.value,
                name="规划师",
                description="负责任务规划、拆解、编排",
                allowed_workstations=[WorkstationType.AGENT],
                preferred_capabilities=["agent:orchestrator"],
                tags=["规划", "编排", "拆解"],
                can_collaborate_with=[
                    AgentRole.RESEARCHER,
                    AgentRole.ANALYST,
                    AgentRole.ORCHESTRATOR,
                ],
                leader_roles=[
                    AgentRole.RESEARCHER,
                    AgentRole.CODER,
                    AgentRole.REVIEWER,
                ],
                follower_roles=[
                    AgentRole.RESEARCHER,
                    AgentRole.CODER,
                    AgentRole.REVIEWER,
                ],
            )
        )

        await self.register_role(
            RoleProfile(
                role_id=AgentRole.ORCHESTRATOR.value,
                name="编排者",
                description="负责整体协调、决策、冲突解决",
                allowed_workstations=[
                    WorkstationType.DIALOGUE,
                    WorkstationType.AGENT,
                ],
                preferred_capabilities=[],
                tags=["协调", "编排", "管理"],
                can_collaborate_with=[
                    AgentRole.PLANNER,
                    AgentRole.ANALYST,
                ],
                leader_roles=[
                    AgentRole.PLANNER,
                    AgentRole.RESEARCHER,
                    AgentRole.CODER,
                    AgentRole.REVIEWER,
                ],
            )
        )

        await self.register_role(
            RoleProfile(
                role_id=AgentRole.ANALYST.value,
                name="分析师",
                description="负责数据分析、可视化、报告生成",
                allowed_workstations=[WorkstationType.SKILL, WorkstationType.KNOWLEDGE],
                preferred_capabilities=["skill:execute_python", "knowledge:kb_search"],
                tags=["分析", "数据", "可视化"],
                can_collaborate_with=[
                    AgentRole.RESEARCHER,
                    AgentRole.DOCUMENTER,
                ],
                leader_roles=[AgentRole.RESEARCHER],
            )
        )

        await self.register_role(
            RoleProfile(
                role_id=AgentRole.TECHNICIAN.value,
                name="技术员",
                description="负责文件操作、Shell 命令、环境配置",
                allowed_workstations=[WorkstationType.SKILL],
                preferred_capabilities=[
                    "skill:read_file",
                    "skill:write_file",
                    "skill:shell_exec",
                ],
                tags=["技术", "执行", "文件操作"],
                can_collaborate_with=[
                    AgentRole.CODER,
                    AgentRole.REVIEWER,
                ],
                follower_roles=[AgentRole.CODER],
            )
        )

        await self.register_role(
            RoleProfile(
                role_id=AgentRole.DOCUMENTER.value,
                name="文档编写者",
                description="负责技术文档、用户手册、API 文档编写",
                allowed_workstations=[WorkstationType.SKILL, WorkstationType.KNOWLEDGE],
                preferred_capabilities=["skill:write_file", "knowledge:index_document"],
                tags=["文档", "写作", "技术写作"],
                can_collaborate_with=[
                    AgentRole.ANALYST,
                    AgentRole.RESEARCHER,
                ],
            )
        )

        logger.info(f"Preloaded {len(self._roles)} default role profiles")


_global_matcher: RoleSkillMatcher | None = None


def get_matcher() -> RoleSkillMatcher:
    global _global_matcher

    if _global_matcher is None:
        _global_matcher = RoleSkillMatcher()

    return _global_matcher


async def init_matcher() -> RoleSkillMatcher:
    matcher = get_matcher()
    await matcher.preload_default_roles()
    return matcher


async def auto_select_skills(
    task_description: str,
    tenant_id: int,
) -> dict[str, Any]:
    matcher = get_matcher()
    return await matcher.recommend_skills_for_task(
        task_description=task_description,
        tenant_id=tenant_id,
    )
