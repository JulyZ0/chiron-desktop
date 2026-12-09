from __future__ import annotations

import re
from typing import Any

from app.tools.registry import registry

TOOL_SEARCH_NAME = "tool_search"

_ALIASES: dict[str, str] = {
    "浏览器": "browser",
    "打开网站": "browser",
    "截图": "screenshot",
    "网页": "web_fetch",
    "抓取": "web_fetch",
    "联网": "web_search",
    "上网": "web_search",
    "搜索": "web_search",
    "查资料": "web_search",
    "图像": "image",
    "画图": "image",
    "生成图": "image_generate",
    "看图": "vision",
    "识图": "vision",
    "语音": "speech",
    "听写": "speech_to_text",
    "转写": "speech_to_text",
    "朗读": "text_to_speech",
    "配音": "text_to_speech",
    "工作流": "workflow",
    "编排": "workflow",
    "流程图": "graph",
    "子agent": "subagent",
    "子代理": "subagent",
    "委派": "subagent",
    "后台": "run_in_background",
    "定时": "job",
    "任务状态": "job_output",
    "知识库": "kb",
    "检索": "rag_query",
    "文档": "file_analyzer",
    "分析文件": "file_analyzer",
    "需求": "prd_generate",
    "技术方案": "tech_design",
    "拆解": "task_decompose",
    "记忆": "memory_search",
}


def _expand_terms(query: str) -> list[str]:
    terms = [w for w in re.split(r"[\s,，、/|:：]+", query) if w]
    expanded = list(terms)
    lowered = query.lower()
    for cn, tool in _ALIASES.items():
        if cn in lowered and tool not in expanded:
            expanded.append(tool)
    return expanded


def _score(terms: list[str], name: str, desc: str) -> int:
    if not terms:
        return 1
    lname = name.lower()
    ldesc = desc.lower()
    score = 0
    for w in terms:
        w = w.strip().lower()
        if not w:
            continue
        if w == lname:
            score += 10
        elif w in lname:
            score += 4
        elif w in ldesc:
            score += 1
    return score


async def tool_search(query: str = "", limit: int = 8) -> dict[str, Any]:
    from app.tools.context import activate_tools, get_activated_tools

    limit = max(1, min(int(limit or 8), 20))
    terms = _expand_terms((query or "").strip())

    visible = registry.to_openai_tools()
    already = set(get_activated_tools())

    scored: list[tuple[int, str, str]] = []
    for t in visible:
        fn = t.get("function") or {}
        name = fn.get("name") or ""
        if not name or name == TOOL_SEARCH_NAME:
            continue
        desc = fn.get("description") or ""
        s = _score(terms, name, desc)
        if s > 0:
            scored.append((s, name, desc))

    scored.sort(key=lambda x: (-x[0], x[1]))
    picked = scored[:limit]
    names = [n for _, n, _ in picked]
    if names:
        activate_tools(names)

    hits = [{"name": n, "description": d[:160]} for _, n, d in picked]
    if not names:
        note = (
            "没有匹配的工具。可以只写关键词再试一次，"
            "例如：浏览器 / 图像 / 语音 / 工作流 / 子agent / 知识库 / 记忆。"
        )
    else:
        note = (
            "以下工具已加入本会话的激活列表，**从下一轮开始可调用**。"
            "OpenAI function-calling 只允许调用本轮已声明的工具，"
            "所以**本轮不要直接调用它们** —— 请先把发现告知用户，下一轮再发起调用。"
        )
    return {
        "activated": names,
        "matches": hits,
        "already_active": sorted(already),
        "total_available": len(visible),
        "note": note,
    }


registry.register(
    name=TOOL_SEARCH_NAME,
    description=(
        "Discover and activate additional tools on demand. Only a small core set of "
        "tools is exposed by default; the rest (browser automation, image generation, "
        "vision, speech, workflows, graphs, background jobs, knowledge base, …) must be "
        "found through this tool first. Pass a natural-language query or keywords "
        "(Chinese is supported, e.g. '浏览器', '生成图片', '跑工作流'), or leave it empty "
        "to list everything available. Matched tools become callable from the NEXT turn."
    ),
    parameters={
        "type": "object",
        "properties": {
            "query": {
                "type": "string",
                "description": "What you want to do, e.g. 'take a screenshot of a page', '浏览器', '生成图片'. Empty = list all.",
            },
            "limit": {
                "type": "integer",
                "description": "Max tools to activate (default 8, max 20)",
                "default": 8,
            },
        },
        "required": [],
    },
    handler=tool_search,
)
