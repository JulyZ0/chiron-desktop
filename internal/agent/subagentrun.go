package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// 子代理委派：在同一个进程里跑一个**受限的嵌套循环**。
//
// 与 Python `tools/subagent.py` 的对应关系：
//
//	校验      → `ValidateDelegation`（已存在：任务非空 / 有运行时 / 深度 / target 冲突）
//	轮数上限  → `ClampSubagentMaxTurns`（已存在）
//	执行      → 本文件的 `RunSubagent`（嵌套 RunLoop）
//
// 刻意**不支持**的部分（明确报错，不假装）：
//
//	background 后台委派：需要独立的运行注册、结果存储与进度查询三条链路，
//	  现在硬做只能得到一个"卡住的会话"。`run_in_background=true` 会返回明确错误。
//	target=<专家>：专家名单与提示词注入在引擎侧维护，Go 侧还没有等价数据源。

// SubagentSpec 是一次委派的输入。
type SubagentSpec struct {
	// Task 是交给子代理的任务描述。
	Task string
	// MaxTurns 是子代理的轮数（会被 ClampSubagentMaxTurns 收敛）。
	MaxTurns int
	// Depth 是当前委派深度（父层传入）。
	Depth int
	// RunInBackground 目前必须为 false。
	RunInBackground bool
	// Target 目前必须为空。
	Target string
	// Chat / Runner 是子代理使用的模型与工具。
	Chat   ChatTurnFunc
	Runner ToolRunner
}

// SubagentOutcome 是一次委派的结果。
type SubagentOutcome struct {
	Content    string
	Turns      int
	ToolCalls  int
	StopReason string
	MaxTurns   int
	Depth      int
}

// Dict 转成工具结果形状。
func (o SubagentOutcome) Dict() map[string]any {
	return map[string]any{
		"ok":          o.StopReason == StopCompleted,
		"summary":     o.Content,
		"turns":       o.Turns,
		"tool_calls":  o.ToolCalls,
		"stop_reason": o.StopReason,
		"max_turns":   o.MaxTurns,
		"depth":       o.Depth,
	}
}

// 子代理委派的拒绝原因。
var (
	// ErrSubagentBackgroundUnsupported 表示后台委派不可用。
	ErrSubagentBackgroundUnsupported = errors.New(
		"background delegation is not available in the Go runtime; " +
			"call again with run_in_background=false")
	// ErrSubagentTargetUnsupported 表示专家 target 不可用。
	ErrSubagentTargetUnsupported = errors.New(
		"expert target is not available in the Go runtime; omit target")
)

// RunSubagent 跑一个嵌套的受限循环。
func RunSubagent(ctx context.Context, spec SubagentSpec) (SubagentOutcome, error) {
	outcome := SubagentOutcome{Depth: spec.Depth}

	// 顺序与 ValidateDelegation 一致：任务 → 运行时 → 深度 → target 冲突。
	delegation := ValidateDelegation(spec.Task, spec.Chat != nil && spec.Runner != nil,
		spec.Depth, spec.Target, spec.RunInBackground)
	if delegation != nil {
		return outcome, errors.New(delegation.Message)
	}
	if spec.RunInBackground {
		return outcome, ErrSubagentBackgroundUnsupported
	}
	if strings.TrimSpace(spec.Target) != "" {
		return outcome, ErrSubagentTargetUnsupported
	}

	outcome.MaxTurns = ClampSubagentMaxTurns(spec.MaxTurns)

	result := RunLoop(ctx, spec.Chat, spec.Runner, LoopOptions{
		Messages: []map[string]any{
			{"role": "user", "content": strings.TrimSpace(spec.Task)},
		},
		MaxTurns: outcome.MaxTurns,
		// 子代理**不挂审批与检查点**：审批交互需要人，子代理是后台执行单元；
		// 检查点由父层在破坏性工具前统一拍，重复拍会淹没用户。
	})
	outcome.Content = result.Content
	outcome.Turns = result.Turns
	outcome.ToolCalls = result.ToolCalls
	outcome.StopReason = result.StopReason
	if result.Err != nil {
		return outcome, fmt.Errorf("subagent failed: %w", result.Err)
	}
	if result.StopReason != StopCompleted {
		// 非正常结束也要把结果带回去（父层据此决定是否重试）。
		return outcome, fmt.Errorf("subagent stopped early: %s", result.StopReason)
	}
	return outcome, nil
}
