package subagent

import (
	"fmt"
	"strings"
)

// RerunRunSQL 是加载重跑目标的查询。
//
// 对应 RERUN_RUN_SQL。与 ReadRunSQL 同样的访问子句，
// 但只取重跑需要的六个字段。
const RerunRunSQL = `
SELECT id, task, profile_name, read_only, status, depth
  FROM subagent_runs
 WHERE id = $1` + RunAccessClause

// RerunnableStatuses 是可以重跑的状态。
//
// 对应 RERUNNABLE。**五个值，包含 `partial`**：
// 部分完成的运行也该允许重跑——那正是最需要重跑的情况。
//
// **`running` 不在其中**：一个正在跑的运行已经有主了，
// 再派一个会两个都改同一批文件。
var RerunnableStatuses = []string{"completed", "failed", "cancelled", "lost", "partial"}

// IsRerunnable 判断状态是否可重跑。
func IsRerunnable(status string) bool {
	for _, candidate := range RerunnableStatuses {
		if status == candidate {
			return true
		}
	}
	return false
}

// RerunRefusal 是一次重跑拒绝。对应 RerunRefusedError。
//
// **带 HTTP 语义的状态码**：让上层能区分「请求错」与「服务不可用」，
// 也便于直接映射成 API 响应。
type RerunRefusal struct {
	// Status 是 HTTP 状态码。
	Status int
	// Message 是给用户看的错误。
	Message string
	// Code 是机器可读的错误码。
	Code string
}

// Error 实现 error 接口。
func (e RerunRefusal) Error() string {
	return e.Message
}

// 重跑拒绝的错误码。对应 RerunRefusedError 的 code 参数。
const (
	// RerunCodeInvalid 表示请求参数非法。
	RerunCodeInvalid = "invalid"
	// RerunCodeNoSession 表示没有会话上下文。
	RerunCodeNoSession = "no_session"
	// RerunCodeStoreUnavailable 表示存储不可用。
	RerunCodeStoreUnavailable = "store_unavailable"
	// RerunCodeNotFound 表示找不到运行。
	RerunCodeNotFound = "not_found"
	// RerunCodeNotTerminal 表示运行还没结束。
	RerunCodeNotTerminal = "run_not_terminal"
	// RerunCodeTaskMissing 表示没有可重跑的任务。
	RerunCodeTaskMissing = "task_missing"
	// RerunCodeDispatchFailed 表示派发失败。
	RerunCodeDispatchFailed = "dispatch_failed"
	// RerunCodeDispatchRefused 表示派发被拒绝。
	RerunCodeDispatchRefused = "dispatch_refused"
)

// ValidateRerunTarget 校验重跑目标。
//
// 对应 load_rerun_target 的检查链。**顺序不可换**：
// 参数 → 会话 → 存储 → 存在 → 状态。
//
// 理由：每种拒绝对应不同的修法。先说「没会话」比先说
// 「找不到运行」有用——前者是调用方忘了传上下文，后者是 ID 错了。
func ValidateRerunTarget(runID, sessionID string, poolAvailable bool, row map[string]any) (map[string]any, *RerunRefusal) {
	rid := strings.TrimSpace(runID)
	if rid == "" {
		return nil, &RerunRefusal{
			Status: 400, Message: "run_id is required", Code: RerunCodeInvalid,
		}
	}

	if strings.TrimSpace(sessionID) == "" {
		return nil, &RerunRefusal{
			Status:  409,
			Message: "no active session context: a rerun must be dispatched into a session",
			Code:    RerunCodeNoSession,
		}
	}

	if !poolAvailable {
		return nil, &RerunRefusal{
			Status: 503, Message: "database unavailable", Code: RerunCodeStoreUnavailable,
		}
	}

	if row == nil {
		return nil, &RerunRefusal{
			Status:  404,
			Message: "subagent run not found: " + rid,
			Code:    RerunCodeNotFound,
		}
	}

	status := asText(row["status"])
	if !IsRerunnable(status) {
		display := status
		if display == "" {
			display = "unknown"
		}
		return nil, &RerunRefusal{
			Status: 409,
			Message: fmt.Sprintf(
				"run %s is %s; only finished runs can be rerun "+
					"(%s) — a running one already has an owner",
				rid, display, strings.Join(RerunnableStatuses, ", ")),
			Code: RerunCodeNotTerminal,
		}
	}

	return row, nil
}

// ResolveRerunTask 解析重跑要用的任务文本。
//
// 对应 rerun_run 里的 task 解析。**覆盖值优先，其次用存下来的**。
// 两者都没有时拒绝：没有任务文本的「重跑」无从执行。
func ResolveRerunTask(runID, taskOverride string, row map[string]any) (string, *RerunRefusal) {
	task := strings.TrimSpace(taskOverride)
	if task == "" && row != nil {
		task = strings.TrimSpace(asText(row["task"]))
	}
	if task == "" {
		return "", &RerunRefusal{
			Status: 409,
			Message: fmt.Sprintf(
				"run %s has no stored task to rerun; resend the task from the composer", runID),
			Code: RerunCodeTaskMissing,
		}
	}
	return task, nil
}

// RerunMaxDepth 是子代理的最大嵌套深度。
//
// 对应 `app.tools.subagent.MAX_DEPTH`。3 层：再多的话
// 调用链难追踪，失败也难以归因。
const RerunMaxDepth = 3

// ResolveRerunDepth 计算重跑后的深度。
//
// 对应 `depth = min(original_depth, max(0, MAX_DEPTH - 1))`。
//
// **重跑的深度不能超过 MAX_DEPTH-1**：重跑本身会再派一次，
// 所以它要在「下一层还能派」的前提下取值。
// 原始深度缺失时用 1 兜底（子代理，不是主代理）。
func ResolveRerunDepth(row map[string]any) int {
	originalDepth := asIntValue(row["depth"])
	if originalDepth <= 0 {
		originalDepth = 1
	}

	ceiling := RerunMaxDepth - 1
	if ceiling < 0 {
		ceiling = 0
	}
	if originalDepth < ceiling {
		return originalDepth
	}
	return ceiling
}

// RerunPayload 是重跑派发后的返回载荷。
type RerunPayload struct {
	NewRunID string
	RerunOf  string
	Depth    int
	Profile  string
}

// Dict 转成对外字典。
//
// 对应 rerun_run 返回的 payload。**`result_ref` 与 `run_id` 同值**：
// 调用方用哪个都行，但两个都给能减少歧义。
func (p RerunPayload) Dict() map[string]any {
	out := map[string]any{
		"status":        "async_launched",
		"run_id":        p.NewRunID,
		"result_ref":    p.NewRunID,
		"rerun_of":      p.RerunOf,
		"parent_run_id": p.RerunOf,
		"depth":         p.Depth + 1,
	}
	if p.Profile != "" {
		out["profile"] = p.Profile
	}
	return out
}

// BuildRerunPayload 构造重跑返回载荷。
//
// 对应 rerun_run 末尾的 payload 构造。**dispatch 结果缺 run_id 要拒绝**：
// 没有新 run_id 的「成功」无从核对。
func BuildRerunPayload(originalRunID string, dispatchResult map[string]any, depth int) (RerunPayload, *RerunRefusal) {
	if dispatchResult == nil {
		return RerunPayload{}, &RerunRefusal{
			Status: 503, Message: "unexpected dispatch result", Code: RerunCodeDispatchFailed,
		}
	}

	if errText := asText(dispatchResult["error"]); errText != "" {
		return RerunPayload{}, &RerunRefusal{
			Status: 503, Message: errText, Code: RerunCodeDispatchRefused,
		}
	}

	newRunID := strings.TrimSpace(asText(dispatchResult["run_id"]))
	if newRunID == "" {
		return RerunPayload{}, &RerunRefusal{
			Status: 503, Message: "dispatch returned no run_id", Code: RerunCodeDispatchFailed,
		}
	}

	return RerunPayload{
		NewRunID: newRunID,
		RerunOf:  originalRunID,
		Depth:    depth,
		Profile:  asText(dispatchResult["profile"]),
	}, nil
}

// DescribeRerunRefusal 返回拒绝的一行描述。
func DescribeRerunRefusal(refusal RerunRefusal) string {
	return fmt.Sprintf("rerun refused (%d %s): %s", refusal.Status, refusal.Code, refusal.Message)
}
