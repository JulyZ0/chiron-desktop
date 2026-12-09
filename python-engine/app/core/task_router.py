from __future__ import annotations

import json
import logging
import time
import uuid
from dataclasses import dataclass, field
from enum import StrEnum
from typing import Any

from app.core.capabilities import WorkstationType, get_registry

logger = logging.getLogger(__name__)


class TaskPriority(StrEnum):

    LOW = "low"
    NORMAL = "normal"
    HIGH = "high"
    CRITICAL = "critical"


class TaskStatus(StrEnum):

    COMPLETED = "completed"
    FAILED = "failed"


@dataclass
class SubTask:

    subtask_id: str
    description: str
    capability_id: str
    parameters: dict[str, Any] = field(default_factory=dict)
    dependencies: list[str] = field(default_factory=list)
    tags: list[str] = field(default_factory=list)
    workstation_type: WorkstationType | None = None
    status: str = "pending"


@dataclass
class ExecutedTask:

    task_id: str
    subtask_id: str
    capability_id: str
    input_params: dict[str, Any]
    output: Any = None
    error: str = ""
    duration_ms: int = 0
    status: TaskStatus = TaskStatus.COMPLETED


@dataclass
class UsageAccumulator:

    calls: int = 0
    by_model: dict[str, list[Any]] = field(default_factory=dict)
    fallback_model: str = ""

    def add(
        self,
        *,
        model: str = "",
        provider: str = "",
        input_tokens: int = 0,
        output_tokens: int = 0,
        cached_tokens: int = 0,
    ) -> None:
        self.calls += 1
        name = (model or self.fallback_model or "").strip()
        if not name:
            name = "unknown"
        slot = self.by_model.setdefault(name, [0, 0, 0, ""])
        slot[0] += max(0, int(input_tokens or 0))
        slot[1] += max(0, int(output_tokens or 0))
        slot[2] += max(0, int(cached_tokens or 0))
        if provider and not slot[3]:
            slot[3] = provider

    def to_block(self) -> dict[str, Any] | None:
        if self.calls <= 0 or not self.by_model:
            return None
        model, slot = max(
            self.by_model.items(),
            key=lambda kv: kv[1][0] + kv[1][1] + kv[1][2],
        )
        total_in = sum(int(v[0]) for v in self.by_model.values())
        total_out = sum(int(v[1]) for v in self.by_model.values())
        total_cached = sum(int(v[2]) for v in self.by_model.values())
        return {
            "model": model,
            "provider": str(slot[3] or ""),
            "input_tokens": total_in,
            "output_tokens": total_out,
            "cached_tokens": total_cached,
            "calls": self.calls,
        }


class TaskRouter:

    def __init__(self) -> None:
        self.registry = get_registry()
        self._execution_history: list[ExecutedTask] = []

    async def route_task(
        self,
        user_input: str,
        tenant_id: int,
        context: dict[str, Any] | None = None,
        priority: TaskPriority = TaskPriority.NORMAL,
        trace_id: str = "",
    ) -> dict[str, Any]:
        start_time = time.time()
        task_id = f"task_{int(time.time())}_{tenant_id}_{uuid.uuid4().hex[:8]}"

        logger.info(
            "Routing task (task_id=%s, tenant=%s, priority=%s, trace_id=%s)",
            task_id,
            tenant_id,
            priority.value,
            trace_id,
        )

        llm_config = (context or {}).get("llm_config") or {}
        llm_model = str(llm_config.get("model") or "")
        llm_hint = str(llm_config.get("provider") or "")
        usage_acc = UsageAccumulator(fallback_model=llm_model)

        from app.providers.session_context import reset_llm_session_id, set_llm_session_id

        llm_session_id = str((context or {}).get("session_id") or "").strip() or task_id
        session_token = set_llm_session_id(llm_session_id)

        try:
            intent = await self._understand_intent(
                user_input,
                context or {},
                model=llm_model,
                provider_hint=llm_hint,
                tenant_id=tenant_id,
                usage=usage_acc,
            )

            subtasks = await self._decompose_task(intent, tenant_id, user_input)

            if not subtasks:
                return {
                    "task_id": task_id,
                    "status": "no_match",
                    "output": {"error": "未找到匹配的能力"},
                    "trace_id": trace_id,
                    "duration_ms": int((time.time() - start_time) * 1000),
                    "usage": usage_acc.to_block(),
                }

            matched_tasks = await self._match_capabilities(subtasks, tenant_id)

            execution_order = self._topological_sort(matched_tasks)

            results = await self._execute_tasks(
                execution_order,
                tenant_id=tenant_id,
                trace_id=trace_id,
                llm_model=llm_model,
                provider_hint=llm_hint,
                usage=usage_acc,
            )

            final_output = await self._aggregate_results(results, intent, user_input)

            total_duration = int((time.time() - start_time) * 1000)

            result = {
                "task_id": task_id,
                "status": "completed",
                "output": final_output,
                "subtasks": [
                    {
                        "subtask_id": t.subtask_id,
                        "capability_id": t.capability_id,
                        "status": t.status,
                        "duration_ms": t.duration_ms,
                    }
                    for t in results
                ],
                "trace_id": trace_id,
                "total_duration_ms": total_duration,
                "priority": priority.value,
                "usage": usage_acc.to_block(),
            }

            logger.info(
                "Task completed (task_id=%s, subtasks=%d, duration=%dms)",
                task_id,
                len(results),
                total_duration,
            )

            return result

        except Exception as e:
            logger.error(f"Task routing failed: {e}", exc_info=True)
            return {
                "task_id": task_id,
                "status": "error",
                "output": {"error": str(e)},
                "trace_id": trace_id,
                "duration_ms": int((time.time() - start_time) * 1000),
                "usage": usage_acc.to_block(),
            }
        finally:
            reset_llm_session_id(session_token)

    async def _understand_intent(
        self,
        user_input: str,
        context: dict[str, Any],
        model: str = "",
        provider_hint: str = "",
        tenant_id: int = 0,
        usage: UsageAccumulator | None = None,
    ) -> dict[str, Any]:
        try:
            return await self._llm_understand_intent(
                user_input,
                context,
                model=model,
                provider_hint=provider_hint,
                tenant_id=tenant_id,
                usage=usage,
            )
        except Exception as e:
            logger.warning(
                f"LLM intent recognition failed, falling back to keywords: {e}"
            )
            return {
                "keywords": self._extract_keywords(user_input),
                "entities": self._extract_entities(user_input),
                "action": self._infer_action(user_input),
                "fallback": True,
            }

    async def _llm_understand_intent(
        self,
        user_input: str,
        context: dict[str, Any],
        model: str = "",
        provider_hint: str = "",
        tenant_id: int = 0,
        usage: UsageAccumulator | None = None,
    ) -> dict[str, Any]:
        from app.main import get_gateway

        gateway = await get_gateway()

        prompt = f"""Analyze the user's intent and return a structured JSON response.

User input: "{user_input}"

Context: {json.dumps(context, ensure_ascii=False) if context else "None"}

Please provide:
1. action: One of ["analyze", "generate_code", "search", "create_workflow", "manage_knowledge", "general"]
2. keywords: List of important keywords/entities
3. entities: Extracted entities (files, functions, data)
4. complexity: ["simple", "moderate", "complex"] - How many steps needed
5. recommended_workstations: List of workstation types that should handle this task
6. description: Brief description of what the user wants to achieve

Return ONLY valid JSON without markdown formatting."""

        from app.gateway.provider import ChatMessage

        messages = [
            ChatMessage(
                role="system",
                content="You are a task intent analyzer. Your job is to understand user requests and structure them for automated processing. Return only JSON, no explanations.",
            ),
            ChatMessage(role="user", content=prompt),
        ]

        response_text = ""
        attr_model = model or "gpt-4o-mini"
        attr_provider = ""
        tok_in = tok_out = tok_cached = 0
        async for chunk in gateway.chat_stream(
            messages=messages,
            model=attr_model,
            provider_hint=provider_hint,
            tenant_id=tenant_id,
        ):
            if chunk.content:
                response_text += chunk.content
            tok_in += int(getattr(chunk, "input_tokens", 0) or 0)
            tok_out += int(getattr(chunk, "output_tokens", 0) or 0)
            tok_cached += int(getattr(chunk, "cached_tokens", 0) or 0)
            if getattr(chunk, "model", ""):
                attr_model = chunk.model
            if getattr(chunk, "provider", ""):
                attr_provider = chunk.provider

        if usage is not None:
            usage.add(
                model=attr_model,
                provider=attr_provider,
                input_tokens=tok_in,
                output_tokens=tok_out,
                cached_tokens=tok_cached,
            )

        import re

        response_text = re.sub(r"```json\s*|\s*```", "", response_text.strip())

        try:
            intent: dict[str, Any] = json.loads(response_text)
            intent["fallback"] = False
            logger.info(
                f"LLM intent recognized: action={intent.get('action')}, complexity={intent.get('complexity')}"
            )
            return intent
        except json.JSONDecodeError:
            logger.warning("Failed to parse LLM response as JSON, using fallback")
            raise ValueError("Invalid LLM response format") from None

    async def _decompose_task(
        self,
        intent: dict[str, Any],
        tenant_id: int,
        user_input: str,
    ) -> list[SubTask]:
        action = intent.get("action", "")
        keywords = intent.get("keywords", [])
        complexity = intent.get("complexity", "simple")
        fallback = intent.get("fallback", True)

        if fallback:
            return await self._rule_based_decomposition(action, keywords, user_input)

        if complexity == "simple":
            return [
                SubTask(
                    subtask_id="sub_0_default",
                    description=user_input or intent.get("description", ""),
                    capability_id="",
                    tags=keywords,
                )
            ]

        recommended_workstations = intent.get("recommended_workstations", [])
        subtasks = await self._decompose_by_recommendation(
            recommended_workstations,
            tenant_id,
            user_input,
            keywords,
        )
        if subtasks:
            return subtasks

        return await self._rule_based_decomposition(action, keywords, user_input)

    async def _decompose_by_recommendation(
        self,
        recommended_workstations: list[Any],
        tenant_id: int,
        user_input: str,
        keywords: list[str],
    ) -> list[SubTask]:
        subtasks: list[SubTask] = []
        for ws in recommended_workstations:
            try:
                wst = WorkstationType(ws)
            except ValueError:
                logger.warning("Unknown recommended workstation: %r", ws)
                continue

            caps = await self.registry.list_by_workstation(wst, tenant_id)
            if not caps:
                logger.warning(
                    "No capability available on recommended workstation: %s", ws
                )
                continue

            cap = caps[0]
            param_names = {p.name for p in cap.input_schema}
            parameters: dict[str, Any] = {}
            if "task" in param_names:
                parameters["task"] = user_input
            elif "query" in param_names:
                parameters["query"] = user_input

            subtask_id = f"sub_{len(subtasks)}_{wst.value}"
            subtasks.append(
                SubTask(
                    subtask_id=subtask_id,
                    description=user_input,
                    capability_id=cap.capability_id,
                    parameters=parameters,
                    dependencies=[subtasks[-1].subtask_id] if subtasks else [],
                    tags=keywords,
                    workstation_type=wst,
                )
            )

        if len(subtasks) >= 2:
            logger.info(
                "Cross-workstation pipeline planned: %s",
                " -> ".join(t.capability_id for t in subtasks),
            )
        return subtasks

    async def _rule_based_decomposition(
        self,
        action: str,
        keywords: list[str],
        user_input: str = "",
    ) -> list[SubTask]:
        if action == "analyze":
            return [
                SubTask(
                    subtask_id="sub_0_read",
                    description="读取文件内容",
                    capability_id="skill:read_file",
                    parameters={"path": " ".join(keywords) if keywords else ""},
                    tags=keywords,
                ),
                SubTask(
                    subtask_id="sub_1_analyze",
                    description="分析内容并提取关键信息",
                    capability_id="agent:analyzer",
                    parameters={"task": user_input},
                    dependencies=["sub_0_read"],
                    tags=keywords,
                ),
            ]

        elif action == "generate_code":
            return [
                SubTask(
                    subtask_id="sub_0_parse",
                    description="解析需求",
                    capability_id="agent:requirement_parser",
                    parameters={"task": user_input},
                    tags=keywords,
                ),
                SubTask(
                    subtask_id="sub_1_write",
                    description="编写代码",
                    capability_id="skill:execute_python",
                    parameters={"code": "${sub_0_parse.result}"},
                    dependencies=["sub_0_parse"],
                    tags=keywords,
                ),
            ]

        elif action == "search":
            return [
                SubTask(
                    subtask_id="sub_0_list",
                    description="查找可用知识库",
                    capability_id="knowledge:kb_list",
                    parameters={"query": ""},
                    tags=keywords,
                ),
                SubTask(
                    subtask_id="sub_1_search",
                    description="在知识库中检索相关信息",
                    capability_id="knowledge:kb_search",
                    parameters={
                        "kb_id": "${sub_0_list.knowledge_bases.0.id}",
                        "query": user_input,
                    },
                    dependencies=["sub_0_list"],
                    tags=keywords,
                ),
            ]

        else:
            return [
                SubTask(
                    subtask_id="sub_0_default",
                    description=user_input or "Execute task",
                    capability_id="",
                    tags=keywords,
                )
            ]

    async def _match_capabilities(
        self,
        subtasks: list[SubTask],
        tenant_id: int,
    ) -> list[SubTask]:
        matched = []

        for subtask in subtasks:
            if subtask.capability_id:
                cap = await self.registry.get_by_id(subtask.capability_id, tenant_id)
                if cap:
                    subtask.capability_id = cap.capability_id
                    subtask.workstation_type = cap.workstation_type
                    matched.append(subtask)
                    continue

            query = subtask.description + " " + " ".join(subtask.tags)
            caps = await self.registry.search(
                query=query,
                tenant_id=tenant_id,
                limit=3,
            )

            if caps:
                best_cap = caps[0]
                subtask.capability_id = best_cap.capability_id
                subtask.workstation_type = best_cap.workstation_type
                matched.append(subtask)
                logger.info(
                    "Matched capability for subtask %s: %s",
                    subtask.subtask_id,
                    best_cap.name,
                )
            else:
                logger.warning(
                    f"No capability matched for subtask: {subtask.description}"
                )
                fallback_cap = await self.registry.get_by_id(
                    "agent:general_chat", tenant_id
                )
                if fallback_cap:
                    subtask.capability_id = fallback_cap.capability_id
                    subtask.workstation_type = fallback_cap.workstation_type
                    subtask.parameters = {"task": subtask.description}
                    matched.append(subtask)
                    logger.info(
                        "Falling back to %s for subtask %s",
                        fallback_cap.capability_id,
                        subtask.subtask_id,
                    )

        return matched

    def _topological_sort(self, tasks: list[SubTask]) -> list[SubTask]:
        task_map = {t.subtask_id: t for t in tasks}
        in_degree: dict[str, int] = {t.subtask_id: 0 for t in tasks}
        adj: dict[str, list[str]] = {}

        for t in tasks:
            adj[t.subtask_id] = []
            for dep in t.dependencies:
                if dep in task_map:
                    adj[dep].append(t.subtask_id)
                    in_degree[t.subtask_id] += 1

        queue = [tid for tid, deg in in_degree.items() if deg == 0]
        sorted_tasks = []

        while queue:
            current = queue.pop(0)
            sorted_tasks.append(task_map[current])

            for neighbor in adj[current]:
                in_degree[neighbor] -= 1
                if in_degree[neighbor] == 0:
                    queue.append(neighbor)

        return sorted_tasks

    async def _execute_tasks(
        self,
        tasks: list[SubTask],
        tenant_id: int,
        trace_id: str = "",
        llm_model: str = "",
        provider_hint: str = "",
        usage: UsageAccumulator | None = None,
    ) -> list[ExecutedTask]:
        import asyncio

        results = []
        completed_tasks: dict[str, ExecutedTask] = {}

        layers = self._group_by_dependencies(tasks)

        for layer_idx, layer in enumerate(layers):
            logger.info(
                f"Executing layer {layer_idx + 1}/{len(layers)}: {[t.subtask_id for t in layer]}"
            )

            coroutines = [
                self._execute_single_task(
                    task,
                    tenant_id,
                    trace_id,
                    completed_tasks,
                    llm_model=llm_model,
                    provider_hint=provider_hint,
                    usage=usage,
                )
                for task in layer
            ]

            layer_results = await asyncio.gather(*coroutines, return_exceptions=True)

            for result in layer_results:
                if isinstance(result, Exception):
                    logger.error(f"Task execution failed: {result}")
                elif isinstance(result, ExecutedTask):
                    completed_tasks[result.subtask_id] = result
                    results.append(result)

        return results

    def _group_by_dependencies(self, tasks: list[SubTask]) -> list[list[SubTask]]:
        {t.subtask_id: t for t in tasks}
        grouped = []
        resolved: set[str] = set()

        while len(resolved) < len(tasks):
            layer = []
            for t in tasks:
                if t.subtask_id not in resolved:
                    if all(dep in resolved for dep in t.dependencies):
                        layer.append(t)

            if not layer:
                layer = [t for t in tasks if t.subtask_id not in resolved]

            grouped.append(layer)
            for t in layer:
                resolved.add(t.subtask_id)

        return grouped

    def _resolve_params(
        self,
        params: dict[str, Any],
        completed_tasks: dict[str, ExecutedTask],
    ) -> dict[str, Any]:
        resolved: dict[str, Any] = {}
        for key, value in params.items():
            if (
                isinstance(value, str)
                and value.startswith("${")
                and value.endswith("}")
            ):
                path = value[2:-1].split(".")
                dep_id, fields = path[0], path[1:]
                node = (
                    completed_tasks[dep_id].output
                    if dep_id in completed_tasks
                    else None
                )
                for f in fields:
                    if isinstance(node, dict) and f in node:
                        node = node[f]
                    elif isinstance(node, list) and f.isdigit() and int(f) < len(node):
                        node = node[int(f)]
                    else:
                        node = None
                        break
                resolved[key] = node if node is not None else ""
            else:
                resolved[key] = value
        return resolved

    async def _execute_single_task(
        self,
        task: SubTask,
        tenant_id: int,
        trace_id: str,
        completed_tasks: dict[str, ExecutedTask],
        llm_model: str = "",
        provider_hint: str = "",
        usage: UsageAccumulator | None = None,
    ) -> ExecutedTask:
        cap = await self.registry.get_by_id(task.capability_id, tenant_id)
        if not cap:
            return ExecutedTask(
                task_id="",
                subtask_id=task.subtask_id,
                capability_id=task.capability_id,
                input_params=task.parameters,
                error=f"Capability not found: {task.capability_id}",
                status=TaskStatus.FAILED,
            )

        executor = cap._executor
        if not executor:
            return ExecutedTask(
                task_id="",
                subtask_id=task.subtask_id,
                capability_id=task.capability_id,
                input_params=task.parameters,
                error=f"No executor registered for: {task.capability_id}",
                status=TaskStatus.FAILED,
            )

        input_params = self._resolve_params(task.parameters, completed_tasks)

        if (
            cap.workstation_type == WorkstationType.AGENT
            and cap.input_schema
            and all(p.name != "model" for p in cap.input_schema)
        ):
            if llm_model:
                input_params["model"] = llm_model
            if provider_hint:
                input_params["provider_hint"] = provider_hint

        from app.tools.context import set_tool_context

        set_tool_context(
            session_id=f"task_{trace_id}" if trace_id else task.subtask_id,
            user_id=tenant_id,
            tenant_id=tenant_id,
        )

        start_time = time.time()
        try:
            import inspect

            if inspect.iscoroutinefunction(executor):
                output = await executor(**input_params)
            else:
                output = executor(**input_params)

            duration_ms = int((time.time() - start_time) * 1000)

            reported_usage = None
            if isinstance(output, dict) and "usage" in output:
                reported_usage = output.pop("usage")
            if isinstance(reported_usage, dict) and usage is not None:
                usage.add(
                    model=str(reported_usage.get("model") or ""),
                    provider=str(reported_usage.get("provider") or ""),
                    input_tokens=int(reported_usage.get("input_tokens") or 0),
                    output_tokens=int(reported_usage.get("output_tokens") or 0),
                    cached_tokens=int(reported_usage.get("cached_tokens") or 0),
                )

            failed = isinstance(output, dict) and "error" in output
            error_msg = str(output.get("error")) if failed else ""

            from app.trace import record_span

            await record_span(
                trace_id=trace_id,
                span_name=f"task:{cap.name}",
                duration_ms=duration_ms,
                metadata={
                    "subtask_id": task.subtask_id,
                    "workstation": cap.workstation_type.value,
                    "tenant_id": tenant_id,
                    "status": "failed" if failed else "completed",
                },
                tenant_id=tenant_id,
            )

            from app.core.context_bus import publish_state_change

            await publish_state_change(
                topic=(
                    f"task.{trace_id}.{task.subtask_id}"
                    if trace_id
                    else f"task.{task.subtask_id}"
                ),
                data={
                    "subtask_id": task.subtask_id,
                    "capability_id": cap.capability_id,
                    "workstation": cap.workstation_type.value,
                    "status": "failed" if failed else "completed",
                    "duration_ms": duration_ms,
                },
                tenant_id=tenant_id,
            )

            cap.record_call(duration_ms, success=not failed)

            return ExecutedTask(
                task_id="",
                subtask_id=task.subtask_id,
                capability_id=cap.capability_id,
                input_params=input_params,
                output=None if failed else output,
                error=error_msg,
                duration_ms=duration_ms,
                status=TaskStatus.FAILED if failed else TaskStatus.COMPLETED,
            )

        except Exception as e:
            duration_ms = int((time.time() - start_time) * 1000)

            cap.record_call(duration_ms, success=False)

            return ExecutedTask(
                task_id="",
                subtask_id=task.subtask_id,
                capability_id=cap.capability_id,
                input_params=input_params,
                error=str(e),
                duration_ms=duration_ms,
                status=TaskStatus.FAILED,
            )

    async def _aggregate_results(
        self,
        results: list[ExecutedTask],
        intent: dict[str, Any],
        original_input: str,
    ) -> dict[str, Any]:
        completed = [r for r in results if r.status == TaskStatus.COMPLETED]
        failed = [r for r in results if r.status == TaskStatus.FAILED]
        action = intent.get("action", "general")

        base: dict[str, Any] = {
            "subtasks_completed": len(completed),
            "subtasks_failed": len(failed),
            "intent": action,
        }

        if action == "search":
            return self._aggregate_search(completed, failed, base, original_input)

        if action == "analyze":
            return self._aggregate_analyze(completed, failed, base, original_input)

        if action == "generate_code":
            return self._aggregate_code(completed, failed, base)

        base["outputs"] = [
            {
                "subtask_id": r.subtask_id,
                "capability_id": r.capability_id,
                "output": r.output if r.status == TaskStatus.COMPLETED else None,
                "error": r.error if r.status == TaskStatus.FAILED else None,
            }
            for r in results
        ]
        return base

    def _aggregate_search(
        self,
        completed: list[ExecutedTask],
        failed: list[ExecutedTask],
        base: dict[str, Any],
        original_input: str,
    ) -> dict[str, Any]:
        sources: list[dict[str, Any]] = []
        snippets: list[str] = []

        for r in completed:
            out = r.output
            if isinstance(out, dict):
                answer = out.get("answer")
                if isinstance(answer, str) and answer:
                    snippets.append(answer[:200])
                items = (
                    out.get("results")
                    or out.get("knowledge_bases")
                    or out.get("citations")
                    or []
                )
                for item in items:
                    if isinstance(item, dict):
                        title = item.get("title", item.get("name", ""))
                        url = item.get("url", item.get("id", ""))
                        snippet = item.get("snippet", item.get("description", ""))
                        source = {"title": title, "url": url, "snippet": snippet}
                        if url and not any(s.get("url") == url for s in sources):
                            sources.append(source)
                        if snippet:
                            snippets.append(snippet)
            elif isinstance(out, str) and out:
                snippets.append(out[:200])

        base["sources"] = sources
        base["summary"] = f"找到 {len(sources)} 个相关来源" + (
            f"，查询: '{original_input[:60]}'" if original_input else ""
        )
        if snippets:
            base["key_snippets"] = snippets[:5]
        if failed:
            base["errors"] = [r.error for r in failed]
        return base

    def _aggregate_analyze(
        self,
        completed: list[ExecutedTask],
        failed: list[ExecutedTask],
        base: dict[str, Any],
        original_input: str,
    ) -> dict[str, Any]:
        findings: list[dict[str, Any]] = []

        for r in completed:
            out = r.output
            if isinstance(out, dict):
                conclusion = out.get(
                    "result", out.get("analysis", out.get("summary", ""))
                )
            elif isinstance(out, str):
                conclusion = out
            else:
                conclusion = str(out) if out else ""
            findings.append(
                {
                    "subtask_id": r.subtask_id,
                    "capability_id": r.capability_id,
                    "conclusion": conclusion[:500] if conclusion else "",
                }
            )

        base["findings"] = findings
        base["synthesis"] = (
            " | ".join(f["conclusion"] for f in findings if f["conclusion"])
            if findings
            else "No analysis output"
        )
        if failed:
            base["errors"] = [r.error for r in failed]
        return base

    def _aggregate_code(
        self,
        completed: list[ExecutedTask],
        failed: list[ExecutedTask],
        base: dict[str, Any],
    ) -> dict[str, Any]:
        code_blocks: list[dict[str, Any]] = []

        for r in completed:
            out = r.output
            if isinstance(out, dict):
                code = out.get("code", out.get("result", ""))
            elif isinstance(out, str):
                code = out
            else:
                code = str(out) if out else ""
            code_blocks.append(
                {
                    "subtask_id": r.subtask_id,
                    "code": code,
                }
            )

        base["code_blocks"] = code_blocks
        base["combined_code"] = "\n\n".join(
            cb["code"] for cb in code_blocks if cb["code"]
        )
        if failed:
            base["errors"] = [r.error for r in failed]
        return base

    def _extract_keywords(self, text: str) -> list[str]:
        import re

        words = re.findall(r"[a-zA-Z0-9]+", text.lower())
        return [w for w in words if len(w) > 2]

    def _extract_entities(self, text: str) -> dict[str, Any]:
        import re

        entities: dict[str, list[str]] = {}

        urls = re.findall(r'https?://[^\s<>"\')\]]+', text)
        if urls:
            entities["urls"] = urls

        emails = re.findall(r"[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}", text)
        if emails:
            entities["emails"] = emails

        phones = re.findall(r"\b1[3-9]\d{9}\b", text)
        if phones:
            entities["phones"] = phones

        unix_paths = re.findall(
            r'(?:~/|/(?:usr|home|opt|var|etc|tmp)/)[^\s<>"\')\]]+',
            text,
        )
        win_paths = re.findall(
            r'[A-Za-z]:\\[^\s<>"\')\]]+',
            text,
        )
        file_paths = unix_paths + win_paths
        if file_paths:
            entities["file_paths"] = file_paths

        dates = re.findall(
            r"\d{4}[-/]\d{1,2}[-/]\d{1,2}" r"|\d{4}年\d{1,2}月\d{1,2}日",
            text,
        )
        if dates:
            entities["dates"] = dates

        amounts = re.findall(
            r"[¥$]\s*[\d,]+(?:\.\d+)?" r"|\d+(?:\.\d+)?\s*(?:元|万元|USD|CNY)",
            text,
        )
        if amounts:
            entities["amounts"] = [a.strip() for a in amounts]

        ips = re.findall(
            r"\b(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}"
            r"(?:25[0-5]|2[0-4]\d|1?\d?\d)\b",
            text,
        )
        if ips:
            entities["ip_addresses"] = ips

        code_refs = re.findall(
            r"\b[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)+\([^)]*\)",
            text,
        )
        if code_refs:
            entities["code_refs"] = code_refs

        return entities

    def _infer_action(self, text: str) -> str:
        text_lower = text.lower()
        if "分析" in text_lower or "analyze" in text_lower:
            return "analyze"
        elif "生成" in text_lower or "generate" in text_lower or "写代码" in text_lower:
            return "generate_code"
        elif "搜索" in text_lower or "search" in text_lower:
            return "search"
        else:
            return "general"


async def quick_execute(
    user_input: str,
    tenant_id: int,
    trace_id: str = "",
) -> dict[str, Any]:
    router = TaskRouter()
    return await router.route_task(
        user_input=user_input,
        tenant_id=tenant_id,
        trace_id=trace_id,
    )
