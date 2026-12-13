package tools

import "sort"

// 工具路由：把"目录里声明了什么"与"执行器真的能跑什么"对齐。
//
// 背景：目录是从 Python 侧 AST 生成的，里面仍有引擎退场后留下的工具
// （speech_to_text、browser_*、skill_* …）。如果把这些声明原样发给模型，
// 模型会认真调用它们，然后拿到 `tool not implemented in Go`——既浪费一轮，
// 又会让它以为环境坏了。
//
// 这里给出**唯一的可路由判据**，声明列表与模式表都以它为准。

// toolAliases 是兼容名 → 规范名。
//
// 为什么需要别名：模型与模式表沿用了旧名字（shell_exec/search_files），
// 而执行器按 Python 侧的规范名实现（execute_command/glob_files）。
// 参数形状一致，因此可以在入口处直接归一化，而不是让调用失败。
var toolAliases = map[string]string{
	"shell_exec":   "execute_command",
	"search_files": "glob_files",
	"task":         "subagent",
}

// executorToolNames 是 Go 执行器 `Execute` 真正实现的名字（规范名）。
//
// 新增工具时**必须同时**改这里与 executor.go 的 switch；测试会检查
// 两边一致（见 routing_test.go）。
var executorToolNames = []string{
	"ls",
	"read_file",
	"write_file",
	"edit_file",
	"delete_file",
	"glob_files",
	"grep_files",
	"execute_command",
	"run_in_background",
	"job_output",
	"job_kill",
	"job_list",
	"todo_write",
	"computer_read",
	"computer_act",
	"web_search",
	"web_fetch",
	"git_status",
	"git_diff",
	"git_log",
	"git_commit",
	"git_branch",
	// P8：会话 / 上下文
	"ask_user",
	"best_of_n",
	"compact_conversation",
	"read_tool_result",
	"read_archive",
	// 子代理生命周期
	"list_subagent_runs",
	"read_subagent_result",
	"rerun_subagent",
	"resume_subagent",
	// 记忆 / 知识库
	"remember",
	"recall",
	"forget",
	"memory_search",
	"kb_list",
	"kb_search",
	// 技能
	"skill_discover",
	"skill_list",
	"skill_run",
	"skill_install",
	"skill_generate",
	// 代码 / 文件增强
	"execute_python",
	"run_code",
	"replace_in_files",
	"outline_file",
	"persistent_shell",
	// 媒体 / 多模态
	"read_image",
	"file_analyzer",
	"media_create",
	"vision_analyze",
	"image_generate",
	"speech_to_text",
	"text_to_speech",
	"video_analyze",
	// 工作流
	"prd_generate",
	"task_decompose",
	"tech_design",
	"requirement_validate",
	// 工具发现 / 能力
	"tool_search",
	"use_capability",
	// 显式阻塞：由循环识别并终止，不需要第二轮模型调用。
	"report_blocked",
}

var executorToolSet = func() map[string]struct{} {
	out := make(map[string]struct{}, len(executorToolNames))
	for _, name := range executorToolNames {
		out[name] = struct{}{}
	}
	return out
}()

// CanonicalToolName 把兼容名归一成执行器使用的名字。
func CanonicalToolName(name string) string {
	if canonical, ok := toolAliases[name]; ok {
		return canonical
	}
	return name
}

// ExecutorToolNames 返回执行器实现的名字（排序副本）。
func ExecutorToolNames() []string {
	out := make([]string, len(executorToolNames))
	copy(out, executorToolNames)
	sort.Strings(out)
	return out
}

// IsExecutorTool 判断执行器是否实现该名字（接受兼容名）。
func IsExecutorTool(name string) bool {
	_, ok := executorToolSet[CanonicalToolName(name)]
	return ok
}

// IsRoutableTool 判断一次工具调用是否能在本地循环里被处理。
//
// `subagent` 由 llm.DelegatingToolRunner 在进入执行器之前拦截，
// 所以它不在 executorToolNames 里，但仍算可路由。
func IsRoutableTool(name string) bool {
	return IsExecutorTool(name) || CanonicalToolName(name) == "subagent"
}

// RoutableToolDefs 过滤目录，只保留可路由的工具声明。
func RoutableToolDefs(defs []ToolDef) []ToolDef {
	out := make([]ToolDef, 0, len(defs))
	for _, def := range defs {
		if IsRoutableTool(def.Name) {
			out = append(out, def)
		}
	}
	return out
}

// RoutableToolNames 返回可路由的目录名（排序）。
//
// 注意返回的是**目录里的名字**（例如 shell_exec），不是规范名——
// 模型看到的与目录一致，执行器在入口处归一化。
func RoutableToolNames() []string {
	defs, err := Catalog()
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(defs))
	for _, def := range defs {
		if IsRoutableTool(def.Name) {
			out = append(out, def.Name)
		}
	}
	sort.Strings(out)
	return out
}
