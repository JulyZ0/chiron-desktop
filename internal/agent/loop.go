package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// 代理循环：调模型 → 执行工具 → 结果回灌 → 继续，直到模型不再要工具。
//
// 这一层**只依赖两个接口**（`ChatTurnFunc` 与 `ToolRunner`），不直接依赖
// `internal/gateway` 或 `internal/tools`：
//
//   - 依赖方向决定：`internal/agent` 被 `internal/api` 与 `internal/tools` 依赖，
//     直接把具体实现拉进来会造成循环（providers ↔ gateway 也是同一类问题）。
//   - 可测性决定：用假模型 + 假工具就能测「多轮 / 工具失败 / 审批拦截 / 循环检测」，
//     不需要起真实 provider。
//
// 与 Python 运行时的对应关系：`app/agent/runtime.py` 的主循环。这里先做**骨架**，
// 尚未接：事件流式推送、上下文压缩、检查点钩子、子代理委派——它们都是
// "在某一轮前后插一段"，接口已经留好位置（`OnTurn`）。

// ChatTurn 是一次模型调用的结果（只保留循环需要的信息）。
type ChatTurn struct {
	Content   string
	ToolCalls []ToolCallRequest
}

// ToolCallRequest 是模型请求调用某个工具。
type ToolCallRequest struct {
	ID        string
	Name      string
	Arguments string
}

// ChatTurnFunc 调一次模型。
type ChatTurnFunc func(ctx context.Context, messages []map[string]any) (ChatTurn, error)

// ToolRunner 执行一个工具。
type ToolRunner interface {
	Run(ctx context.Context, name string, args map[string]any) (map[string]any, error)
}

// Compactor 在每次调用模型前收缩对话历史（上下文压缩）。
//
// 为什么做成接口：压缩要调模型（生成摘要），而 `agent` 包不依赖具体 provider。
// 上层把 `internal/context` 的压缩逻辑包成适配器注入即可。
type Compactor interface {
	// Compact 返回收缩后的消息。`Changed=false` 表示不需要替换。
	Compact(ctx context.Context, messages []map[string]any) HistoryCompact
}

// HistoryCompact 是一次**历史压缩**的结果。
//
// 注意别与包内的 `CompactResult(...)`（工具**结果**裁剪）混淆：
// 那个裁的是单个工具输出，这个压的是一整段对话历史。
type HistoryCompact struct {
	// Messages 是收缩后的消息（Changed=false 时忽略）。
	Messages []map[string]any
	// Changed 表示消息真的被替换过。
	Changed bool
	// Detail 是一行描述（进日志/事件："condense: 12 message(s) -> 800 chars"）。
	Detail string
}

// CheckpointHook 在**破坏性工具执行前**拍一张快照（回滚点）。
//
// 为什么挂在工具前而不是轮次前：一轮里模型可能先读十个文件再写一个，
// 按轮拍会拍出大量"什么都没变"的快照；按工具拍才对准真正的改动点。
type CheckpointHook interface {
	// BeforeMutation 在破坏性工具执行前调用。
	//
	// 返回 error 表示快照失败。**默认不阻断执行**（见 RunLoop 注释）：
	// 磁盘满/DB 抖动时把用户的编辑全拦住，比"这次没有回滚点"更糟。
	BeforeMutation(ctx context.Context, toolName string, args map[string]any) error
}

// MutatingTools 是需要回滚点的工具集合。
//
// 判断标准：**会改变工作区内容**。`execute_command` 也算——它可以 `rm`、
// 可以重定向写文件，从工具名看不出后果，只能一律当作破坏性操作。
var MutatingTools = map[string]struct{}{
	"write_file":      {},
	"edit_file":       {},
	"delete_file":     {},
	"execute_command": {},
}

// IsMutatingTool 判断工具是否会改动工作区。
func IsMutatingTool(name string) bool {
	_, ok := MutatingTools[name]
	return ok
}

// LoopOptions 是一次循环的配置。
type LoopOptions struct {
	// Messages 是起始消息（会被复制，不修改调用方的切片内容语义）。
	Messages []map[string]any
	// MaxTurns 是最大轮数；<=0 用 DefaultMaxTurns。
	MaxTurns int
	// Guard 可选；为空时用默认循环检测。
	Guard *LoopGuard
	// OnTurn 在每轮模型返回后调用（事件推送/日志挂点）；可为空。
	OnTurn func(turn int, chat ChatTurn)
	// ApprovalGate 可选：返回 true 表示该工具调用需要人工审批。
	ApprovalGate func(name string, args map[string]any) bool
	// Approvals 可选：审批交互句柄（由 run registry 提供）。
	Approvals *RunHandle
	// Compactor 可选：每轮调用模型前收缩历史。
	Compactor Compactor
	// OnCompact 在压缩发生后调用（推事件/日志）；可为空。
	OnCompact func(detail string)
	// Checkpoints 可选：破坏性工具执行前拍快照。
	Checkpoints CheckpointHook
	// OnCheckpoint 在快照成功/失败后调用（推事件/日志）；可为空。
	OnCheckpoint func(toolName string, err error)
	// OnToolCall 在工具开始执行前调用（推 `tool_call` 事件）；可为空。
	OnToolCall func(call ToolCallRequest, args map[string]any)
	// OnToolResult 在工具执行后调用（推 `tool_result` 事件）；可为空。
	//
	// `payload` 是回灌给模型的那段文本（与模型看到的一致），`failed` 表示执行出错。
	OnToolResult func(call ToolCallRequest, payload string, failed bool)
}

// LoopResult 是循环的最终结果。
type LoopResult struct {
	Content   string
	Messages  []map[string]any
	Turns     int
	ToolCalls int
	// StopReason 是结束原因：completed / max_turns / loop_detected /
	// approval_rejected / tool_error / cancelled。
	StopReason string
	// Compactions 是本次运行里实际发生的压缩次数。
	Compactions int
	// Checkpoints 是本次运行里成功拍下的快照数。
	Checkpoints int
	Err         error
}

const (
	// StopCompleted 表示模型自然结束。
	StopCompleted = "completed"
	// StopMaxTurns 表示撞上轮数上限。
	StopMaxTurns = "max_turns"
	// StopLoopDetected 表示循环检测命中。
	StopLoopDetected = "loop_detected"
	// StopApprovalRejected 表示用户拒绝了这个工具调用。
	StopApprovalRejected = "approval_rejected"
	// StopToolError 表示工具执行失败且无结果可回灌。
	StopToolError = "tool_error"
	// StopCancelled 表示上下文被取消（用户中止）。
	StopCancelled = "cancelled"
)

// RunLoop 执行代理循环。
//
// 关键语义：
//
//  1. **工具失败也要回灌**。模型看到错误才能改主意；直接中止会把一次可恢复的
//     参数错误变成整轮失败。只有"连错误都没法表达"时才停。
//  2. **审批被拒不算错误**。用户拒绝是正常操作，停止并回 `approval_rejected`，
//     让上层把它当成"用户选择"而不是故障。
//  3. **循环检测命中就停**。模型反复用同样参数调同一个工具时，继续跑只会烧 token。
func RunLoop(ctx context.Context, chat ChatTurnFunc, runner ToolRunner, opts LoopOptions) LoopResult {
	result := LoopResult{Messages: append([]map[string]any{}, opts.Messages...)}
	if chat == nil || runner == nil {
		result.StopReason = StopToolError
		result.Err = errors.New("loop requires chat and tool runner")
		return result
	}

	maxTurns := opts.MaxTurns
	if maxTurns <= 0 {
		maxTurns = DefaultMaxTurns
	}
	guard := opts.Guard
	if guard == nil {
		guard = NewDefaultLoopGuard()
	}

	for turn := 0; turn < maxTurns; turn++ {
		if err := ctx.Err(); err != nil {
			result.StopReason = StopCancelled
			result.Err = err
			return result
		}

		// **压缩在调用模型之前**：压缩本身可能要用一次模型调用（生成摘要），
		// 但那是"为了省 token 而花 token"，必须在主调用之前算清预算。
		if opts.Compactor != nil {
			if compacted := opts.Compactor.Compact(ctx, result.Messages); compacted.Changed {
				result.Compactions++
				result.Messages = compacted.Messages
				if opts.OnCompact != nil {
					opts.OnCompact(compacted.Detail)
				}
			}
		}

		reply, chatErr := chat(ctx, result.Messages)
		result.Turns = turn + 1
		if chatErr != nil {
			// 模型调用失败无法回灌（没有对话轮可追加），只能停。
			result.StopReason = StopToolError
			result.Err = chatErr
			return result
		}
		if opts.OnTurn != nil {
			opts.OnTurn(turn+1, reply)
		}

		// 追加 assistant 轮（含工具调用），让下一轮模型看到自己的决定。
		result.Messages = append(result.Messages, assistantMessage(reply))

		if len(reply.ToolCalls) == 0 {
			result.Content = reply.Content
			result.StopReason = StopCompleted
			return result
		}

		for _, call := range reply.ToolCalls {
			args, ok := ParseToolArguments(call.Arguments)
			if !ok {
				// 参数非法：把错误当成工具结果回灌，模型可以重试。
				// **事件也要发**：UI 上缺一条记录，用户会以为模型没调过这个工具。
				invalid := InvalidToolArgumentsMessage(call.Name)
				if opts.OnToolCall != nil {
					opts.OnToolCall(call, nil)
				}
				if opts.OnToolResult != nil {
					opts.OnToolResult(call, invalid, true)
				}
				result.Messages = append(result.Messages,
					toolMessage(call.ID, invalid))
				result.ToolCalls++
				continue
			}

			if verdict := guard.ObserveCall(call.Name, args); verdict.Hit() {
				if opts.OnToolCall != nil {
					opts.OnToolCall(call, args)
				}
				if opts.OnToolResult != nil {
					opts.OnToolResult(call, DescribeLoopVerdict(verdict), true)
				}
				result.StopReason = StopLoopDetected
				result.Messages = append(result.Messages,
					toolMessage(call.ID, DescribeLoopVerdict(verdict)))
				return result
			}

			if opts.ApprovalGate != nil && opts.ApprovalGate(call.Name, args) {
				decision, approved := awaitApproval(ctx, opts, call)
				if !approved {
					rejected := "tool call rejected by user"
					if opts.OnToolCall != nil {
						opts.OnToolCall(call, args)
					}
					if opts.OnToolResult != nil {
						opts.OnToolResult(call, rejected, true)
					}
					result.StopReason = StopApprovalRejected
					result.Messages = append(result.Messages, toolMessage(call.ID, rejected))
					return result
				}
				if decision.Arguments != nil {
					args = decision.Arguments
				}
			}

			// 快照在审批之后（用户已同意才值得花时间）、执行之前（改动前）。
			// 失败**不阻断**：磁盘满/DB 抖动时把用户的编辑全拦住更糟；
			// 但要通过 OnCheckpoint 把失败明确暴露出去，不能假装拍到了。
			if opts.Checkpoints != nil && IsMutatingTool(call.Name) {
				cpErr := safeBeforeMutation(ctx, opts.Checkpoints, call.Name, args)
				if cpErr == nil {
					result.Checkpoints++
				}
				if opts.OnCheckpoint != nil {
					opts.OnCheckpoint(call.Name, cpErr)
				}
			}

			if opts.OnToolCall != nil {
				opts.OnToolCall(call, args)
			}

			toolResult, runErr := runner.Run(ctx, call.Name, args)
			result.ToolCalls++
			if runErr != nil {
				failure := "tool failed: " + runErr.Error()
				if opts.OnToolResult != nil {
					opts.OnToolResult(call, failure, true)
				}
				result.Messages = append(result.Messages, toolMessage(call.ID, failure))
				continue
			}
			payload := encodeToolResult(toolResult)
			if opts.OnToolResult != nil {
				opts.OnToolResult(call, payload, false)
			}
			if verdict := guard.ObserveResult(toolResult); verdict.Hit() {
				result.StopReason = StopLoopDetected
				result.Messages = append(result.Messages,
					toolMessage(call.ID, payload+"\n"+DescribeLoopVerdict(verdict)))
				return result
			}
			result.Messages = append(result.Messages, toolMessage(call.ID, payload))
		}
	}

	result.StopReason = StopMaxTurns
	return result
}

// awaitApproval 走 RunHandle 走审批；没有句柄时默认放行（未接入控制面的场景）。
func awaitApproval(ctx context.Context, opts LoopOptions, call ToolCallRequest) (ApprovalDecision, bool) {
	if opts.Approvals == nil {
		return ApprovalDecision{Decision: "approve"}, true
	}
	decision, err := opts.Approvals.AwaitApproval(ctx, call.ID)
	if err != nil {
		return ApprovalDecision{}, false
	}
	return decision, decision.Approved()
}

// assistantMessage 构造 assistant 轮。
func assistantMessage(turn ChatTurn) map[string]any {
	message := map[string]any{"role": "assistant", "content": turn.Content}
	if len(turn.ToolCalls) > 0 {
		calls := make([]map[string]any, 0, len(turn.ToolCalls))
		for _, call := range turn.ToolCalls {
			calls = append(calls, map[string]any{
				"id":   call.ID,
				"type": "function",
				"function": map[string]any{
					"name":      call.Name,
					"arguments": call.Arguments,
				},
			})
		}
		message["tool_calls"] = calls
	}
	return message
}

// toolMessage 构造工具结果轮。
func toolMessage(toolCallID, content string) map[string]any {
	return map[string]any{
		"role":         "tool",
		"tool_call_id": toolCallID,
		"content":      content,
	}
}

// encodeToolResult 把工具结果编码成字符串。
//
// 优先 JSON（模型对结构化输出更稳），编码失败就退回 `fmt.Sprint`——
// 回灌失败等于强迫模型凭空猜结果，比"格式差点"糟得多。
func encodeToolResult(payload map[string]any) string {
	if payload == nil {
		return "{}"
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Sprint(payload)
	}
	return string(raw)
}

// DescribeLoopVerdict 把循环检测结果转成给模型看的说明。
func DescribeLoopVerdict(verdict LoopVerdict) string {
	if !verdict.Hit() {
		return ""
	}
	kind := strings.TrimSpace(verdict.Kind)
	if kind == "" {
		kind = "loop"
	}
	message := "loop detected (" + kind + ")"
	if detail := strings.TrimSpace(verdict.Detail); detail != "" {
		message += ": " + detail
	}
	return message + "; the same call keeps repeating with no progress, stopping"
}

// safeBeforeMutation 包一层 recover：钩子实现里万一 panic，
// 不能把整轮对话带走。
func safeBeforeMutation(ctx context.Context, hook CheckpointHook, toolName string,
	args map[string]any) (err error) {

	defer func() {
		if recovered := recover(); recovered != nil {
			err = errors.New("checkpoint hook panicked")
		}
	}()
	return hook.BeforeMutation(ctx, toolName, args)
}
