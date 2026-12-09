from __future__ import annotations

import asyncio
import json
import logging
import time
import uuid
from dataclasses import dataclass, field
from typing import Any, cast

from app.gateway.provider import ChatMessage, ToolCall
from app.gateway.router import GatewayRouter
from app.tools.registry import ToolRegistry, registry

logger = logging.getLogger(__name__)




@dataclass
class SubAgentResult:

    success: bool
    output: str
    tool_calls: list[dict[str, Any]] = field(default_factory=list)
    token_usage: dict[str, Any] = field(default_factory=dict)
    duration: float = 0.0
    error: str = ""




class SubAgent:

    def __init__(
        self,
        name: str,
        description: str,
        system_prompt: str,
        tools: list[dict[str, Any]] | None = None,
        gateway: GatewayRouter | None = None,
        model: str = "claude-sonnet-4-20250514",
        max_turns: int = 40,
        max_tokens: int = 0,
        temperature: float = 0.7,
        tool_executor: Any = None,
    ):
        self.name = name
        self.description = description
        self.system_prompt = system_prompt
        self.tools = tools or []
        self._gateway = gateway
        self.model = model
        self.max_turns = max_turns
        self.max_tokens = max_tokens
        self.temperature = temperature
        self._openai_tools: list[dict[str, Any]] | None = None
        self._tool_executor = tool_executor

    async def run(
        self,
        task: str | list[dict[str, Any]],
        context: dict[str, Any] | None = None,
        tenant_id: int = 0,
    ) -> SubAgentResult:
        if not self._gateway:
            return SubAgentResult(
                success=False,
                output="",
                error="No gateway configured for this sub-agent",
            )

        start_time = time.monotonic()
        all_tool_calls: list[dict[str, Any]] = []
        total_input_tokens = 0
        total_output_tokens = 0
        final_output = ""

        system_prompt = self.system_prompt
        if context:
            context_text = "\n".join(f"- {k}: {v}" for k, v in context.items())
            system_prompt = f"{system_prompt}\n\n## Context\n{context_text}"

        openai_tools = self._openai_tools
        if openai_tools is None and self.tools:
            openai_tools = [
                {
                    "type": "function",
                    "function": {
                        "name": t.get("name", ""),
                        "description": t.get("description", ""),
                        "parameters": t.get("parameters", {}),
                    },
                }
                for t in self.tools
            ]
            self._openai_tools = openai_tools

        messages: list[ChatMessage] = []
        if system_prompt:
            messages.append(ChatMessage(role="system", content=system_prompt))
        messages.append(ChatMessage(role="user", content=task))

        try:
            for _turn in range(self.max_turns):
                response_content = ""
                tool_calls: list[dict[str, Any]] = []

                async for chunk in self._gateway.chat_stream(
                    messages=messages,
                    model=self.model,
                    tenant_id=tenant_id,
                    max_tokens=self.max_tokens,
                    temperature=self.temperature,
                    tools=openai_tools,
                ):
                    if chunk.content:
                        response_content += chunk.content

                    if chunk.tool_calls:
                        for tc in chunk.tool_calls:
                            tool_calls.append(
                                {
                                    "id": tc.id,
                                    "name": tc.name,
                                    "arguments": tc.arguments,
                                }
                            )

                    if chunk.input_tokens:
                        total_input_tokens += chunk.input_tokens
                    if chunk.output_tokens:
                        total_output_tokens += chunk.output_tokens

                    if chunk.finish_reason in ("stop", "length"):
                        break
                    if chunk.finish_reason == "error":
                        return SubAgentResult(
                            success=False,
                            output=response_content,
                            tool_calls=all_tool_calls,
                            token_usage={
                                "input_tokens": total_input_tokens,
                                "output_tokens": total_output_tokens,
                            },
                            duration=time.monotonic() - start_time,
                            error="LLM returned error",
                        )

                all_tool_calls.extend(tool_calls)

                if tool_calls:
                    assistant_msg = ChatMessage(
                        role="assistant",
                        content=response_content or "",
                        tool_calls=[
                            ToolCall(
                                id=tc["id"], name=tc["name"], arguments=tc["arguments"]
                            )
                            for tc in tool_calls
                        ],
                    )
                    messages.append(assistant_msg)

                    from app.tools.context import set_tool_context

                    _ctx_user = (
                        context.get("user_id") if isinstance(context, dict) else ""
                    )
                    set_tool_context(
                        session_id=(
                            context.get("session_id")
                            if isinstance(context, dict)
                            else ""
                        ),
                        user_id=_ctx_user or tenant_id or "anonymous",
                        tenant_id=tenant_id or "default",
                    )
                    for call in tool_calls:
                        tool_result = await self._execute_tool(call)
                        messages.append(
                            ChatMessage(
                                role="tool",
                                content=json.dumps(
                                    tool_result, ensure_ascii=False, default=str
                                ),
                                tool_call_id=call["id"],
                            )
                        )
                    continue

                final_output = response_content
                break

            duration = time.monotonic() - start_time
            return SubAgentResult(
                success=True,
                output=final_output,
                tool_calls=all_tool_calls,
                token_usage={
                    "input_tokens": total_input_tokens,
                    "output_tokens": total_output_tokens,
                },
                duration=duration,
            )

        except Exception as e:
            logger.error("SubAgent '%s' execution error: %s", self.name, e)
            return SubAgentResult(
                success=False,
                output=final_output,
                tool_calls=all_tool_calls,
                token_usage={
                    "input_tokens": total_input_tokens,
                    "output_tokens": total_output_tokens,
                },
                duration=time.monotonic() - start_time,
                error=str(e),
            )

    async def _execute_tool(self, tc: dict[str, Any]) -> dict[str, Any]:
        name = tc.get("name", "")
        raw_args = tc.get("arguments", "{}")
        try:
            args = (
                json.loads(raw_args) if isinstance(raw_args, str) else (raw_args or {})
            )
        except (json.JSONDecodeError, TypeError):
            args = {"input": str(raw_args)}
        if not isinstance(args, dict):
            args = {"input": args}
        if self._tool_executor is not None:
            return cast(dict[str, Any], await self._tool_executor({"name": name, "arguments": args}))
        result = await registry.execute(name, args)
        return {"tool": name, **result}




class AgentDispatcher:

    def __init__(
        self,
        gateway: GatewayRouter | None = None,
        tool_registry: ToolRegistry | None = None,
        runtime: Any = None,
    ):
        self._gateway = gateway
        self._tool_registry = tool_registry
        self._runtime = runtime
        self._agents: dict[str, SubAgent] = {}
        self._active: dict[str, asyncio.Task[Any]] = {}
        self._results: dict[str, SubAgentResult] = {}


    def register_agent(
        self,
        name: str,
        description: str,
        system_prompt: str,
        tools: list[dict[str, Any]] | None = None,
        model: str = "claude-sonnet-4-20250514",
        max_turns: int = 5,
    ) -> SubAgent:
        tool_executor = None
        if self._runtime is not None:
            from app.agent.subagent_execution import make_guarded_subagent_executor

            tool_executor = make_guarded_subagent_executor(self._runtime)
        agent = SubAgent(
            name=name,
            description=description,
            system_prompt=system_prompt,
            tools=tools,
            gateway=self._gateway,
            model=model,
            max_turns=max_turns,
            tool_executor=tool_executor,
        )
        self._agents[name] = agent
        logger.info("Registered sub-agent: %s", name)
        return agent


    async def dispatch(
        self,
        name: str,
        task: str,
        context: dict[str, Any] | None = None,
        tenant_id: int = 0,
    ) -> SubAgentResult:
        agent = self._agents.get(name)
        if not agent:
            return SubAgentResult(
                success=False,
                output="",
                error=f"Agent '{name}' not found",
            )
        return await agent.run(task, context=context, tenant_id=tenant_id)


    async def dispatch_async(
        self,
        name: str,
        task: str,
        context: dict[str, Any] | None = None,
        tenant_id: int = 0,
    ) -> str:
        agent = self._agents.get(name)
        if not agent:
            task_id = str(uuid.uuid4())
            self._results[task_id] = SubAgentResult(
                success=False,
                output="",
                error=f"Agent '{name}' not found",
            )
            self._bound_results()
            return task_id

        task_id = str(uuid.uuid4())

        async def _run_and_store() -> None:
            result = await agent.run(task, context=context, tenant_id=tenant_id)
            self._results[task_id] = result
            self._bound_results()
            self._active.pop(task_id, None)

        atask = asyncio.create_task(_run_and_store())
        self._active[task_id] = atask
        return task_id


    async def get_result(self, task_id: str) -> SubAgentResult | None:
        if task_id in self._results:
            return self._results[task_id]

        atask = self._active.get(task_id)
        if atask:
            await atask
            return self._results.get(task_id)

        return None


    def list_agents(self) -> list[dict[str, Any]]:
        return [
            {
                "name": agent.name,
                "description": agent.description,
                "tools_count": len(agent.tools),
                "model": agent.model,
            }
            for agent in self._agents.values()
        ]

    def get_agent(self, name: str) -> SubAgent | None:
        return self._agents.get(name)

    @property
    def active_count(self) -> int:
        return len(self._active)

    async def cancel_all(self) -> None:
        tasks = list(self._active.values())
        if not tasks:
            return
        for task in tasks:
            task.cancel()
        await asyncio.gather(*tasks, return_exceptions=True)
        self._active.clear()

    def cleanup_results(self, max_age: float = 3600.0) -> int:
        return self._bound_results()

    def _bound_results(self, max_results: int = 500) -> int:
        overflow = len(self._results) - max_results
        if overflow <= 0:
            return 0
        for task_id in list(self._results.keys())[:overflow]:
            del self._results[task_id]
        return overflow



BUILTIN_AGENTS: dict[str, dict[str, Any]] = {
    "code": {
        "description": "Code writing and editing agent",
        "system_prompt": (
            "You are a code writing and editing assistant. "
            "Write clean, well-documented code following best practices. "
            "When editing existing code, preserve style and conventions. "
            "Focus on correctness, readability, and maintainability."
        ),
        "max_turns": 10,
    },
    "review": {
        "description": "Code review agent",
        "system_prompt": (
            "You are a code review assistant. "
            "Analyze code for bugs, security issues, performance problems, "
            "and style violations. Provide actionable feedback with specific "
            "suggestions for improvement. Rate severity as critical, warning, "
            "or suggestion."
        ),
        "max_turns": 5,
    },
    "research": {
        "description": "Research and analysis agent",
        "system_prompt": (
            "You are a research and analysis assistant. "
            "Investigate questions thoroughly, gather information from "
            "available sources, and provide well-structured analysis. "
            "Cite your reasoning and provide confidence levels for claims."
        ),
        "max_turns": 5,
    },
    "test": {
        "description": "Test writing agent",
        "system_prompt": (
            "You are a test writing assistant. "
            "Write comprehensive test cases covering happy paths, edge cases, "
            "and error conditions. Use appropriate testing frameworks and "
            "follow the project's existing test conventions. "
            "Aim for high coverage with meaningful assertions."
        ),
        "max_turns": 10,
    },
}


def create_dispatcher_with_builtins(
    gateway: GatewayRouter | None = None,
    tool_registry: ToolRegistry | None = None,
    model: str = "claude-sonnet-4-20250514",
    runtime: Any = None,
) -> AgentDispatcher:
    dispatcher = AgentDispatcher(
        gateway=gateway, tool_registry=tool_registry, runtime=runtime
    )
    for name, config in BUILTIN_AGENTS.items():
        dispatcher.register_agent(
            name=name,
            description=config["description"],
            system_prompt=config["system_prompt"],
            model=model,
            max_turns=config["max_turns"],
        )
    return dispatcher
