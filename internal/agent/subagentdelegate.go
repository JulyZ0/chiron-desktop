package agent

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// 委派的常量。对应 tools/subagent.py:24-27。
const (
	// SubagentMaxTurnsCap 是子代理的轮数硬上限。
	//
	// 10：子代理是「做一件具体的事」，轮数再多说明任务
	// 该被拆开而不是加大预算。
	SubagentMaxTurnsCap = 10
	// SubagentMaxDepth 是委派的最大嵌套深度。
	//
	// 3：更深的调用链难以追踪，失败也无法归因到具体一层。
	SubagentMaxDepth = 3
	// SubagentDefaultSyncSeconds 是同步委派的默认墙钟上限。
	//
	// 300 秒：同步委派会阻塞调用方，5 分钟是「还能等」的上限。
	SubagentDefaultSyncSeconds = 300
	// SubagentSyncSecondsEnv 是覆盖默认值的环境变量名。
	SubagentSyncSecondsEnv = "SUBAGENT_SYNC_MAX_SECONDS"
	// SubagentDefaultMaxTurns 是默认轮数。
	SubagentDefaultMaxTurns = 5
)

// SubagentDepthExceededGuidance 是深度超限的指引。
//
// **给出可执行的替代方案**：只说「不能再派」会让模型反复重试，
// 告诉它「直接自己做」才有用。
const SubagentDepthExceededGuidance = "已达委派深度上限（max %d），不要再派 subagent。" +
	"直接自己完成；确实需要拆分时，先把可独立执行的部分做完再汇总。"

// SubagentTargetBackgroundError 是 target 与后台运行冲突的错误。
const SubagentTargetBackgroundError = "target=... supports synchronous delegation only; " +
	"for a background run use profile=<ref> (or omit both)"

// SubagentNoRuntimeError 表示缺少 agent 运行时。
const SubagentNoRuntimeError = "subagent requires an active agent runtime"

// SubagentTaskRequiredError 表示任务为空。
const SubagentTaskRequiredError = "task is required"

// SubagentDelegationError 是一次委派被拒。
type SubagentDelegationError struct {
	// Message 是错误消息。
	Message string
	// Delegated 表示是否已委派（拒绝时恒为 false）。
	Delegated bool
	// Guidance 是替代方案（可选）。
	Guidance string
}

// Dict 转成对外字典。
func (e SubagentDelegationError) Dict() map[string]any {
	out := map[string]any{
		"error":     e.Message,
		"delegated": false,
	}
	if e.Guidance != "" {
		out["guidance"] = e.Guidance
	}
	return out
}

// ValidateDelegation 校验委派的四道前置条件。
//
// 对应 subagent() 开头的四道检查。返回 nil 表示可以委派。
//
// **顺序不可换**：
//  1. 任务非空
//  2. 有运行时（gateway）
//  3. **深度未超限**
//  4. target 与后台运行不冲突
//
// 第 3 条给出 guidance 而不是纯报错：模型需要知道
// 「那我现在该做什么」。
func ValidateDelegation(task string, hasGateway bool, depth int,
	target string, runInBackground bool) *SubagentDelegationError {

	if strings.TrimSpace(task) == "" {
		return &SubagentDelegationError{Message: SubagentTaskRequiredError}
	}

	if !hasGateway {
		return &SubagentDelegationError{Message: SubagentNoRuntimeError}
	}

	if depth >= SubagentMaxDepth {
		return &SubagentDelegationError{
			Message:  fmt.Sprintf("delegation depth exceeded (max %d)", SubagentMaxDepth),
			Guidance: fmt.Sprintf(SubagentDepthExceededGuidance, SubagentMaxDepth),
		}
	}

	targetSpec := strings.TrimSpace(target)
	if targetSpec != "" && runInBackground {
		return &SubagentDelegationError{Message: SubagentTargetBackgroundError}
	}

	return nil
}

// SubagentSyncSeconds 计算同步委派的墙钟上限。
//
// 对应 _sync_wall_seconds。**分支语义要看清**：
//
//	if run_in_background or max_seconds:
//	    return max_seconds
//
// 也就是说：后台运行、或调用方显式给了上限时，**原样返回**。
// 只有「同步 + 未指定」时才去读环境变量与默认值。
//
// 这个分支的理由：同步委派会阻塞调用方，必须有个上限；
// 后台运行不阻塞，0 表示不限时是正确的。
func SubagentSyncSeconds(runInBackground bool, maxSeconds int) int {
	if runInBackground || maxSeconds != 0 {
		return maxSeconds
	}

	raw := strings.TrimSpace(os.Getenv(SubagentSyncSecondsEnv))
	if raw == "" {
		return SubagentDefaultSyncSeconds
	}

	parsed, err := strconv.Atoi(raw)
	if err != nil {
		return SubagentDefaultSyncSeconds
	}
	if parsed < 0 {
		return 0
	}
	return parsed
}

// ExpertSystemPrompt 从专家列表里取系统提示。
//
// 对应 _expert_system_prompt。**按名字精确匹配**（去空白后比较）：
// 名字拼错时返回空串而不是「最接近的那个」——
// 用错专家的提示比没有提示更危险。
func ExpertSystemPrompt(expert string, experts []map[string]any) string {
	name := strings.TrimSpace(expert)
	if name == "" {
		return ""
	}

	for _, item := range experts {
		if strings.TrimSpace(stringValue(item["name"])) == name {
			return stringValue(item["system_prompt"])
		}
	}
	return ""
}

// EffectiveSubagentMode 归一委派模式。
//
// 与 agent 的模式归一一致（minimal → normal），
// 这里是子代理侧的入口校验。
func EffectiveSubagentMode(mode string) string {
	return NormalizeAgentMode(mode)
}

// ClampSubagentMaxTurns 把轮数夹到 1..10。
//
// 对应 MAX_TURNS_CAP 的用途。**0 或负数取默认值 5**：
// 传 0 的意思是「用默认」，不是「一轮都不跑」。
func ClampSubagentMaxTurns(maxTurns int) int {
	if maxTurns <= 0 {
		return SubagentDefaultMaxTurns
	}
	if maxTurns > SubagentMaxTurnsCap {
		return SubagentMaxTurnsCap
	}
	return maxTurns
}

// DescribeDelegationError 返回拒绝的一行描述。
func DescribeDelegationError(e SubagentDelegationError) string {
	return "delegation refused: " + e.Message
}
