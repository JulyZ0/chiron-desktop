from __future__ import annotations

import logging
from typing import Any

from app.memory.layers import SlotType
from app.tools.context import get_project, get_tenant_id_int, get_user_id
from app.tools.registry import registry

logger = logging.getLogger(__name__)


def _get_memory_service() -> Any:
    try:
        from app.memory.service import get_memory_service

        return get_memory_service()
    except ImportError:
        return None


def _resolve_slot(slot: str | None) -> SlotType:
    if not slot:
        return SlotType.FACT
    try:
        return SlotType(str(slot).lower())
    except ValueError:
        return SlotType.FACT


async def remember(key: str, value: str, slot: str = "fact") -> dict[str, Any]:
    if not key or not value:
        return {"error": "key and value are required"}

    svc = _get_memory_service()
    if svc is None:
        return {
            "output": f"Memory service not available. Cannot remember: {key}",
            "warning": "Memory service is not initialized. Please configure PostgreSQL.",
        }

    user_id = get_user_id()
    if not user_id:
        return {"error": "memory service requires user context (run via agent runtime)"}

    tenant_id = get_tenant_id_int()
    slot_type = _resolve_slot(slot)

    try:
        result = await svc.upsert(
            tenant_id=tenant_id,
            user_id=user_id,
            slot=slot_type.value,
            key=key,
            value=value,
            confidence=60,
            source="tool_written",
            project=get_project(),
        )

        conflict = result.get("conflict")
        if conflict:
            return {
                "output": (
                    f"⚠️ Conflict detected for [{slot_type.value}] {key}: "
                    f"Old value: {conflict.get('old_value')}, "
                    f"New value: {conflict.get('new_value')}. "
                    f"Please confirm with user before overwriting."
                ),
                "conflict": {
                    "conflict_id": conflict.get("conflict_id"),
                    "slot": conflict.get("slot"),
                    "key": conflict.get("key"),
                    "old_value": conflict.get("old_value"),
                    "new_value": conflict.get("new_value"),
                },
                "needs_confirmation": True,
                "slot": slot_type.value,
            }

        entry = result.get("entry") or {}
        out = f"✅ Remembered [{slot_type.value}] {key}: {value}"
        if not result.get("created", True):
            out += " (updated)"
        if result.get("duplicate_of"):
            out += f" (可能与「{result['duplicate_of'].get('key')}」重复)"
        return {"output": out, "success": True, "slot": slot_type.value, "entry": entry}

    except Exception as e:
        logger.error("Remember failed: %s", e)
        return {"error": f"Failed to remember: {str(e)}"}


async def recall(query: str = "", slot: str | None = None) -> dict[str, Any]:
    svc = _get_memory_service()
    if svc is None:
        return {
            "output": "Memory service not available. Cannot recall memories.",
            "warning": "Memory service is not initialized.",
        }

    user_id = get_user_id()
    if not user_id:
        return {"error": "memory service requires user context (run via agent runtime)"}

    tenant_id = get_tenant_id_int()

    try:
        result = await svc.recall(tenant_id, user_id, query, project=get_project())

        parts = []

        if result.profile_block:
            parts.append("📋 **用户记忆 (L2)**:")
            parts.append(result.profile_block)

        if result.summary_items:
            parts.append("\n📚 **相关历史摘要 (L3)**:")
            for item in result.summary_items[:5]:
                parts.append(
                    f"- [{item.session_id}] {item.content[:100]}... (score: {item.score:.2f})"
                )

        count = 0
        try:
            data = await svc.list_entries(tenant_id, user_id, project=get_project())
            count = int(data.get("total", 0))
        except Exception as e:
            logger.warning("Failed to count memory entries: %s", e)

        if not parts:
            return {"output": "No memories found yet.", "count": count}

        return {"output": "\n".join(parts), "count": count}

    except Exception as e:
        logger.error("Recall failed: %s", e)
        return {"error": f"Failed to recall: {str(e)}"}


async def forget(key: str, slot: str | None = None) -> dict[str, Any]:
    if not key:
        return {"error": "key is required"}

    svc = _get_memory_service()
    if svc is None:
        return {
            "output": "Memory service not available. Cannot forget.",
            "warning": "Memory service is not initialized.",
        }

    user_id = get_user_id()
    if not user_id:
        return {"error": "memory service requires user context (run via agent runtime)"}

    tenant_id = get_tenant_id_int()

    try:
        deleted = await svc.forget_by_key(
            tenant_id,
            user_id,
            key,
            slot=slot,
            project=get_project(),
        )

        if deleted:
            return {"output": f"✅ Forgot: {key}", "success": True, "deleted": deleted}
        return {"output": f"No memory found for key: {key}", "success": False, "deleted": 0}

    except Exception as e:
        logger.error("Forget failed: %s", e)
        return {"error": f"Failed to forget: {str(e)}"}


_MEMORY_SEARCH_MAX_CHARS = 6000
_MEMORY_SEARCH_MAX_QUERY = 500


async def memory_search(query: str, limit: int = 10) -> dict[str, Any]:
    if not query:
        return {"error": "query is required", "results": []}

    if len(query) > _MEMORY_SEARCH_MAX_QUERY:
        return {
            "error": f"query exceeds {_MEMORY_SEARCH_MAX_QUERY} chars limit",
            "results": [],
        }

    try:
        limit = int(limit)
    except (TypeError, ValueError):
        limit = 10
    if limit < 1:
        limit = 1
    if limit > 20:
        limit = 20

    svc = _get_memory_service()
    if svc is None:
        return {"output": "Memory service not available.", "results": []}

    user_id = get_user_id()
    if not user_id:
        return {"error": "memory service requires user context", "results": []}

    tenant_id = get_tenant_id_int()

    try:
        result = await svc.recall(
            tenant_id, user_id, query, top_k=limit, project=get_project()
        )

        l3_results = (
            result.summary_items[:limit] if hasattr(result, "summary_items") else []
        )

        if not l3_results:
            return {
                "output": f"No semantic memories found for: {query}",
                "results": [],
                "count": 0,
            }

        formatted: list[dict[str, Any]] = []
        total_chars = 0
        for item in l3_results:
            content = item.content or ""
            if len(content) > 597:
                content = content[:597] + "…"
            entry = {
                "id": item.id,
                "content": content,
                "topics": item.topics,
                "score": item.score,
                "session_id": item.session_id,
                "created_at": item.created_at,
            }
            entry_chars = len(content)
            if formatted and total_chars + entry_chars > _MEMORY_SEARCH_MAX_CHARS:
                break
            formatted.append(entry)
            total_chars += entry_chars

        return {
            "output": f"Found {len(formatted)} memories for: {query}",
            "results": formatted,
            "count": len(formatted),
            "truncated": len(formatted) < len(l3_results),
        }

    except Exception as e:
        logger.error("Memory search failed: %s", e)
        return {"error": f"Search failed: {str(e)}", "results": []}



registry.register(
    name="remember",
    description=(
        "Save an important fact, decision, or preference to the user's persistent "
        "long-term memory (cross-session). slot: identity/preference/decision/fact."
    ),
    parameters={
        "type": "object",
        "properties": {
            "key": {
                "type": "string",
                "description": "Unique key for this memory (e.g. 'timezone')",
            },
            "value": {"type": "string", "description": "Memory content to remember"},
            "slot": {
                "type": "string",
                "enum": ["identity", "preference", "decision", "fact"],
                "description": "Memory category slot (default: fact)",
            },
        },
        "required": ["key", "value"],
    },
    handler=remember,
)

registry.register(
    name="recall",
    description=(
        "Retrieve the user's long-term memories. "
        "Returns both L2 memory entries and L3 semantic summaries."
    ),
    parameters={
        "type": "object",
        "properties": {
            "query": {
                "type": "string",
                "description": "Search query to find matching memories",
                "default": "",
            },
            "slot": {
                "type": "string",
                "enum": ["identity", "preference", "decision", "fact"],
                "description": "Optional: restrict search to one slot",
            },
        },
    },
    handler=recall,
    concurrency_safe=True,
)

registry.register(
    name="forget",
    description="Remove a saved memory by key (optionally scoped to a slot).",
    parameters={
        "type": "object",
        "properties": {
            "key": {"type": "string", "description": "Key of the memory to forget"},
            "slot": {
                "type": "string",
                "enum": ["identity", "preference", "decision", "fact"],
                "description": "Optional: only forget within this slot",
            },
        },
        "required": ["key"],
    },
    handler=forget,
)

registry.register(
    name="memory_search",
    description=(
        "Perform semantic search across user's long-term memory. "
        "Returns ranked results with relevance scores."
    ),
    parameters={
        "type": "object",
        "properties": {
            "query": {
                "type": "string",
                "description": "Natural language query to search for",
            },
            "limit": {
                "type": "integer",
                "description": "Maximum number of results to return (default: 10)",
                "default": 10,
            },
        },
        "required": ["query"],
    },
    handler=memory_search,
    concurrency_safe=True,
)
