package agent

import (
	"fmt"
	"strings"
)

// run_code 嵌套调用的作用域常量。对应 nested_scope.py:7-9。
const (
	// ScopeContextKey 是「本轮可用能力」的上下文键。
	ScopeContextKey = "run_code_capabilities"
	// GrantContextKey 是「逐个授权」的上下文键。
	GrantContextKey = "run_code_grants"
)

// RunCodeCapabilities 是 run_code 里可以调用的工具白名单。
//
// 对应 RUN_CODE_CAPABILITIES。**31 个工具，全部是读或安全写**：
// 删除、外部请求、子代理、媒体、交互类都被排除在外。
var RunCodeCapabilities = []string{
	// 读写文件
	"read_file",
	"write_file",
	"edit_file",
	"replace_in_files",
	"read_image",
	"read_archive",
	"file_analyzer",
	"outline_file",
	// 检索
	"ls",
	"glob_files",
	"grep_files",
	"search_files",
	// 读取结果
	"read_tool_result",
	"read_subagent_result",
	"list_subagent_runs",
	"job_output",
	// 命令与 git
	"shell_exec",
	"git_status",
	"git_diff",
	"git_log",
	"git_branch",
	"git_commit",
	// 对话与知识
	"compact_conversation",
	"kb_list",
	"kb_search",
	"memory_search",
	"recall",
	"remember",
	// 任务与技能
	"todo_write",
	"skill_list",
	"skill_discover",
}

// ExcludedFamiliesNote 说明被排除的工具族。
//
// 对应 _EXCLUDED_FAMILIES_NOTE。**这份说明是给人看的**：
// 模型问「为什么不能用 web_fetch」时，答案就在这里。
const ExcludedFamiliesNote = "delete_file/forget/job_kill, web_fetch/web_search/browser_*, " +
	"use_capability/mcp_*/, subagent/rerun_subagent/resume_subagent/best_of_n, " +
	"skill_run/skill_install/skill_generate, persistent_shell/execute_python/run_code, " +
	"media_*, ask_user, tool_search, workflow/PRD tools"

// runCodeCapabilitySet 是白名单的集合形态（便于交集运算）。
var runCodeCapabilitySet = func() map[string]struct{} {
	out := make(map[string]struct{}, len(RunCodeCapabilities))
	for _, name := range RunCodeCapabilities {
		out[name] = struct{}{}
	}
	return out
}()

// ContextNameSet 从上下文值里取名字集合。
//
// 对应 _context_names。非切片/集合形态返回 nil（表示「没有收窄」）。
// **nil 与空集合意义不同**：nil 是不收窄，空集合是收窄到没有。
func ContextNameSet(raw any) map[string]struct{} {
	if raw == nil {
		return nil
	}

	var items []string
	switch typed := raw.(type) {
	case []string:
		items = typed
	case []any:
		items = make([]string, 0, len(typed))
		for _, item := range typed {
			items = append(items, fmt.Sprint(item))
		}
	case map[string]struct{}:
		out := make(map[string]struct{}, len(typed))
		for name := range typed {
			if trimmed := strings.TrimSpace(name); trimmed != "" {
				out[trimmed] = struct{}{}
			}
		}
		return out
	default:
		return nil
	}

	out := make(map[string]struct{}, len(items))
	for _, item := range items {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			out[trimmed] = struct{}{}
		}
	}
	return out
}

// ScopedToolNames 返回 run_code 实际可用的工具名集合。
//
// 对应 scoped_tool_names。**三重收窄**：
//
//  1. 白名单（RunCodeCapabilities）
//  2. 当前实际注册的工具（available）
//  3. 上下文指定的本轮收窄集合（narrowed，可能为 nil）
//
// 第 1 与第 2 的交集是必需的：白名单里有但没注册的工具调用会失败，
// 提前剔掉能让错误信息更准确。
func ScopedToolNames(available []string, narrowed map[string]struct{}) []string {
	// 没有 available 时用白名单本身
	availableSet := make(map[string]struct{}, len(available))
	if available == nil {
		for name := range runCodeCapabilitySet {
			availableSet[name] = struct{}{}
		}
	} else {
		for _, name := range available {
			availableSet[name] = struct{}{}
		}
	}

	out := make([]string, 0, len(runCodeCapabilitySet))
	for name := range runCodeCapabilitySet {
		if _, registered := availableSet[name]; !registered {
			continue
		}
		if narrowed != nil {
			if _, allowed := narrowed[name]; !allowed {
				continue
			}
		}
		out = append(out, name)
	}
	return out
}

// ScopedToolSet 返回集合形态。
func ScopedToolSet(available []string, narrowed map[string]struct{}) map[string]struct{} {
	names := ScopedToolNames(available, narrowed)
	out := make(map[string]struct{}, len(names))
	for _, name := range names {
		out[name] = struct{}{}
	}
	return out
}

// LevelResolver 解析工具的操作等级。
//
// 注入而不是直接调用 ToolLevel：让这一层可以在没有完整
// 策略表的情况下测试「解析失败要 fail-closed」的行为。
type LevelResolver func(toolName string, args map[string]any) (string, error)

// LevelDenial 检查等级是否需要逐个授权。
//
// 对应 _level_denial。两处判断：
//
//  1. **分级失败 → 拒绝**（fail-closed）：拿不到等级说明策略表有问题，
//     这时放行等于绕过所有限制
//  2. 等级是 delete/external 且不在授权名单里 → 拒绝
//
// 返回空串表示无需额外授权。
func LevelDenial(name string, args map[string]any, grants map[string]struct{}, resolve LevelResolver) string {
	if resolve == nil {
		resolve = func(toolName string, toolArgs map[string]any) (string, error) {
			return ToolLevel(toolName, toolArgs), nil
		}
	}

	level, err := resolve(name, args)
	if err != nil {
		return fmt.Sprintf(
			"nested call to '%s' cannot be leveled; refusing (fail-closed)", name)
	}
	if level != LevelDelete && level != LevelExternal {
		return ""
	}

	if grants != nil {
		if _, granted := grants[name]; granted {
			return ""
		}
	}

	return fmt.Sprintf(
		"nested call to '%s' requires per-tool authorization (level=%s); "+
			"run_code does not inherit the outer approval", name, level)
}

// AuthorizeNestedCall 判断一次嵌套调用是否被允许。
//
// 对应 authorize_nested_call。返回空串表示允许，否则返回拒绝原因。
//
// **两道门**：
//  1. 必须在作用域内
//  2. 分级为 delete/external 时要单独授权
//
// 第 2 门的核心语义：**run_code 不继承外层的审批**。
// 外层用户批准了「执行这段代码」，不等于批准了这段代码里
// 调用的每一个删除操作。
func AuthorizeNestedCall(name string, args map[string]any, scope map[string]struct{}, grants map[string]struct{}, resolve LevelResolver) string {
	if scope == nil {
		scope = ScopedToolSet(nil, nil)
	}

	if _, allowed := scope[name]; !allowed {
		return fmt.Sprintf(
			"tool '%s' is outside the run_code capability scope "+
				"(%d scoped capabilities available)", name, len(scope))
	}

	return LevelDenial(name, args, grants, resolve)
}

// DescribeScope 返回作用域的一行描述。
func DescribeScope(scope map[string]struct{}) string {
	if len(scope) == 0 {
		return "run_code scope is empty"
	}
	names := make([]string, 0, len(scope))
	for name := range scope {
		names = append(names, name)
	}
	return fmt.Sprintf("run_code scope: %d capabilities (%s)",
		len(scope), strings.Join(names[:min(5, len(names))], ", "))
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
