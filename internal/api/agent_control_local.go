package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
)

// 四条代理控制接口（approval / answer / interrupt / steer）的本地实现。
//
// **混合路由**，不是"一刀切本地"：`submit` 还没本地化，所以引擎侧的运行仍可能
// 持有某个会话的活动 runtime。这里的规则是——
//
//	本进程有该会话的运行 → 本地处理（返回 handled=true）
//	本进程没有           → handled=false，调用方继续转发引擎
//
// 这样切换是**渐进且可回滚**的：Go 侧一旦接管 submit，本地分支自然生效；
// 在那之前转发兜底，不会让"引擎明明在跑却批不了"这种事故出现在用户面前。
//
// 错误文案与 Python 完全一致（`no active agent for this session` 等），
// 因为前端按文案做展示。

// LocalControlResult 是本地处理的结果。
type LocalControlResult struct {
	// Handled 表示本进程是否处理了这个请求。
	Handled bool
	// Payload 是回给前端的响应体。
	Payload map[string]any
	// Status 是 HTTP 状态码（Handled 为 true 时有效）。
	Status int
}

// controlRunHandle 查本进程里该会话的运行句柄。
func controlRunHandle(sessionID string) (*agent.RunHandle, bool) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, false
	}
	return agent.DefaultRunRegistry().Lookup(sessionID)
}

// HandleApprovalLocally 处理审批。
func HandleApprovalLocally(sessionID, toolCallID, userID, runToken, decisionText string,
	arguments map[string]any, reason string) LocalControlResult {

	handle, ok := controlRunHandle(sessionID)
	if !ok {
		return LocalControlResult{Handled: false}
	}
	if err := handle.Authorize(userID, runToken); err != nil {
		return LocalControlResult{Handled: true, Status: http.StatusOK, Payload: map[string]any{
			"ok": false, "error": err.Error(),
		}}
	}
	decision := agent.ApprovalDecision{
		Decision:  strings.TrimSpace(decisionText),
		Arguments: arguments,
		Reason:    reason,
	}
	if decision.Decision == "" {
		decision.Decision = "approve"
	}
	if !agent.IsValidDecision(decision.Decision) {
		return LocalControlResult{Handled: true, Status: http.StatusOK, Payload: map[string]any{
			"ok": false, "error": "unknown decision: " + decision.Decision,
		}}
	}
	if !handle.ResolveApproval(toolCallID, decision) {
		// 没有等待者：请求可能是重复提交，或运行已结束。**不报成功**。
		return LocalControlResult{Handled: true, Status: http.StatusOK, Payload: map[string]any{
			"ok": false, "error": "no pending approval for this tool call",
		}}
	}
	return LocalControlResult{Handled: true, Status: http.StatusOK, Payload: map[string]any{
		"ok": true, "decision": decision.Decision,
	}}
}

// HandleAnswerLocally 处理追问回答。
func HandleAnswerLocally(sessionID, toolCallID, userID, runToken, answer string) LocalControlResult {
	handle, ok := controlRunHandle(sessionID)
	if !ok {
		return LocalControlResult{Handled: false}
	}
	if err := handle.Authorize(userID, runToken); err != nil {
		return LocalControlResult{Handled: true, Status: http.StatusOK, Payload: map[string]any{
			"ok": false, "error": err.Error(),
		}}
	}
	if !handle.ResolveAnswer(toolCallID, answer) {
		return LocalControlResult{Handled: true, Status: http.StatusOK, Payload: map[string]any{
			"ok": false, "error": "no pending question for this tool call",
		}}
	}
	return LocalControlResult{Handled: true, Status: http.StatusOK, Payload: map[string]any{
		"ok": true,
	}}
}

// HandleInterruptLocally 处理中止。
func HandleInterruptLocally(sessionID, userID, runToken string) LocalControlResult {
	handle, ok := controlRunHandle(sessionID)
	if !ok {
		return LocalControlResult{Handled: false}
	}
	if err := handle.Authorize(userID, runToken); err != nil {
		return LocalControlResult{Handled: true, Status: http.StatusOK, Payload: map[string]any{
			"ok": false, "error": err.Error(),
		}}
	}
	handle.Interrupt()
	// 中止后立刻从注册表摘掉：否则后续请求会看到一个"已中止但仍在册"的运行，
	// 并且该会话无法开始新运行。
	agent.DefaultRunRegistry().Release(sessionID)
	return LocalControlResult{Handled: true, Status: http.StatusOK, Payload: map[string]any{
		"ok": true, "interrupted": true,
	}}
}

// HandleSteerLocally 处理插话。
//
// **必须有活动运行才受理**——与 Python 一致：没有人在跑时插话应当报
// "no active agent"，而不是排队等一个可能永远不来的下一轮。
// 队列里堆着无人消费的消息，用户会以为指令已经生效。
func HandleSteerLocally(queue *agent.SteerQueue, sessionID, text, source string) LocalControlResult {
	if problem := agent.ValidateSteerText(text); problem != "" {
		return LocalControlResult{Handled: true, Status: http.StatusBadRequest, Payload: map[string]any{
			"ok": false, "error": problem,
		}}
	}
	if _, running := controlRunHandle(sessionID); !running {
		return LocalControlResult{Handled: false}
	}
	if queue == nil {
		return LocalControlResult{Handled: false}
	}
	ok, reason := queue.Enqueue(sessionID, strings.TrimSpace(text), source)
	return LocalControlResult{Handled: true, Status: http.StatusOK, Payload: map[string]any{
		"ok": ok, "reason": reason,
	}}
}

// localControlClaims 取调用者身份（未认证返回空串）。
func localControlClaims(ctx context.Context) *auth.Claims {
	return auth.GetClaims(ctx)
}

// parseApprovalArguments 解析审批请求里的 arguments。
//
// 它有两种来源：`decision=edit` 时前端给的是**改写后的工具参数 JSON**；
// 其它情况为空。解析不了就返回 nil——**不要**把坏 JSON 当成空参数放过去，
// 那会让"用户想改参数"变成"用空参数执行工具"。
func parseApprovalArguments(raw string) map[string]any {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return nil
	}
	return parsed
}
