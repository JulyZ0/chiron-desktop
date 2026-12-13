package tools

import "testing"

// TestAllExtendedToolsDeclaredAndRoutable 是 40 个接线工具的端到端守门：
// 每个都必须在 catalog 里声明、能被路由，并且真的出现在发给模型的声明里。
func TestAllExtendedToolsDeclaredAndRoutable(t *testing.T) {
	extended := []string{
		// 会话/上下文
		"ask_user", "compact_conversation", "read_tool_result", "read_archive", "best_of_n",
		// 子代理生命周期
		"list_subagent_runs", "read_subagent_result", "rerun_subagent", "resume_subagent",
		// 记忆/知识库
		"remember", "recall", "forget", "memory_search", "kb_list", "kb_search",
		// 技能
		"skill_discover", "skill_list", "skill_run", "skill_install", "skill_generate",
		// 代码/文件
		"execute_python", "run_code", "replace_in_files", "outline_file", "persistent_shell",
		// 媒体/多模态
		"read_image", "file_analyzer", "media_create", "vision_analyze",
		"speech_to_text", "text_to_speech", "image_generate", "video_analyze",
		// 工作流
		"prd_generate", "task_decompose", "tech_design", "requirement_validate",
		// 工具发现
		"tool_search", "use_capability",
		// 显式阻塞（Go 侧新增，不在 Python 基线里）
		"report_blocked",
	}
	if len(extended) != 40 {
		t.Fatalf("清单应为 40 个，实际 %d", len(extended))
	}

	defs, err := Catalog()
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	declared := make(map[string]bool, len(defs))
	for _, def := range defs {
		declared[def.Name] = true
	}
	exposed, err := ToOpenAITools()
	if err != nil {
		t.Fatalf("ToOpenAITools: %v", err)
	}
	exposedNames := make(map[string]bool, len(exposed))
	for _, tool := range exposed {
		exposedNames[tool.Function.Name] = true
	}

	for _, name := range extended {
		if !declared[name] {
			t.Errorf("%s 未在 catalog 声明", name)
		}
		if !IsRoutableTool(name) {
			t.Errorf("%s 不可路由", name)
		}
		if !exposedNames[name] {
			t.Errorf("%s 未出现在 ToOpenAITools", name)
		}
	}
}
