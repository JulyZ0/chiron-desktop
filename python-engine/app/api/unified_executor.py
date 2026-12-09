from __future__ import annotations

import json
import logging
import time
from dataclasses import dataclass, field
from datetime import datetime
from typing import Any

from app.agent.workbench_context import (
    MAX_CONTEXT_KBS,
    context_ids,
    merge_by_quota,
)
from app.core.context_bus import publish_result
from app.core.task_router import TaskPriority, TaskRouter, TaskStatus
from app.db import get_pool

logger = logging.getLogger(__name__)


class _SessionNotFoundError(Exception):
    pass


SessionOwnerKey = tuple[str, str, str]


def _session_owner_key(tenant_id: int, user_id: str, session_id: str) -> SessionOwnerKey:
    return (str(tenant_id), user_id, session_id)


def _session_not_found(session_id: str, trace_id: str = "") -> dict[str, Any]:
    result: dict[str, Any] = {
        "success": False,
        "error_code": "not_found",
        "error": "Session not found",
        "session_id": session_id,
    }
    if trace_id:
        result["trace_id"] = trace_id
    return result


def _session_unavailable(session_id: str, trace_id: str = "") -> dict[str, Any]:
    result: dict[str, Any] = {
        "success": False,
        "error_code": "session_unavailable",
        "error": "Session unavailable",
        "session_id": session_id,
    }
    if trace_id:
        result["trace_id"] = trace_id
    return result


def _session_matches_owner(
    row: dict[str, Any], tenant_id: int, user_id: str
) -> bool:
    return (
        str(row.get("tenant_id")) == str(tenant_id)
        and str(row.get("user_id") or "") == user_id
    )


@dataclass
class ChatSession:

    session_id: str
    tenant_id: int
    user_id: str = ""
    title: str = ""
    mode: str = "auto"
    messages: list[dict[str, Any]] = field(default_factory=list)
    created_at: float = field(default_factory=time.time)
    updated_at: float = 0

    shared_context: dict[str, Any] = field(default_factory=dict)


def _dt_to_ts(value: Any) -> float:
    if value is None:
        return time.time()
    if isinstance(value, datetime):
        return value.timestamp()
    return float(value)


class UnifiedChatHandler:

    def __init__(self) -> None:
        self.sessions: dict[SessionOwnerKey, ChatSession] = {}
        self.router = TaskRouter()
        self._db_warned = False

    _MAX_L1_SESSIONS = 200

    def _evict_l1_sessions(self) -> None:
        while len(self.sessions) > self._MAX_L1_SESSIONS:
            oldest_id = min(self.sessions, key=lambda k: self.sessions[k].updated_at)
            self.sessions.pop(oldest_id, None)


    def _warn_db(self, exc: Exception) -> None:
        if not self._db_warned:
            self._db_warned = True
            logger.warning(
                "Unified session DB unavailable, falling back to in-memory mode: %s",
                exc,
            )

    async def _db_get_session(
        self, session_id: str, tenant_id: int, user_id: str
    ) -> dict[str, Any] | None:
        pool = get_pool()
        row = await pool.fetchrow(
            "SELECT id, tenant_id, user_id, title, mode, shared_context, "
            "created_at, updated_at FROM unified_sessions "
            "WHERE id = $1 AND tenant_id = $2 AND user_id = $3",
            session_id,
            tenant_id,
            user_id,
        )
        return dict(row) if row else None

    async def _db_ensure_session(
        self,
        session_id: str,
        tenant_id: int,
        user_id: str,
        title: str,
        mode: str,
        shared_context: dict[str, Any],
    ) -> bool:
        try:
            pool = get_pool()
            await pool.execute(
                "INSERT INTO unified_sessions (id, tenant_id, user_id, title, mode, shared_context) "
                "VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (id) DO NOTHING",
                session_id,
                tenant_id,
                user_id,
                title,
                mode,
                dict(shared_context),
            )
            row = await pool.fetchrow(
                "SELECT tenant_id, user_id FROM unified_sessions "
                "WHERE id = $1 AND tenant_id = $2 AND user_id = $3",
                session_id,
                tenant_id,
                user_id,
            )
            if row is None:
                raise _SessionNotFoundError
            return True
        except _SessionNotFoundError:
            raise
        except Exception as e:  # noqa: BLE001
            self._warn_db(e)
            return False

    async def _db_append_message(
        self,
        session_id: str,
        tenant_id: int,
        user_id: str,
        role: str,
        content: str,
        metadata: dict[str, Any],
        error: str = "",
    ) -> None:
        try:
            pool = get_pool()
            row = await pool.fetchrow(
                "INSERT INTO unified_messages (session_id, role, content, metadata, error) "
                "SELECT $1, $4, $5, $6::json, $7 WHERE EXISTS ("
                "SELECT 1 FROM unified_sessions "
                "WHERE id = $1 AND tenant_id = $2 AND user_id = $3) RETURNING id",
                session_id,
                tenant_id,
                user_id,
                role,
                content,
                dict(metadata),
                error,
            )
            if row is None:
                raise _SessionNotFoundError
        except _SessionNotFoundError:
            raise
        except Exception as e:  # noqa: BLE001
            self._warn_db(e)

    async def _db_touch_session(
        self,
        session_id: str,
        tenant_id: int,
        user_id: str,
        mode: str,
        shared_context: dict[str, Any],
    ) -> None:
        try:
            pool = get_pool()
            row = await pool.fetchrow(
                "UPDATE unified_sessions "
                "SET mode = $4, shared_context = shared_context || $5::jsonb, "
                "updated_at = NOW() WHERE id = $1 AND tenant_id = $2 AND user_id = $3 "
                "RETURNING id",
                session_id,
                tenant_id,
                user_id,
                mode,
                dict(shared_context),
            )
            if row is None:
                raise _SessionNotFoundError
        except _SessionNotFoundError:
            raise
        except Exception as e:  # noqa: BLE001
            self._warn_db(e)

    async def submit_task(
        self,
        user_input: str,
        tenant_id: int,
        session_id: str | None = None,
        mode: str = "auto",
        trace_id: str = "",
        context: dict[str, Any] | None = None,
        user_id: str = "",
        llm_config: dict[str, Any] | None = None,
        attachments: list[Any] | None = None,
    ) -> dict[str, Any]:
        import uuid

        owner_user_id = str(user_id or tenant_id)
        session_id = str(session_id) if session_id else ""
        has_requested_session = bool(session_id)

        if not trace_id:
            from app.observability.trace_context import current_trace_id

            trace_id = current_trace_id() or uuid.uuid4().hex[:12]

        context = context or {}
        ctx_agent = (
            context.get("agent") if isinstance(context.get("agent"), dict) else None
        )
        if not ctx_agent:
            agent_ids = context_ids(context, "agent")
            if agent_ids:
                payload = await load_agent_payload(agent_ids[0], tenant_id, owner_user_id)
                if payload:
                    ctx_agent = payload
                    context["agent"] = payload
                    apply_agent_bindings(context, payload)

        ctx_kb_ids = context_ids(context, "kb")

        context = {**(context or {}), "llm_config": dict(llm_config or {})}

        if not session_id:
            session_id = f"session_{int(time.time())}_{tenant_id}_{uuid.uuid4().hex[:8]}"

        context["session_id"] = session_id

        owner_key = _session_owner_key(tenant_id, owner_user_id, session_id)
        session = self.sessions.get(owner_key)
        restored_from_db = False
        created_session = False
        if session is not None:
            if (
                str(session.tenant_id) != str(tenant_id)
                or session.user_id != owner_user_id
            ):
                return _session_not_found(session_id, trace_id)
        elif any(cached.session_id == session_id for cached in self.sessions.values()):
            return _session_not_found(session_id, trace_id)
        elif has_requested_session:
            try:
                db_row = await self._db_get_session(
                    session_id, tenant_id, owner_user_id
                )
            except Exception as e:  # noqa: BLE001
                self._warn_db(e)
                db_row = None
            if db_row is not None:
                if not _session_matches_owner(db_row, tenant_id, owner_user_id):
                    return _session_not_found(session_id, trace_id)
                session = ChatSession(
                    session_id=session_id,
                    tenant_id=db_row["tenant_id"],
                    user_id=db_row["user_id"] or "",
                    title=db_row["title"] or "",
                    mode=db_row["mode"] or mode,
                    created_at=_dt_to_ts(db_row.get("created_at")),
                    updated_at=_dt_to_ts(db_row.get("updated_at")),
                    shared_context=dict(db_row.get("shared_context") or {}),
                )
                restored_from_db = True
            else:
                session = ChatSession(
                    session_id=session_id,
                    tenant_id=tenant_id,
                    user_id=owner_user_id,
                    title=user_input[:50],
                    mode=mode,
                    shared_context=dict(context),
                )
                created_session = True
        else:
            session = ChatSession(
                session_id=session_id,
                tenant_id=tenant_id,
                user_id=owner_user_id,
                title=user_input[:50],
                mode=mode,
                shared_context=dict(context),
            )
            created_session = True

        if not created_session:
            try:
                current_row = await self._db_get_session(
                    session_id, tenant_id, owner_user_id
                )
            except Exception as e:  # noqa: BLE001
                self._warn_db(e)
                if restored_from_db:
                    return _session_unavailable(session_id, trace_id)
            else:
                if current_row is None or not _session_matches_owner(
                    current_row, tenant_id, owner_user_id
                ):
                    return _session_not_found(session_id, trace_id)

        try:
            db_ok = await self._db_ensure_session(
                session_id=session_id,
                tenant_id=tenant_id,
                user_id=owner_user_id,
                title=session.title,
                mode=mode,
                shared_context=session.shared_context,
            )
        except _SessionNotFoundError:
            return _session_not_found(session_id, trace_id)

        self.sessions[owner_key] = session
        self._evict_l1_sessions()
        session.updated_at = time.time()
        session.mode = mode

        if db_ok:
            try:
                await self._db_append_message(
                    session_id,
                    tenant_id,
                    owner_user_id,
                    "user",
                    user_input,
                    {},
                )
            except _SessionNotFoundError:
                return _session_not_found(session_id, trace_id)
        session.messages.append(
            {
                "role": "user",
                "content": user_input,
                "timestamp": time.time(),
            }
        )

        logger.info(
            "User submitted task (session=%s, tenant=%s, mode=%s, trace_id=%s)",
            session_id,
            tenant_id,
            mode,
            trace_id,
        )

        try:
            kb_hits = 0
            kb_citations: list[dict[str, Any]] = []
            effective_input = user_input
            if ctx_kb_ids:
                kb_block, kb_hits, kb_citations = await self._retrieve_kb_context(
                    kb_ids=ctx_kb_ids,
                    query=user_input,
                    tenant_id=tenant_id,
                    user_id=str(user_id or ""),
                    trace_id=trace_id,
                )
                if kb_block:
                    effective_input = f"{kb_block}\n{user_input}"
                logger.info(
                    "KB context injected (kb_ids=%s, hits=%d, session=%s)",
                    ctx_kb_ids,
                    kb_hits,
                    session_id,
                )

            if mode == "agent":
                from app.providers.session_context import reset_llm_session_id, set_llm_session_id

                session_token = set_llm_session_id(session_id)
                try:
                    result = await self._execute_via_agent(
                        effective_input,
                        tenant_id,
                        trace_id,
                        agent_config=ctx_agent,
                        attachments=attachments,
                    )
                finally:
                    reset_llm_session_id(session_token)
            else:
                if context:
                    result = await self.router.route_task(
                        user_input=effective_input,
                        tenant_id=tenant_id,
                        priority=TaskPriority.NORMAL,
                        trace_id=trace_id,
                        context=context,
                    )
                else:
                    result = await self.router.route_task(
                        user_input=effective_input,
                        tenant_id=tenant_id,
                        priority=TaskPriority.NORMAL,
                        trace_id=trace_id,
                    )

            if result.get("status") == "error":
                output_data = result.get("output")
                error_msg = (
                    output_data.get("error", "execution failed")
                    if isinstance(output_data, dict)
                    else "execution failed"
                )
                err = RuntimeError(str(error_msg))
                if isinstance(result.get("usage"), dict):
                    err.usage = result.get("usage")  # type: ignore[attr-defined]
                raise err

            subtasks = result.get("subtasks") or []
            failed = [
                s
                for s in subtasks
                if str(s.get("status") or "") == TaskStatus.FAILED.value
            ]
            completed = [
                s
                for s in subtasks
                if str(s.get("status") or "") == TaskStatus.COMPLETED.value
            ]
            if failed and not completed:
                first_error = ""
                aggregated = result.get("output")
                if isinstance(aggregated, dict):
                    for item in aggregated.get("outputs") or []:
                        if isinstance(item, dict) and item.get("error"):
                            first_error = str(item["error"])
                            break
                err = RuntimeError(first_error or "所有子任务执行失败")
                if isinstance(result.get("usage"), dict):
                    err.usage = result.get("usage")  # type: ignore[attr-defined]
                raise err

            final_output = self._extract_output(result)

            meta: dict[str, Any] = {
                "task_id": result.get("task_id"),
                "duration_ms": result.get("total_duration_ms"),
                "subtasks": result.get("subtasks", []),
            }
            usage_block = result.get("usage")
            usage_missing = not isinstance(usage_block, dict)
            if not usage_missing:
                meta["usage"] = usage_block
            else:
                meta["usage_missing"] = True
            if ctx_kb_ids:
                meta["kb_hits"] = kb_hits
                meta["kb_id"] = ctx_kb_ids[0]
                meta["kb_ids"] = ctx_kb_ids
                if kb_citations:
                    meta["kb_citations"] = kb_citations
            if mode == "agent":
                meta["agent_name"] = (ctx_agent or {}).get(
                    "name"
                ) or "unified_chat_agent"

            next_shared_context = {
                **session.shared_context,
                "last_output": final_output,
                "last_trace_id": trace_id,
            }
            if db_ok:
                try:
                    await self._db_append_message(
                        session_id,
                        tenant_id,
                        owner_user_id,
                        "assistant",
                        final_output,
                        dict(meta),
                    )
                    await self._db_touch_session(
                        session_id,
                        tenant_id,
                        owner_user_id,
                        mode,
                        next_shared_context,
                    )
                except _SessionNotFoundError:
                    return _session_not_found(session_id, trace_id)

            session.messages.append(
                {
                    "role": "assistant",
                    "content": final_output,
                    "timestamp": time.time(),
                    "metadata": dict(meta),
                }
            )
            session.shared_context.update(next_shared_context)

            await publish_result(
                topic=f"chat.sessions.{session_id}",
                data={
                    "output": final_output,
                    "task_id": result.get("task_id"),
                    "trace_id": trace_id,
                },
                tenant_id=tenant_id,
            )

            logger.info(
                "Task completed (session=%s, task_id=%s, duration=%dms)",
                session_id,
                result.get("task_id"),
                result.get("total_duration_ms", 0),
            )

            return {
                "success": True,
                "session_id": session_id,
                "trace_id": trace_id,
                "output": final_output,
                "usage": usage_block if isinstance(usage_block, dict) else None,
                "usage_missing": usage_missing,
                "metadata": {
                    **meta,
                    "subtasks_completed": result.get("output", {}).get(
                        "subtasks_completed", 0
                    ),
                },
            }

        except _SessionNotFoundError:
            return _session_not_found(session_id, trace_id)
        except Exception as e:
            logger.error(f"Task execution failed: {e}", exc_info=True)

            error_content = f"抱歉,执行失败: {str(e)}"
            if db_ok:
                try:
                    await self._db_append_message(
                        session_id,
                        tenant_id,
                        owner_user_id,
                        "assistant",
                        error_content,
                        {},
                        error=str(e),
                    )
                    await self._db_touch_session(
                        session_id,
                        tenant_id,
                        owner_user_id,
                        mode,
                        session.shared_context,
                    )
                except _SessionNotFoundError:
                    return _session_not_found(session_id, trace_id)
            session.messages.append(
                {
                    "role": "assistant",
                    "content": error_content,
                    "timestamp": time.time(),
                    "error": str(e),
                }
            )

            return {
                "success": False,
                "error": str(e),
                "session_id": session_id,
                "trace_id": trace_id,
                "usage": getattr(e, "usage", None),
                "usage_missing": not isinstance(getattr(e, "usage", None), dict),
            }

    async def _execute_via_agent(
        self,
        user_input: str,
        tenant_id: int,
        trace_id: str,
        agent_config: dict[str, Any] | None = None,
        attachments: list[Any] | None = None,
    ) -> dict[str, Any]:
        from app.agent.multi_agent import SubAgent
        from app.main import get_gateway

        try:
            gateway = await get_gateway()
        except RuntimeError:
            return {
                "status": "error",
                "output": {"error": "LLM gateway not initialized"},
            }

        agent_config = agent_config or {}

        agent_name = str(agent_config.get("name") or "unified_chat_agent")

        default_prompt = """你是一个多功能 AI 助手。请帮助用户完成各种任务,包括:
1. 数据分析和问题解答
2. 代码生成和调试
3. 文档编写和翻译
4. 知识库检索和信息查询

如果用户需要执行具体操作(如运行 Python 代码),请使用相应的工具。"""
        system_prompt = str(agent_config.get("system_prompt") or default_prompt)

        model = str(agent_config.get("model") or "gpt-4o-mini")

        try:
            max_turns = int(agent_config.get("max_turns", 40) or 40)
        except (TypeError, ValueError):
            max_turns = 40
        if max_turns <= 0:
            max_turns = 40

        agent_tools = agent_config.get("tools")
        tools = [t for t in agent_tools if isinstance(t, dict)] if isinstance(agent_tools, list) else None

        agent = SubAgent(
            name=agent_name,
            description="通用助手 Agent",
            system_prompt=system_prompt,
            tools=tools,
            gateway=gateway,
            model=model,
            max_turns=max_turns,
        )

        task_input: str | list[dict[str, Any]] = user_input
        if attachments:
            from app.media.attachments import to_content_parts

            parts = await to_content_parts(attachments, model=model)
            if parts:
                content: list[dict[str, Any]] = []
                if user_input.strip():
                    content.append({"type": "text", "text": user_input})
                content.extend(parts)
                task_input = content

        agent_result = await agent.run(task=task_input, tenant_id=tenant_id)
        if not agent_result.success:
            err = RuntimeError(
                f"Agent execution failed: {agent_result.error or 'unknown error'}"
            )
            err.usage = {  # type: ignore[attr-defined]
                "model": model,
                "input_tokens": int(agent_result.token_usage.get("input_tokens", 0) or 0),
                "output_tokens": int(agent_result.token_usage.get("output_tokens", 0) or 0),
                "cached_tokens": int(agent_result.token_usage.get("cached_tokens", 0) or 0),
            }
            raise err

        return {
            "status": "completed",
            "output": {
                "result": agent_result.output,
                "tool_calls": agent_result.tool_calls,
            },
            "total_duration_ms": int(agent_result.duration * 1000),
            "usage": {
                "model": model,
                "input_tokens": int(agent_result.token_usage.get("input_tokens", 0) or 0),
                "output_tokens": int(agent_result.token_usage.get("output_tokens", 0) or 0),
                "cached_tokens": int(agent_result.token_usage.get("cached_tokens", 0) or 0),
            },
        }

    async def _retrieve_kb_context(
        self,
        kb_ids: list[str],
        query: str,
        tenant_id: int,
        trace_id: str,
        user_id: str = "",
        top_k: int = 5,
        limit: int = 12,
    ) -> tuple[str, int, list[dict[str, Any]]]:
        ordered = [k for k in dict.fromkeys(kb_ids or []) if k][:MAX_CONTEXT_KBS]
        if not ordered:
            return "", 0, []
        try:
            from app.tools.context import set_tool_context
            from app.tools.kb import kb_search

            set_tool_context(
                session_id=f"task_{trace_id}" if trace_id else "chat_context_rag",
                user_id=user_id or "",
                tenant_id=tenant_id,
            )

            kb_names = await self._kb_display_names(ordered)
            groups: list[list[dict[str, Any]]] = []
            citations_out: list[dict[str, Any]] = []
            total_hits = 0
            seen: set[str] = set()

            def _remember(key: str) -> bool:
                if key in seen:
                    return False
                seen.add(key)
                return True

            for kb_id in ordered:
                kb_name = kb_names.get(kb_id) or ""
                try:
                    result = await kb_search(kb_id=kb_id, query=query, top_k=top_k)
                except Exception as exc:  # noqa: BLE001 — 单库异常不得拖垮其余库
                    logger.warning(
                        "KB context retrieval errored (kb_id=%s): %s", kb_id, exc
                    )
                    continue
                if not isinstance(result, dict) or "error" in result:
                    error = result.get("error") if isinstance(result, dict) else result
                    logger.warning(
                        "KB context retrieval skipped (kb_id=%s): %s", kb_id, error
                    )
                    continue
                answer = str(result.get("answer") or "").strip()
                citations = [c for c in (result.get("citations") or []) if isinstance(c, dict)]
                total_hits += len(citations) or (1 if answer else 0)
                group: list[dict[str, Any]] = []
                if answer and _remember(f"answer:{answer[:200]}"):
                    group.append(
                        {"kb_id": kb_id, "kb_name": kb_name, "text": answer[:300]}
                    )
                for cite in citations[: top_k or 3]:
                    doc_name = str(cite.get("doc_name") or "").strip() or "文档"
                    page = cite.get("page")
                    page_no = page if isinstance(page, int) and page > 0 else None
                    text = str(cite.get("snippet") or "").strip()[:300]
                    doc_id = str(cite.get("doc_id") or "")
                    key = (
                        f"cite:{doc_id or doc_name}:{page_no or ''}:{cite.get('block_id') or ''}"
                        if (doc_id or doc_name)
                        else f"text:{text[:160]}"
                    )
                    if not _remember(key):
                        continue
                    prefix = f"{kb_name} · " if kb_name else ""
                    label = f"{prefix}{doc_name}"
                    if page_no:
                        label = f"{label} 第 {page_no} 页"
                    group.append(
                        {
                            "kb_id": kb_id,
                            "kb_name": kb_name,
                            "text": f"[{label}] {text}" if text else f"[{label}]",
                            "citation": {
                                "kb_id": kb_id,
                                "kb_name": kb_name,
                                "doc_id": doc_id,
                                "doc_name": doc_name,
                                "page": page_no,
                                "block_id": str(cite.get("block_id") or ""),
                                "snippet": text,
                            },
                        }
                    )
                group = [item for item in group if item.get("text")]
                if group:
                    groups.append(group)

            merged = merge_by_quota(groups, limit)
            if not merged:
                return "", 0, []

            sections: list[tuple[str, list[str]]] = []
            for item in merged:
                kb_id = str(item.get("kb_id") or "")
                title = str(item.get("kb_name") or kb_id)
                for name, group_lines in sections:
                    if name == title:
                        group_lines.append(str(item.get("text") or ""))
                        break
                else:
                    sections.append((title, [str(item.get("text") or "")]))

            lines: list[str] = []
            for title, items in sections:
                lines.append(f"### {title}")
                lines.extend(f"- {text}" for text in items)
            block = "【知识库引用】\n" + "\n".join(lines)

            for item in merged:
                citation = item.get("citation")
                if isinstance(citation, dict):
                    citations_out.append(citation)
            return block, total_hits, citations_out

        except Exception as e:  # noqa: BLE001 — 检索失败不阻断主任务
            logger.warning("KB context retrieval failed (kb_ids=%s): %s", kb_ids, e)
            return "", 0, []

    async def _kb_display_names(self, kb_ids: list[str]) -> dict[str, str]:
        if not kb_ids:
            return {}
        try:
            rows = await get_pool().fetch(
                "SELECT id::text AS id, name FROM knowledge_bases WHERE id::text = ANY($1)",
                list(kb_ids),
            )
        except Exception as exc:  # noqa: BLE001
            logger.debug("KB display names unavailable: %s", exc)
            return {}
        return {str(row["id"]): str(row["name"] or "") for row in rows}

    def _extract_output(self, result: dict[str, Any]) -> str:
        output_data = result.get("output", {})

        if isinstance(output_data, dict):
            outputs = output_data.get("outputs", [])
            for output_item in reversed(outputs):
                if output_item.get("output"):
                    return json.dumps(
                        output_item["output"], ensure_ascii=False, indent=2
                    )[:4000]

            return json.dumps(output_data, ensure_ascii=False, indent=2)[:2000]

        elif isinstance(output_data, str):
            return output_data[:4000]

        else:
            return str(output_data)

    async def get_session_messages(
        self,
        session_id: str,
        tenant_id: int | None = None,
        user_id: str | None = None,
        limit: int = 50,
    ) -> dict[str, Any]:
        if not tenant_id:
            return {"success": False, "error": "tenant_id is required"}
        user_id = str(user_id or "").strip()
        if not user_id:
            return {"success": False, "error": "user_id is required"}
        owner_key = _session_owner_key(tenant_id, user_id, session_id)

        try:
            pool = get_pool()
        except RuntimeError:
            pool = None

        if pool is not None:
            try:
                row = await pool.fetchrow(
                    "SELECT tenant_id, title, mode, shared_context "
                    "FROM unified_sessions "
                    "WHERE id = $1 AND tenant_id = $2 AND user_id = $3",
                    session_id,
                    tenant_id,
                    user_id,
                )
                if row is None:
                    return _session_not_found(session_id)
                rows = await pool.fetch(
                    "SELECT m.role, m.content, m.metadata, m.error, m.created_at "
                    "FROM unified_messages AS m "
                    "JOIN unified_sessions AS s ON s.id = m.session_id "
                    "WHERE m.session_id = $1 AND s.tenant_id = $2 AND s.user_id = $3 "
                    "ORDER BY m.created_at, m.id LIMIT $4",
                    session_id,
                    tenant_id,
                    user_id,
                    limit,
                )
                messages: list[dict[str, Any]] = []
                for m in rows:
                    msg: dict[str, Any] = {
                        "role": m["role"],
                        "content": m["content"],
                        "timestamp": _dt_to_ts(m["created_at"]),
                    }
                    if m.get("metadata"):
                        msg["metadata"] = m["metadata"]
                    if m.get("error"):
                        msg["error"] = m["error"]
                    messages.append(msg)
                shared_context = dict(row["shared_context"] or {})
                cache = self.sessions.get(owner_key)
                if (
                    cache is not None
                    and str(cache.tenant_id) == str(tenant_id)
                    and cache.user_id == user_id
                ):
                    cache.messages = messages
                    cache.shared_context = shared_context
                return {
                    "success": True,
                    "session_id": session_id,
                    "messages": messages,
                    "shared_context": shared_context,
                }
            except Exception as e:  # noqa: BLE001 — 表缺失/连接异常 → 降级内存
                self._warn_db(e)

        session = self.sessions.get(owner_key)
        if (
            not session
            or getattr(session, "tenant_id", None) != tenant_id
            or getattr(session, "user_id", None) != user_id
        ):
            return _session_not_found(session_id)

        return {
            "success": True,
            "session_id": session_id,
            "messages": session.messages[-limit:],
            "shared_context": session.shared_context,
        }


_global_chat_handler: UnifiedChatHandler | None = None


def get_chat_handler() -> UnifiedChatHandler:
    global _global_chat_handler
    if _global_chat_handler is None:
        _global_chat_handler = UnifiedChatHandler()
    return _global_chat_handler


from fastapi import APIRouter, Request  # noqa: E402

router = APIRouter(tags=["chat"])




def _decode_json_column(value: Any) -> Any:
    if value is None:
        return None
    if isinstance(value, (list, dict)):
        return value
    if isinstance(value, (str, bytes, bytearray)):
        try:
            return json.loads(value)
        except (json.JSONDecodeError, TypeError, ValueError):
            return None
    return None


def _string_list(value: Any) -> list[str]:
    decoded = _decode_json_column(value)
    if not isinstance(decoded, list):
        return []
    return [item.strip() for item in decoded if isinstance(item, str) and item.strip()]


def agent_payload_from_row(row: Any) -> dict[str, Any]:
    data = dict(row)
    payload: dict[str, Any] = {}

    name = str(data.get("name") or "").strip()
    if name:
        payload["name"] = name
    prompt = str(data.get("system_prompt") or "").strip()
    if prompt:
        payload["system_prompt"] = prompt

    max_turns = data.get("max_turns")
    if isinstance(max_turns, int) and max_turns > 0:
        payload["max_turns"] = max_turns

    llm_config = _decode_json_column(data.get("llm_config"))
    if isinstance(llm_config, dict) and llm_config.get("model"):
        payload["model"] = str(llm_config["model"])

    tools = _decode_json_column(data.get("tools"))
    if isinstance(tools, list):
        dict_tools = [t for t in tools if isinstance(t, dict)]
        if dict_tools:
            payload["tools"] = dict_tools

    kb_id = str(data.get("kb_id") or "").strip()
    if kb_id:
        payload["kb_id"] = kb_id
    skills = _string_list(data.get("skills"))
    if skills:
        payload["skills"] = skills
    plugins = _string_list(data.get("plugins"))
    if plugins:
        payload["plugins"] = plugins

    return payload


def apply_agent_bindings(context: dict[str, Any], payload: dict[str, Any]) -> None:
    if not context_ids(context, "kb") and payload.get("kb_id"):
        context["kb_id"] = payload["kb_id"]
    if not context.get("skill_names") and payload.get("skills"):
        context["skill_names"] = payload["skills"]
    if not context.get("plugin_names") and payload.get("plugins"):
        context["plugin_names"] = payload["plugins"]


async def load_agent_payload(
    agent_id: str, tenant_id: int, user_id: str
) -> dict[str, Any] | None:
    if not agent_id.strip():
        return None
    try:
        pool = get_pool()
        row = await pool.fetchrow(
            "SELECT name, system_prompt, max_turns, llm_config, tools, kb_id, skills, plugins "
            "FROM agents WHERE id::text = $1 AND tenant_id = $2 AND user_id = $3",
            agent_id,
            tenant_id,
            user_id,
        )
    except Exception as exc:  # noqa: BLE001 — 降级为"这次没带 Agent"
        logger.warning("workbench: agent context fallback unavailable: %s", exc)
        return None
    if row is None:
        logger.warning(
            "workbench: agent not found for context fallback (id=%s)", agent_id
        )
        return None
    return agent_payload_from_row(row)


@router.post("/v1/chat/submit")
async def submit_chat(request: Request) -> dict[str, Any]:
    body = await request.json()
    user_input = str(body.get("message") or body.get("user_input") or "")
    if not user_input.strip():
        return {"success": False, "error": "message is required"}

    query_tid = str(request.query_params.get("tenant_id") or "")
    body_tid = str(body.get("tenant_id") or "")
    if query_tid and body_tid and query_tid != body_tid:
        return {"success": False, "error": "tenant_id mismatch"}
    tenant_id = query_tid or body_tid
    if not tenant_id:
        return {"success": False, "error": "tenant_id is required"}

    handler = get_chat_handler()
    context = body.get("context")
    if context is not None and not isinstance(context, dict):
        return {"success": False, "error": "context must be an object"}
    query_uid = str(request.query_params.get("user_id") or "")
    body_uid = str(body.get("user_id") or "")
    if query_uid and body_uid and query_uid != body_uid:
        return {"success": False, "error": "user_id mismatch"}
    state_uid = str(getattr(request.state, "user_id", "") or "")
    user_id = (query_uid or body_uid or state_uid).strip()
    if not user_id:
        return {"success": False, "error": "user_id is required"}
    llm_config = body.get("llm_config")
    if not isinstance(llm_config, dict):
        llm_config = {}
    attach_raw = body.get("attachments")
    attachments = attach_raw if isinstance(attach_raw, list) else []
    from app.tools.context import to_tenant_int

    tenant = to_tenant_int(tenant_id)
    if tenant <= 0:
        return {"success": False, "error": "tenant_id is required"}

    return await handler.submit_task(
        user_input=user_input,
        tenant_id=tenant,
        session_id=body.get("session_id"),
        mode=str(body.get("mode", "auto")),
        context=context,
        user_id=user_id,
        llm_config=llm_config,
        attachments=attachments,
    )


@router.get("/v1/chat/sessions/{session_id}/messages")
async def get_messages(
    request: Request, session_id: str, limit: int = 50
) -> dict[str, Any]:
    _raw_tid = request.query_params.get("tenant_id") or getattr(request.state, "tenant_id", "") or ""
    try:
        tenant_id = int(_raw_tid) if _raw_tid else 0
    except (TypeError, ValueError):
        tenant_id = 0
    user_id = (
        str(request.query_params.get("user_id") or "")
        or str(getattr(request.state, "user_id", "") or "")
    ).strip()
    handler = get_chat_handler()
    return await handler.get_session_messages(
        session_id, tenant_id=tenant_id, user_id=user_id, limit=limit
    )
