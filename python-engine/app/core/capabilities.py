from __future__ import annotations

import logging
from collections.abc import Callable
from dataclasses import dataclass, field
from enum import StrEnum
from typing import Any

logger = logging.getLogger(__name__)


class WorkstationType(StrEnum):

    DIALOGUE = "dialogue"
    AGENT = "agent"
    SKILL = "skill"
    KNOWLEDGE = "knowledge"
    PLUGIN = "plugin"


class CapabilityType(StrEnum):

    TOOL = "tool"
    SERVICE = "service"
    TEMPLATE = "template"
    COMPOSITE = "composite"


@dataclass
class CapabilityParam:

    name: str
    type: str
    description: str
    required: bool = True
    default: Any = None


@dataclass
class CapabilityResult:

    fields: list[str]
    format: str = "json"


@dataclass
class Capability:

    capability_id: str
    name: str
    description: str
    workstation_type: WorkstationType
    capability_type: CapabilityType

    input_schema: list[CapabilityParam] = field(default_factory=list)
    output_schema: CapabilityResult | None = None

    version: str = "1.0.0"
    tags: list[str] = field(default_factory=list)
    author: str = ""
    status: str = "active"

    tenant_id: int = 0

    avg_latency_ms: int = 0

    _executor: Callable[..., Any] | None = field(default=None, repr=False)

    sub_capabilities: list[str] = field(default_factory=list)

    call_count: int = 0
    total_duration_ms: int = 0
    successful_calls: int = 0
    failed_calls: int = 0

    @property
    def avg_duration_ms(self) -> int:
        if self.call_count == 0:
            return self.avg_latency_ms
        return self.total_duration_ms // max(self.call_count, 1)

    @property
    def success_rate(self) -> float:
        if self.call_count == 0:
            return 1.0
        return self.successful_calls / max(self.call_count, 1)

    def record_call(self, duration_ms: int, success: bool = True) -> None:
        self.call_count += 1
        self.total_duration_ms += duration_ms
        if success:
            self.successful_calls += 1
        else:
            self.failed_calls += 1
        self.avg_latency_ms = self.total_duration_ms // max(self.call_count, 1)


class CapabilitiesRegistry:

    def __init__(self) -> None:
        self._capabilities: dict[str, Capability] = {}
        self._index_by_tags: dict[str, list[str]] = {}
        self._index_by_description: list[tuple[str, str]] = (
            []
        )

    async def register(self, capability: Capability) -> None:
        full_id = (
            f"{capability.tenant_id}:{capability.capability_id}"
            if capability.tenant_id
            else capability.capability_id
        )

        if full_id in self._capabilities:
            existing = self._capabilities[full_id]
            if existing.version != capability.version:
                logger.warning(
                    "Capability version conflict: %s v%s vs v%s",
                    full_id,
                    existing.version,
                    capability.version,
                )
            capability._executor = existing._executor
            self._capabilities[full_id] = capability
            logger.info("Capability updated: %s v%s", full_id, capability.version)
        else:
            self._capabilities[full_id] = capability
            logger.info(
                "Capability registered: %s v%s (%s)",
                full_id,
                capability.version,
                capability.workstation_type.value,
            )

        for tag in capability.tags:
            self._index_by_tags.setdefault(tag, []).append(full_id)

        desc_words = self._tokenize(
            capability.description + " " + " ".join(capability.tags)
        )
        for word in desc_words:
            self._index_by_description.append((word, full_id))

    async def unregister(self, capability_id: str, tenant_id: int = 0) -> bool:
        full_id = f"{tenant_id}:{capability_id}" if tenant_id else capability_id
        if full_id in self._capabilities:
            del self._capabilities[full_id]
            logger.info("Capability unregistered: %s", full_id)
            return True
        return False

    async def get_by_id(
        self, capability_id: str, tenant_id: int = 0
    ) -> Capability | None:
        if tenant_id:
            full_id = f"{tenant_id}:{capability_id}"
            if full_id in self._capabilities:
                return self._capabilities[full_id]
        return self._capabilities.get(capability_id)

    async def list_by_workstation(
        self,
        workstation_type: WorkstationType,
        tenant_id: int = 0,
        status: str | None = None,
    ) -> list[Capability]:
        results = []
        for cap in self._capabilities.values():
            if cap.workstation_type != workstation_type:
                continue
            if tenant_id and cap.tenant_id not in (0, tenant_id):
                continue
            if status and cap.status != status:
                continue
            results.append(cap)
        return results

    async def search(
        self,
        query: str,
        tenant_id: int = 0,
        workstation_type: WorkstationType | None = None,
        capability_type: CapabilityType | None = None,
        limit: int = 10,
    ) -> list[Capability]:
        query_words = self._tokenize(query)
        scores: dict[str, float] = {}

        for cap_id, cap in self._capabilities.items():
            if tenant_id and cap.tenant_id not in (0, tenant_id):
                continue

            if workstation_type and cap.workstation_type != workstation_type:
                continue

            if capability_type and cap.capability_type != capability_type:
                continue

            score = 0

            if query.lower() in cap.capability_id.lower():
                score += 10

            for tag in cap.tags:
                if tag in query_words:
                    score += 5

            for word in query_words:
                if word in cap.description.lower():
                    score += 3

            for word in query_words:
                if word in cap.name.lower():
                    score += 7

            if score > 0:
                scores[cap_id] = score

        sorted_ids = sorted(scores.keys(), key=lambda x: scores[x], reverse=True)[
            :limit
        ]
        return [
            self._capabilities[cid] for cid in sorted_ids if cid in self._capabilities
        ]

    async def find_best_match(
        self,
        intent: str,
        tenant_id: int,
        available_workstations: list[WorkstationType] | None = None,
    ) -> Capability | None:
        caps = await self.search(
            query=intent,
            tenant_id=tenant_id,
            workstation_type=None,
            limit=5,
        )

        if not caps:
            return None

        best = caps[0]

        if available_workstations:
            for cap in caps:
                if cap.workstation_type in available_workstations:
                    return cap

        return best

    async def resolve_dependencies(
        self, capability_id: str, tenant_id: int = 0
    ) -> list[Capability]:
        cap = await self.get_by_id(capability_id, tenant_id)
        if not cap or cap.capability_type != CapabilityType.COMPOSITE:
            return [cap] if cap else []

        resolved = []
        queue = list(cap.sub_capabilities)
        visited = set()

        while queue:
            sub_id = queue.pop(0)
            if sub_id in visited:
                continue
            visited.add(sub_id)

            sub_cap = await self.get_by_id(sub_id, tenant_id)
            if sub_cap:
                resolved.append(sub_cap)
                if sub_cap.sub_capabilities:
                    queue.extend(sub_cap.sub_capabilities)

        return resolved

    def _tokenize(self, text: str) -> list[str]:
        import re

        words = re.findall(r"[a-zA-Z0-9]+|[\u4e00-\u9fff]+", text.lower())
        return [w for w in words if len(w) > 1]


_global_registry: CapabilitiesRegistry | None = None


def get_registry() -> CapabilitiesRegistry:
    global _global_registry
    if _global_registry is None:
        _global_registry = CapabilitiesRegistry()
    return _global_registry




def _tool_executor(tool_name: str) -> Any:

    async def _execute(**params: Any) -> Any:
        from app.tools.context import get_user_id
        from app.tools.registry import registry

        return await registry.execute(tool_name, params, user_id=get_user_id() or "")

    return _execute


def _llm_executor(system_prompt: str) -> Any:

    async def _execute(task: str, **kwargs: Any) -> dict[str, Any]:
        from app.gateway.provider import ChatMessage
        from app.main import get_gateway

        gateway = await get_gateway()

        response_text = ""
        messages = [
            ChatMessage(role="system", content=system_prompt),
            ChatMessage(role="user", content=task),
        ]
        req_model = str(kwargs.get("model") or "")
        attr_model = req_model or "gpt-4o-mini"
        attr_provider = ""
        stream_error = ""
        tok_in = tok_out = tok_cached = 0
        async for chunk in gateway.chat_stream(
            messages=messages,
            model=kwargs.get("model", ""),
            provider_hint=str(kwargs.get("provider_hint", "")),
        ):
            if getattr(chunk, "content", ""):
                response_text += chunk.content
            tok_in += int(getattr(chunk, "input_tokens", 0) or 0)
            tok_out += int(getattr(chunk, "output_tokens", 0) or 0)
            tok_cached += int(getattr(chunk, "cached_tokens", 0) or 0)
            if getattr(chunk, "model", ""):
                attr_model = chunk.model
            if getattr(chunk, "provider", ""):
                attr_provider = chunk.provider
            if getattr(chunk, "finish_reason", "") == "error":
                stream_error = str(getattr(chunk, "message", "") or "") or stream_error
        if not response_text:
            detail = f": {stream_error}" if stream_error else ""
            raise RuntimeError(
                "LLM capability returned empty response "
                f"(model={attr_model or 'default'}, "
                f"provider={attr_provider or 'auto'}, task: {task[:80]}){detail}"
            )
        return {
            "result": response_text,
            "usage": {
                "model": attr_model,
                "provider": attr_provider,
                "input_tokens": tok_in,
                "output_tokens": tok_out,
                "cached_tokens": tok_cached,
            },
        }

    return _execute


async def preload_default_capabilities(
    registry: CapabilitiesRegistry | None = None,
) -> Any:
    reg = registry or get_registry()

    await reg.register(
        Capability(
            capability_id="skill:read_file",
            name="Read File Content",
            description="读取文件内容并返回文本 read file content",
            workstation_type=WorkstationType.SKILL,
            capability_type=CapabilityType.TOOL,
            input_schema=[
                CapabilityParam("path", "string", "文件路径", required=True),
            ],
            output_schema=CapabilityResult(fields=["output"]),
            tags=["file", "read", "io"],
            _executor=_tool_executor("read_file"),
        )
    )

    await reg.register(
        Capability(
            capability_id="skill:execute_python",
            name="Execute Python Code",
            description="在沙箱环境中执行 Python 代码并返回输出 execute python code sandbox",
            workstation_type=WorkstationType.SKILL,
            capability_type=CapabilityType.TOOL,
            input_schema=[
                CapabilityParam("code", "string", "Python 代码", required=True),
            ],
            output_schema=CapabilityResult(fields=["output", "error"]),
            tags=["python", "sandbox", "execution", "coding"],
            _executor=_tool_executor("execute_python"),
        )
    )

    await reg.register(
        Capability(
            capability_id="knowledge:kb_list",
            name="List Knowledge Bases",
            description="列出当前用户可见的知识库 list knowledge bases",
            workstation_type=WorkstationType.KNOWLEDGE,
            capability_type=CapabilityType.SERVICE,
            input_schema=[
                CapabilityParam(
                    "query", "string", "名称过滤", required=False, default=""
                ),
                CapabilityParam(
                    "limit", "number", "返回数量", required=False, default=20
                ),
            ],
            output_schema=CapabilityResult(fields=["count", "knowledge_bases"]),
            tags=["knowledge", "list", "kb"],
            _executor=_tool_executor("kb_list"),
        )
    )

    await reg.register(
        Capability(
            capability_id="knowledge:kb_search",
            name="Search Knowledge Base",
            description="在指定知识库中提问并返回答案与引用 search knowledge base pageindex documents",
            workstation_type=WorkstationType.KNOWLEDGE,
            capability_type=CapabilityType.SERVICE,
            input_schema=[
                CapabilityParam(
                    "kb_id", "string", "知识库 ID（可先用 kb_list 获取）", required=True
                ),
                CapabilityParam("query", "string", "查询关键词", required=True),
                CapabilityParam(
                    "top_k", "number", "返回结果数", required=False, default=5
                ),
            ],
            output_schema=CapabilityResult(fields=["answer", "citations", "count"]),
            tags=["knowledge", "search", "pageindex"],
            _executor=_tool_executor("kb_search"),
        )
    )

    await reg.register(
        Capability(
            capability_id="agent:general_chat",
            name="General Chat Assistant",
            description="通用 AI 助手对话，处理任意自然语言任务 general chat assistant llm",
            workstation_type=WorkstationType.AGENT,
            capability_type=CapabilityType.SERVICE,
            input_schema=[
                CapabilityParam("task", "string", "任务描述/用户输入", required=True),
            ],
            output_schema=CapabilityResult(fields=["result"]),
            tags=["agent", "chat", "llm", "assistant", "general"],
            _executor=_llm_executor(
                "你是一个多功能 AI 助手，请根据任务描述给出清晰、准确的回答。"
            ),
        )
    )

    await reg.register(
        Capability(
            capability_id="agent:analyzer",
            name="Content Analyzer",
            description="分析内容并提取关键信息 analyze content extract insights",
            workstation_type=WorkstationType.AGENT,
            capability_type=CapabilityType.SERVICE,
            input_schema=[
                CapabilityParam("task", "string", "待分析的内容与要求", required=True),
            ],
            output_schema=CapabilityResult(fields=["result"]),
            tags=["agent", "analyze", "analysis", "insights"],
            _executor=_llm_executor(
                "你是一个专业分析助手。请分析给定内容，输出结构化的关键发现、数据要点和结论。"
            ),
        )
    )

    await reg.register(
        Capability(
            capability_id="agent:requirement_parser",
            name="Requirement Parser",
            description="解析用户需求，拆解为可执行的步骤 parse requirements plan",
            workstation_type=WorkstationType.AGENT,
            capability_type=CapabilityType.SERVICE,
            input_schema=[
                CapabilityParam("task", "string", "需求描述", required=True),
            ],
            output_schema=CapabilityResult(fields=["result"]),
            tags=["agent", "requirements", "parse", "plan"],
            _executor=_llm_executor(
                "你是一个需求分析专家。请把用户需求拆解为清晰、可执行的实施步骤，并指出关键约束。"
            ),
        )
    )

    async def _list_tools(query: str = "") -> Any:
        from app.tools.context import get_user_id
        from app.tools.registry import registry as tool_registry

        user_id = get_user_id() or ""
        q = (query or "").lower()
        tools = []
        for name in tool_registry.list_names():
            tool = tool_registry.get(name)
            if tool is None:
                continue
            if tool.owners and user_id not in tool.owners:
                continue
            if q and q not in name.lower() and q not in tool.description.lower():
                continue
            tools.append({"name": tool.name, "description": tool.description})
        return {"count": len(tools), "tools": tools}

    await reg.register(
        Capability(
            capability_id="plugin:list_tools",
            name="Discover Available Tools",
            description="发现系统中所有可用工具（含 MCP 插件工具） discover tools plugins list",
            workstation_type=WorkstationType.PLUGIN,
            capability_type=CapabilityType.SERVICE,
            input_schema=[
                CapabilityParam(
                    "query", "string", "名称过滤", required=False, default=""
                ),
            ],
            output_schema=CapabilityResult(fields=["count", "tools"]),
            tags=["plugin", "tools", "discovery", "mcp"],
            _executor=_list_tools,
        )
    )


    logger.info(
        "Preloaded %d default capabilities across workstations: %s",
        len(reg._capabilities),
        sorted({c.workstation_type.value for c in reg._capabilities.values()}),
    )


"""
Go gateway_router.go 中的路由:

// 能力注册表 API (供前端查询可用车)
mux.Handle("GET /v1/capabilities", authMW(http.HandlerFunc(capabilityListHandler)))
mux.Handle("POST /v1/capabilities/search", authMW(http.HandlerFunc(capabilitySearchHandler)))
mux.Handle("GET /v1/capabilities/{id}", authMW(http.HandlerFunc(capabilityGetHandler)))

// 快捷执行 API (前端发送自然语言,系统自动匹配能力执行)
mux.Handle("POST /v1/quick-execute", authMW(http.HandlerFunc(quickExecuteHandler)))
"""
