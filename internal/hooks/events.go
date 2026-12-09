// Package hooks 实现部署级生命周期钩子。
//
// 这是从 python-engine/app/hooks/ 迁移过来的。当前含纯逻辑：
// 事件定义、上下文构造、上下文注入的提取与渲染、审计摘要。
// 钩子的实际执行（Python 子进程、命令、webhook）需要真实 I/O，
// 尚未迁移。
package hooks

import (
	"fmt"
	"sort"
	"strings"
)

// 钩子事件名。对应 hooks/events.py:5-12。
//
// 这些字符串是**对外的契约**：部署方在 JSON 配置里按名字挂
// 钩子，改动任何一个都会让已有配置静默失效。
const (
	HookEventSessionStart      = "SessionStart"
	HookEventUserPromptSubmit  = "UserPromptSubmit"
	HookEventPreToolUse        = "PreToolUse"
	HookEventPostToolUse       = "PostToolUse"
	HookEventPostToolUseFailed = "PostToolUseFailure"
	HookEventStop              = "Stop"
	HookEventSubagentStart     = "SubagentStart"
	HookEventSubagentStop      = "SubagentStop"
)

// HookAllEvents 是全部事件。
var HookAllEvents = map[string]struct{}{
	HookEventSessionStart: {}, HookEventUserPromptSubmit: {},
	HookEventPreToolUse: {}, HookEventPostToolUse: {},
	HookEventPostToolUseFailed: {}, HookEventStop: {},
	HookEventSubagentStart: {}, HookEventSubagentStop: {},
}

// HookBlockingEvents 是**能拦下操作**的事件。
//
// **只有两个**：工具调用之前、用户提交之后。钩子的返回值在这
// 两个点上能阻止流程继续——这是钩子系统最危险的能力，所以
// 只有这两个事件允许。
//
// `PostToolUse` 不能拦：那时副作用已经发生了。
var HookBlockingEvents = map[string]struct{}{
	HookEventPreToolUse: {}, HookEventUserPromptSubmit: {},
}

// HookMatcherEvents 是支持 matcher 的事件。
//
// **三个工具事件**。matcher 用来按工具名筛选，所以它只在
// 有工具名的事件上有意义。在 `SessionStart` 上写 matcher 是
// 配置错误——它永远不会匹配。
var HookMatcherEvents = map[string]struct{}{
	HookEventPreToolUse: {}, HookEventPostToolUse: {},
	HookEventPostToolUseFailed: {},
}

// HookMatcherSubjectField 是 matcher 匹配的对象字段名。
const HookMatcherSubjectField = "tool_name"

// IsKnownHookEvent 判断事件名是否合法。
func IsKnownHookEvent(event string) bool {
	_, known := HookAllEvents[event]
	return known
}

// IsBlockingHookEvent 判断事件是否允许拦截。
func IsBlockingHookEvent(event string) bool {
	_, blocking := HookBlockingEvents[event]
	return blocking
}

// MatcherApplies 判断一个事件是否支持 matcher。
func MatcherApplies(event string) bool {
	_, applies := HookMatcherEvents[event]
	return applies
}

// HookContextInput 是构造钩子上下文需要的输入。
type HookContextInput struct {
	Event     string
	SessionID string
	TenantID  int64
	UserID    string
	ToolName  string
	// ToolArguments 为 nil 表示不包含该字段。
	ToolArguments any
	// ToolResult 为 nil 表示不包含该字段。
	ToolResult any
	// Extra 是额外字段，**最后合并，可覆盖前面的**。
	Extra map[string]any
}

// BuildHookContext 构造传给钩子的上下文对象。
//
// 对应 `build_context`。**五处条件字段**：
//
//	event / session_id / tenant_id / user_id  总是有
//	tool_name                                 非空才有
//	tool_arguments                            非 nil 才有
//	tool_result                               非 nil 才有
//	extra                                     非空才合并
//
// `tool_arguments` / `tool_result` 用 **nil 判定**而不是空判定：
// 一个空参数对象 `{}` 与「没有参数」是两回事，前者对钩子
// 有意义。
//
// **`ok` 只在有 `tool_result` 时出现**，判据是「结果不是带
// 非空 `error` 键的字典」。非字典的结果一律算成功——宽松判定，
// 因为只有明确的错误标记才该让钩子看到失败。
//
// `extra` 最后合并，**可以覆盖前面任何字段**。这是源实现的
// 顺序语义，虽然看起来危险，但它是调用方显式覆盖的唯一途径。
func BuildHookContext(input HookContextInput) map[string]any {
	context := map[string]any{
		"event":      input.Event,
		"session_id": input.SessionID,
		"tenant_id":  input.TenantID,
		"user_id":    input.UserID,
	}

	if input.ToolName != "" {
		context["tool_name"] = input.ToolName
	}
	if input.ToolArguments != nil {
		context["tool_arguments"] = input.ToolArguments
	}
	if input.ToolResult != nil {
		context["tool_result"] = input.ToolResult
		context["ok"] = !hookResultHasError(input.ToolResult)
	}
	for key, value := range input.Extra {
		context[key] = value
	}
	return context
}

// hookResultHasError 判断一个工具结果是否带失败标记。
//
// 对应 `isinstance(tool_result, dict) and bool(tool_result.get("error"))`。
//
// **三层判定**：必须是字典 → 必须有 `error` 键 → 值必须为真。
// `"error": ""` 与 `"error": false` 都算成功（空值不是错误）。
func hookResultHasError(result any) bool {
	dict, ok := result.(map[string]any)
	if !ok {
		return false
	}
	raw, exists := dict["error"]
	if !exists {
		return false
	}
	return hookTruthy(raw)
}

// hookTruthy 按 Python 的真值规则判断。
//
// 与 Go 的零值不同：空字符串、空切片、0 在 Python 里都是假。
func hookTruthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	case []any:
		return len(typed) > 0
	case map[string]any:
		return len(typed) > 0
	default:
		return true
	}
}

// DescribeHookEvents 返回事件集合规模的一行描述。
func DescribeHookEvents() string {
	return fmt.Sprintf("hook events: %d total, %d blocking, %d matchable",
		len(HookAllEvents), len(HookBlockingEvents), len(HookMatcherEvents))
}

// DescribeHookContext 返回上下文的一行描述。
//
// **只报字段名，不报值**：上下文里可能有工具参数与结果，
// 那些是用户数据。
func DescribeHookContext(context map[string]any) string {
	keys := make([]string, 0, len(context))
	for key := range context {
		keys = append(keys, key)
	}
	// **排序让输出稳定**
	sort.Strings(keys)
	return fmt.Sprintf("hook context: %d fields [%s]", len(keys), strings.Join(keys, ", "))
}
