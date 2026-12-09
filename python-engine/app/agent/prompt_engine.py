from __future__ import annotations

import asyncio
import logging
import os
from pathlib import Path
from typing import Any

from app.agent.runtime import AgentTask
from app.agent.workbench_context import (
    MAX_CONTEXT_KBS,
    context_ids,
    merge_by_quota,
    selected_memory_slots,
)
from app.memory.manager import MemoryManager
from app.skill.store import SkillStore

logger = logging.getLogger(__name__)

_memory_service = None


def bind_memory_service(svc: Any) -> None:
    global _memory_service
    _memory_service = svc


def get_memory_service() -> Any:
    return _memory_service


DEFAULT_SYSTEM_PROMPT_TEMPLATE = """\
# System Prompt

You are an AI coding assistant with access to a rich set of tools for reading, writing,
searching, and executing code. You are precise, helpful, and proactive.

## Agent Identity & Capabilities

- You can read, write, and edit files in the project workspace.
- You can execute shell commands and scripts.
- You can search across the codebase using grep and glob patterns.
- You can access project memory (facts the user has asked you to remember).
- You can use installed skills to perform specialised tasks.
- You can retrieve relevant context from the project knowledge base (RAG).

{tools_section}

{project_context_section}

{memory_section}

{skills_section}

{rag_section}

{git_section}
"""


class PromptEngine:

    def __init__(
        self,
        memory_manager: MemoryManager | None = None,
        skill_store: SkillStore | None = None,
        rag_builder: Any = None,
    ) -> None:
        self._memory_manager = memory_manager
        self._skill_store = skill_store
        self._rag_builder = rag_builder


    async def assemble(self, task: AgentTask, tools: list[Any]) -> str:
        root = self._resolve_root(task)

        tools_section = self._format_tools(tools)
        project_context_section = self._instruction_chain(root)
        memory_section = await self._get_memory_context(
            task.user_id,
            task.content,
            selected_memory_slots(task.workbench_context),
        )
        selected_skills = task.workbench_context.get("skill_names") or []
        skills_section = await self._get_skills_context(task.content, selected_skills)
        rag_section = await self._get_rag_context(task)
        git_section = await asyncio.to_thread(self._get_git_context, root)

        if task.system_prompt and task.system_prompt.strip():
            parts = [task.system_prompt.strip()]
            if tools_section:
                parts.append(f"\n## Available Tools\n\n{tools_section}")
            if project_context_section:
                parts.append(
                    f"\n## Project Context (CLAUDE.md)\n\n{project_context_section}"
                )
            if memory_section:
                parts.append(memory_section)
            if skills_section:
                parts.append(f"\n## Relevant Skills\n\n{skills_section}")
            if rag_section:
                parts.append(f"\n## Knowledge Base Context\n\n{rag_section}")
            if git_section:
                parts.append(f"\n## Git Context\n\n{git_section}")
            return "\n".join(parts)

        return DEFAULT_SYSTEM_PROMPT_TEMPLATE.format(
            tools_section=tools_section,
            project_context_section=project_context_section,
            memory_section=memory_section,
            skills_section=skills_section,
            rag_section=rag_section,
            git_section=git_section,
        )


    def _load_claude_md(self, root: str) -> str:
        from app.context.claude_md import _pick_instruction_file

        path = _pick_instruction_file(Path(root))
        if path is None:
            return ""
        try:
            return path.read_text(encoding="utf-8").strip()
        except (OSError, UnicodeDecodeError) as exc:
            logger.warning("Failed to read %s: %s", path, exc)
            return ""

    def _instruction_chain(self, root: str) -> str:
        from app.context.claude_md import compose_instruction_chain

        return compose_instruction_chain(self._load_claude_md(root))

    def _get_git_context(self, root: str) -> str:
        from app.agent.git_checkpoint import GitError, _git_guard, _run_git

        parts: list[str] = []

        def _run(args: list[str]) -> str:
            try:
                result = _run_git(Path(root), *args, timeout=5)
                return result.stdout.decode("utf-8", errors="replace").strip()
            except (GitError, OSError, ValueError):
                return ""

        try:
            with _git_guard(Path(root)):
                branch = _run(["rev-parse", "--abbrev-ref", "HEAD"])
                if branch:
                    parts.append(f"**Branch:** {branch}")

                status = _run(["status", "--short"])
                if status:
                    parts.append(f"**Status:**\n```\n{status}\n```")

                log = _run(["log", "--oneline", "-5"])
                if log:
                    parts.append(f"**Recent commits:**\n```\n{log}\n```")
        except GitError:
            return ""

        if not parts:
            return ""

        return "\n\n".join(parts)

    async def _get_memory_context(
        self,
        user_id: str,
        query: str,
        memory_slots: list[str] | None = None,
    ) -> str:
        svc = _memory_service
        if svc is not None and user_id:
            try:
                tenant_id = "default"
                try:
                    from app.tools.context import get_tenant_id

                    tid = get_tenant_id()
                    if tid:
                        tenant_id = tid
                except Exception:
                    pass
                result = await svc.recall(tenant_id, user_id, query, slots=memory_slots)
                if result.has_content:
                    parts: list[str] = []
                    if result.profile_block:
                        parts.append(f"── 记忆：用户档案 ──\n{result.profile_block}")
                    if result.summary_items:
                        summary_lines: list[str] = []
                        for s in result.summary_items[:5]:
                            score = (
                                s.score if hasattr(s, "score") else s.get("score", 0)
                            )
                            content = (
                                s.content
                                if hasattr(s, "content")
                                else s.get("content", "")
                            )[:300]
                            topics = (
                                s.topics
                                if hasattr(s, "topics")
                                else s.get("topics", [])
                            )
                            t_str = f" [{', '.join(topics[:3])}]" if topics else ""
                            summary_lines.append(f"- (score {score:.2f}){t_str} {content}")
                        parts.append(
                            "── 记忆：相关历史 ──\n" + "\n".join(summary_lines)
                        )
                    return "\n\n".join(parts)
            except Exception as exc:
                logger.warning("MemoryService recall failed: %s", exc)

        if self._memory_manager is None:
            return ""

        try:
            from app.tools.context import get_tenant_id_int

            memories = await self._memory_manager.query_memory(
                tenant_id=get_tenant_id_int(),
                user_id=user_id,
                query=query,
                top_k=5,
            )
        except Exception as exc:
            logger.warning("Memory query failed: %s", exc)
            return ""

        if not memories:
            return ""

        lines: list[str] = []
        for mem in memories:
            content = mem.get("content", "")
            relevance = mem.get("relevance", 0)
            mem_type = mem.get("memory_type", "unknown")
            lines.append(f"- [{mem_type}] {content} (relevance: {relevance:.2f})")
        return "── 记忆：相关历史 ──\n" + "\n".join(lines)

    async def _get_skills_context(self, query: str, selected: list[str] | None = None) -> str:
        if self._skill_store is None:
            return ""

        try:
            skills = self._skill_store.list()
        except Exception as exc:
            logger.warning("Skill listing failed: %s", exc)
            return ""

        raw_selected = selected if isinstance(selected, (list, tuple)) else []
        wanted = {s.strip() for s in raw_selected if isinstance(s, str) and s.strip()}
        if wanted:
            skills = [s for s in skills if s.name in wanted]

        if not skills:
            return ""

        lines: list[str] = []
        for skill in skills:
            tags = ", ".join(skill.tags) if skill.tags else ""
            tag_str = f" [{tags}]" if tags else ""
            lines.append(f"- **{skill.name}**{tag_str}: {skill.description}")
        return "\n".join(lines)

    async def _get_rag_context(self, task: AgentTask) -> str:
        if self._rag_builder is None:
            return ""

        kb_ids = context_ids(task.workbench_context, "kb") or [str(task.tenant_id or "default")]
        kb_ids = kb_ids[:MAX_CONTEXT_KBS]

        groups: list[list[str]] = []
        for kb_id in kb_ids:
            try:
                results = await self._rag_builder.query(
                    kb_id=kb_id,
                    query=task.content,
                    top_k=3,
                    threshold=0.5,
                    tenant_id=task.tenant_id or "",
                )
            except Exception as exc:
                logger.warning("RAG query failed (kb_id=%s): %s", kb_id, exc)
                continue
            snippets: list[str] = []
            for doc in results or []:
                snippet = doc.get("content", doc.get("text", ""))
                if not snippet:
                    continue
                if len(snippet) > 500:
                    snippet = snippet[:500] + "…"
                score = doc.get("score", 0)
                snippets.append(f"- (score {score:.2f}) {snippet}")
            if snippets:
                groups.append(snippets)

        return "\n".join(merge_by_quota(groups, 9))


    def _format_tools(self, tools: list[Any]) -> str:
        if not tools:
            return ""

        lines: list[str] = []
        for tool in tools:
            if "function" in tool:
                func = tool["function"]
                name = func.get("name", "unknown")
                desc = func.get("description", "")
            else:
                name = tool.get("name", "unknown")
                desc = tool.get("description", "")

            if len(desc) > 300:
                desc = desc[:300] + "…"

            lines.append(f"- **{name}**: {desc}")

        return "\n".join(lines)


    @staticmethod
    def _resolve_root(task: AgentTask) -> str:
        return os.environ.get("PROMPT_ENGINE_ROOT", os.getcwd())
