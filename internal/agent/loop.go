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

// ForcedCompactor 是 Compactor 的可选扩展：忽略触发阈值，强制压缩一次。
//
// `compact_conversation` 工具语义是"现在就压"，不能因为 token 还没到阈值
// 而什么都不做；适配器不实现这个接口时退回普通 Compact。
type ForcedCompactor interface {
	CompactForce(ctx context.Context, messages []map[string]any, keepRecent int) HistoryCompact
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
	//
	// 兼容旧调用方；ToolGuard 非空时以 ToolGuard 的判定为准，
	// 两者不会重复询问。
	ApprovalGate func(name string, args map[string]any) bool
	// ToolGuard 可选：静态判定一次工具调用。
	//
	// VerdictBlock 不执行工具，把原因回灌给模型继续（让它换做法）；
	// VerdictConfirm 走审批；allow 直接执行。判定发生在参数解析与
	// 循环检测之后、审批与快照之前。
	ToolGuard func(name string, args map[string]any) ToolVerdict
	// Approvals 可选：审批交互句柄（由 run registry 提供）。
	Approvals *RunHandle
	// Compactor 可选：每轮调用模型前收缩历史。
	Compactor Compactor
	// SessionID 是本次运行所属会话（结果落盘与工具事件归属）。
	SessionID string
	// Steer 是插话队列；每轮调用模型前 drain 一次。
	//
	// 历史上只有写入端（`Enqueue`），循环从不消费，用户中途插话等于没发生。
	Steer *SteerQueue
	// Spill 把过长的工具结果原文落盘，返回引用（sp_…）。
	//
	// nil 表示不落盘：超长结果仍会截断，但 `read_tool_result` 读不到全文。
	Spill func(sessionID, callID, text string) (ref string, available bool)
	// Archive 在压缩前把原始历史落盘，返回引用（ar_…）。
	//
	// 压缩摘要会丢掉细节；存档让模型能用 `read_archive` 把丢掉的部分读回来。
	Archive func(sessionID, text string) (ref string, available bool)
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
	// StopBlocked 表示模型显式调用 report_blocked 宣告无法继续。
	StopBlocked = "blocked"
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
				appendArchiveNote(compacted.Messages, archiveHistory(opts, result.Messages))
				result.Compactions++
				result.Messages = compacted.Messages
				if opts.OnCompact != nil {
					opts.OnCompact(compacted.Detail)
				}
			}
		}

		// 插话在压缩之后、模型调用之前注入：既不会被本轮压缩误删，
		// 又能让模型在下一轮立刻看到。
		if opts.Steer != nil && opts.SessionID != "" {
			drained := opts.Steer.DrainLocal(opts.SessionID)
			for _, entry := range drained {
				content := strings.TrimSpace(entry[0])
				if content == "" {
					continue
				}
				if source := strings.TrimSpace(entry[1]); source != "" && source != "user" {
					content = "[" + source + "] " + content
				}
				result.Messages = append(result.Messages, map[string]any{"role": "user", "content": content})
			}
			if len(drained) > 0 {
				opts.Steer.ReleasePending(opts.SessionID, drained)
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

			// 工具守卫：静态判定（密钥、路径逃逸、命令文本、风险等级）。
			// **block 不终止整轮**——把原因回灌给模型，让它换个做法；
			// 终止会把一次「命令写错了」升级成整轮失败。
			var guardVerdict ToolVerdict
			if opts.ToolGuard != nil {
				guardVerdict = opts.ToolGuard(call.Name, args)
			}
			if guardVerdict.Action == VerdictBlock {
				blocked := "tool blocked: " + guardVerdict.Reason
				if opts.OnToolCall != nil {
					opts.OnToolCall(call, args)
				}
				if opts.OnToolResult != nil {
					opts.OnToolResult(call, blocked, true)
				}
				result.Messages = append(result.Messages, toolMessage(call.ID, blocked))
				result.ToolCalls++
				continue
			}

			needApproval := guardVerdict.Action == VerdictConfirm
			// ToolGuard 非空时由它统一裁决；ApprovalGate 只在旧调用方下生效。
			if !needApproval && opts.ToolGuard == nil && opts.ApprovalGate != nil {
				needApproval = opts.ApprovalGate(call.Name, args)
			}
			if needApproval {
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

			// compact_conversation 是"对循环自身"的操作：执行器看不到当前历史，
			// 只能在这里处理。压缩时排除刚追加的 assistant（它的 tool_calls
			// 还没有结果，单元切分会被当成不完整单元丢掉），压完再放回去。
			if isCompactToolName(call.Name) {
				if opts.OnToolCall != nil {
					opts.OnToolCall(call, args)
				}
				payload := compactConversationInLoop(ctx, opts, &result, args)
				if opts.OnToolResult != nil {
					opts.OnToolResult(call, payload, false)
				}
				result.Messages = append(result.Messages, toolMessage(call.ID, payload))
				result.ToolCalls++
				continue
			}

			toolResult, runErr := runner.Run(WithToolCallID(ctx, call.ID), call.Name, args)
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
			// 显式阻塞：工具结果本身就是终态，再让模型解释一轮只会浪费 token。
			if blocked, _ := toolResult["blocked"].(bool); blocked {
				reason := strings.TrimSpace(fmt.Sprint(toolResult["reason"]))
				if reason == "" {
					reason = payload
				}
				if opts.OnToolResult != nil {
					opts.OnToolResult(call, payload, false)
				}
				result.Content = reason
				result.StopReason = StopBlocked
				result.Messages = append(result.Messages, toolMessage(call.ID, payload))
				return result
			}
			if opts.Spill != nil && len([]rune(payload)) > SpillThreshold {
				if ref, available := opts.Spill(opts.SessionID, call.ID, payload); available {
					total := len([]rune(payload))
					payload = clipForModel(payload, SpillHeadChars, SpillTailChars) +
						fmt.Sprintf("\n\n[完整结果已保存：ref=%s（%d 字符）。需要更多内容时调用 read_tool_result。]", ref, total)
				}
			}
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
// toolCallIDContextKey 是工具调用 id 在 ctx 里的键。
type toolCallIDContextKey struct{}

// WithToolCallID 返回携带当前工具调用 id 的 ctx。
//
// 跨包桥接用：`llm` 适配器把它转成 `tools` 包的同名 ctx 值，
// 让 `ask_user` 的等待与 `/v1/agent/answer` 的回答对齐。
func WithToolCallID(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, toolCallIDContextKey{}, id)
}

// ToolCallIDFromContext 读取当前工具调用 id。
func ToolCallIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	value, _ := ctx.Value(toolCallIDContextKey{}).(string)
	return value
}

// 工具结果落盘阈值（字符）。超过后把原文存进结果存储，只把首尾回灌给模型。
const (
	SpillThreshold = 12000
	SpillHeadChars = 6000
	SpillTailChars = 2000
)

// isCompactToolName 判断是否是"压缩对话"工具（兼容旧名 compact）。
func isCompactToolName(name string) bool {
	return name == "compact_conversation" || name == "compact"
}

// compactConversationInLoop 执行一次循环内压缩，返回回灌给模型的说明。
func compactConversationInLoop(ctx context.Context, opts LoopOptions, result *LoopResult, args map[string]any) string {
	if opts.Compactor == nil {
		return "context compaction is not available in this run"
	}
	// 最后一条是刚追加的 assistant（含本次 tool_calls）。
	if len(result.Messages) == 0 {
		return "conversation is empty; nothing to compact"
	}
	history := result.Messages[:len(result.Messages)-1]
	assistant := result.Messages[len(result.Messages)-1]
	keepRecent := compactIntArg(args, "keep_recent", 0)

	var compacted HistoryCompact
	if forced, ok := opts.Compactor.(ForcedCompactor); ok {
		compacted = forced.CompactForce(ctx, history, keepRecent)
	} else {
		compacted = opts.Compactor.Compact(ctx, history)
	}
	if !compacted.Changed {
		return "conversation is already compact; nothing to do"
	}
	appendArchiveNote(compacted.Messages, archiveHistory(opts, history))
	trimmed := make([]map[string]any, 0, len(compacted.Messages)+1)
	trimmed = append(trimmed, compacted.Messages...)
	trimmed = append(trimmed, assistant)
	result.Messages = trimmed
	result.Compactions++
	if opts.OnCompact != nil {
		opts.OnCompact(compacted.Detail)
	}
	return "conversation compacted: " + compacted.Detail
}

// archiveHistory 在压缩前把原始历史写入存档，返回给模型的提示。
//
// 存档失败不影响压缩：摘要是主体，存档只是"细节还能找回来"的保险。
func archiveHistory(opts LoopOptions, messages []map[string]any) string {
	if opts.Archive == nil || len(messages) == 0 {
		return ""
	}
	raw, err := json.Marshal(messages)
	if err != nil {
		return ""
	}
	ref, ok := opts.Archive(opts.SessionID, string(raw))
	if !ok || ref == "" {
		return ""
	}
	return fmt.Sprintf("\n\n[压缩前的原始历史已存档：ref=%s，可用 read_archive 读取]", ref)
}

// appendArchiveNote 把存档提示附到最后一条 system 消息（摘要）上。
func appendArchiveNote(messages []map[string]any, note string) {
	if note == "" {
		return
	}
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i]["role"] != "system" {
			continue
		}
		content, _ := messages[i]["content"].(string)
		messages[i]["content"] = content + note
		return
	}
}

// compactIntArg 读取整数参数（agent 包不依赖 tools 的参数 helper）。
func compactIntArg(args map[string]any, key string, fallback int) int {
	value, ok := args[key]
	if !ok {
		return fallback
	}
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case int:
		return typed
	case int64:
		return int(typed)
	}
	return fallback
}

// clipForModel 保留首尾、省略中间。
func clipForModel(text string, head, tail int) string {
	runes := []rune(text)
	if len(runes) <= head+tail {
		return text
	}
	return string(runes[:head]) + "\n... [middle omitted] ...\n" + string(runes[len(runes)-tail:])
}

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
