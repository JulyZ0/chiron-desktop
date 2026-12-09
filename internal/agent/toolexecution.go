package agent

import (
	"encoding/json"
	"fmt"
	"strings"
)

// SubagentToolName 是委派工具名。对应 SUBAGENT_TOOL。
const SubagentToolName = "subagent"

// ToolRecoveryReasonMaxChars 是恢复记录里失败原因的截断长度。
//
// 200：与 hooks 审计一致。原因是为了让模型看懂哪里错了，
// 不是留完整堆栈。
const ToolRecoveryReasonMaxChars = 200

// TruncationHintWriteFile 是 write_file 被截断后的指引。
//
// **核心是「别再发一遍」+ 具体的替代做法**。
// 模型被截断后的第一反应是重发同样内容，那必然再被截断。
const TruncationHintWriteFile = "Do NOT resend the same content — it exceeds the output budget " +
	"and will be truncated again. Split the file: send the first chunk with " +
	"`write_file(path, content)` and each remaining chunk with " +
	"`write_file(path, content, append=true)`."

// TruncationHintEditFile 是 edit_file 被截断后的指引。
const TruncationHintEditFile = "Do NOT resend the same edit — it exceeds the output budget. " +
	"Split it into several smaller `edit_file` calls, each replacing a smaller unique " +
	"snippet, or write the file in chunks via `write_file(..., append=true)`."

// TruncationHintTodoWrite 是 todo_write 被截断后的指引。
const TruncationHintTodoWrite = "Do NOT resend the same list. Keep the checklist short " +
	"(one line per item) and send fewer items per call."

// TruncationHintDefault 是其他工具被截断后的通用指引。
const TruncationHintDefault = "Do NOT resend the same call — it exceeds the output budget " +
	"and will be truncated again. Reduce the payload (smaller chunk, narrower scope), " +
	"or split the work into several smaller calls."

// TruncationRecoveryHint 返回被截断工具的恢复指引。
//
// 对应 _truncation_recovery_hint。**四个分支，按工具分**：
// 不同工具的分块方式完全不同——写文件是 append，
// 编辑是拆小片段，待办是减少条目。
//
// 给通用建议而不给具体做法的话，模型只会再发一遍。
func TruncationRecoveryHint(toolName string) string {
	switch toolName {
	case "write_file":
		return TruncationHintWriteFile
	case "edit_file":
		return TruncationHintEditFile
	case "todo_write":
		return TruncationHintTodoWrite
	default:
		return TruncationHintDefault
	}
}

// InvalidToolArgumentsMessage 构造参数非法 JSON 的拒绝消息。
//
// 对应 guarded_execute_tool 里的分支。**「可能被 max_tokens 截断」
// 要写出来**：它是模型能理解的因果，也是它能自我纠正的线索。
func InvalidToolArgumentsMessage(toolName string) string {
	return fmt.Sprintf(
		"Tool '%s' arguments are not valid JSON (possibly truncated by max_tokens); "+
			"not executed. %s",
		toolName, TruncationRecoveryHint(toolName))
}

// ParseToolArguments 解析工具调用参数。
//
// 对应 `json.loads(arguments) if isinstance(arguments, str) else arguments`。
//
// **解析失败时拒绝执行**，而不是退回空参数：空参数会让许多
// 工具「成功地做错事」——比如 `write_file` 拿不到 content 就写空文件。
func ParseToolArguments(raw any) (map[string]any, bool) {
	if raw == nil {
		return map[string]any{}, true
	}

	if text, isString := raw.(string); isString {
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			return map[string]any{}, true
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
			return nil, false
		}
		if parsed == nil {
			return map[string]any{}, true
		}
		return parsed, true
	}

	if object, isObject := raw.(map[string]any); isObject {
		if object == nil {
			return map[string]any{}, true
		}
		return object, true
	}

	// 其他形态（数组、数字）不是合法参数
	return nil, false
}

// RecordToolRecovery 把一次工具结果记进恢复状态。
//
// 对应 _record_recovery。**只有字典里非空的 `error` 才算失败**：
// 其他形态按成功处理——与 hooks 的 `ok` 推导同一口径。
//
// 失败时记录指纹、等级与原因；成功时清空状态。
func RecordToolRecovery(state *RecoveryState, toolName, level string,
	args map[string]any, result any) {

	if state == nil {
		return
	}

	if errText, failed := toolResultError(result); failed {
		state.RecordFailure(Failure{
			Fingerprint: RecoveryFingerprint(toolName, args),
			ToolName:    toolName,
			Level:       level,
			Reason:      truncateRunes(errText, ToolRecoveryReasonMaxChars),
		})
		return
	}

	state.RecordSuccess()
}

// toolResultError 从结果里取错误文本。
func toolResultError(result any) (string, bool) {
	object, isObject := result.(map[string]any)
	if !isObject {
		return "", false
	}
	rawValue, exists := object["error"]
	if !exists || rawValue == nil {
		return "", false
	}
	text := stringValue(rawValue)
	if text == "" {
		return "", false
	}
	return text, true
}

// ---------- broker 授权 ----------

// BrokerUnavailableMessage 构造授权服务不可用的拒绝消息。
//
// 对应 `authorization service unavailable ({exc})`。
// **不可用时拒绝而不是放行**：这条路径只对需要二次检查的工具走，
// 放行等于绕过服务端策略。
const BrokerUnavailableTemplate = "Tool '%s' was NOT executed: " +
	"authorization service unavailable (%s)"

// BrokerDeniedTemplate 构造服务端策略拒绝的消息。
const BrokerDeniedTemplate = "Tool '%s' denied by server policy: %s"

// BrokerDefaultDenyReason 是 broker 没给理由时的兜底。
const BrokerDefaultDenyReason = "not allowed by server policy"

// BrokerUnavailableMessage 构造授权不可用的消息。
func BrokerUnavailableMessage(toolName, detail string) string {
	return fmt.Sprintf(BrokerUnavailableTemplate, toolName, detail)
}

// BrokerDeniedMessage 构造策略拒绝的消息。
func BrokerDeniedMessage(toolName, reason string) string {
	if strings.TrimSpace(reason) == "" {
		reason = BrokerDefaultDenyReason
	}
	return fmt.Sprintf(BrokerDeniedTemplate, toolName, reason)
}

// BrokerAuthorization 是 broker 的授权结果。
type BrokerAuthorization struct {
	// Allowed 表示服务端允许执行。
	Allowed bool
	// Reason 是拒绝理由。
	Reason string
	// RequiresUserApproval 表示服务端要求用户确认。
	RequiresUserApproval bool
	// Enforced 表示这个决定是服务端强制下发的。
	Enforced bool
}

// ApplyBrokerAuthorization 把 broker 决定作用到本地守卫结果上。
//
// 对应 guarded_execute_tool 里 broker 的分支。返回：
//   - (错误消息, true) → 拒绝执行
//   - ("", false)      → 继续，可能已把 allow 收紧为 confirm
//
// **三种作用**：
//  1. 不允许 → 拒绝
//  2. 要求确认 → 把「允许」收紧成「确认」
//  3. 本来就允许 → 不变
//
// 第 2 条是重点：**服务端可以收紧本地守卫的宽松决定，
// 但不能放松。** 只做单向收紧让「本地宽松 + 服务端严格」
// 的组合是安全的。
func ApplyBrokerAuthorization(toolName string, localAction string,
	auth BrokerAuthorization) (newAction string, errMessage string, denied bool) {

	if !auth.Allowed {
		return localAction, BrokerDeniedMessage(toolName, auth.Reason), true
	}

	if auth.RequiresUserApproval && localAction == "allow" {
		return "confirm", "", false
	}

	if auth.RequiresUserApproval {
		// 已经是 confirm 或更严格，保持原样
		return localAction, "", false
	}

	return localAction, "", false
}

// BrokerTightened 判断 broker 是否把决定收紧了。
func BrokerTightened(localAction, newAction string) bool {
	return localAction == "allow" && newAction == "confirm"
}

// DescribeToolRecovery 返回恢复状态的一行描述。
func DescribeToolRecovery(state *RecoveryState) string {
	if state == nil || state.LastFailure == nil {
		return "tool recovery: no active failure"
	}
	return fmt.Sprintf("tool recovery: last failure on %s (%s), retries used %d",
		state.LastFailure.ToolName, state.LastFailure.Level, state.RetriesUsed)
}
