import os as _os

if _os.environ.get("CHIRON_TOOLS_SKIP_REGISTRY") == "1":
    __all__: list[str] = []
else:
    import app.tools.archive  # noqa: F401 — read_archive（按 messages.id 长期召回原文）
    import app.tools.ask_user  # noqa: F401 — ask_user（占位 handler，真逻辑在 runtime）
    import app.tools.best_of_n  # noqa: F401 — 差距D：多候选 + judge 选优
    import app.tools.browser  # noqa: F401
    import app.tools.compact  # noqa: F401 — compact_conversation（模型主动整理上下文）
    import app.tools.computer  # noqa: F401 — Windows UIA 桌面控制
    import app.tools.core  # noqa: F401
    import app.tools.edit_file  # noqa: F401
    import app.tools.fs_tools  # noqa: F401 — ls（列目录）
    import app.tools.git_tools  # noqa: F401
    import app.tools.glob_tools  # noqa: F401
    import app.tools.jobs  # noqa: F401
    import app.tools.kb  # noqa: F401
    import app.tools.lsp  # noqa: F401 — G23：lsp_definition / lsp_diagnostics（常驻语言服务器）
    import app.tools.media  # noqa: F401
    import app.tools.memory  # noqa: F401
    import app.tools.pm  # noqa: F401
    import app.tools.replace_tool  # noqa: F401 — replace_in_files（跨文件查找替换）
    import app.tools.run_code  # noqa: F401
    import app.tools.skill  # noqa: F401
    import app.tools.subagent  # noqa: F401
    import app.tools.subagent_list  # noqa: F401 — list_subagent_runs（主 Agent 主动感知）
    import app.tools.subagent_rerun  # noqa: F401 — rerun_subagent（重跑已结束的子 Agent）
    import app.tools.subagent_result  # noqa: F401 — read_subagent_result
    import app.tools.subagent_resume  # noqa: F401 — resume_subagent（R5(b)：带步骤继续 / 分叉）
    import app.tools.terminal  # noqa: F401
    import app.tools.todo  # noqa: F401 — todo_write（任务清单 / 共享看板）
    import app.tools.tool_result  # noqa: F401 — 取回被结构摘要替换的工具结果原文
    import app.tools.tool_search  # noqa: F401 — 按需激活入口（Token Economy）
    import app.tools.use_capability  # noqa: F401 — P7：外部能力代理（MCP / 插件只经它进入）
    import app.tools.video  # noqa: F401 — video_analyze（抽帧 + 多模态描述）
    import app.tools.web  # noqa: F401 — web_search / web_fetch
    from app.tools.client import SystemToolClient
    from app.tools.discovery import ToolDiscovery
    from app.tools.registry import ToolRegistry, registry

    __all__ = ["SystemToolClient", "ToolDiscovery", "ToolRegistry", "registry"]
