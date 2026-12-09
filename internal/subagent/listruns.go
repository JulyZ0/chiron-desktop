package subagent

import (
	"fmt"
	"strings"
	"time"
)

// 子代理列表的常量。对应 subagent_list.py:12-15。
const (
	// SummaryMaxChars 是摘要的截断长度。
	//
	// 400：列表里每一项都要显示摘要，太长会让整页不可读。
	// 完整内容要用 read_subagent_result 单独取。
	SummaryMaxChars = 400
	// DefaultListLimit 是默认返回条数。
	DefaultListLimit = 20
	// MaxListLimit 是返回条数上限。
	MaxListLimit = 50
)

// SubagentRunStatuses 是五种运行状态。
var SubagentRunStatuses = []string{"running", "completed", "failed", "cancelled", "lost"}

// ListSubagentRunsSQL 是查询语句。
//
// 对应 LIST_SQL。**五个参数**：
//   - tenant_id
//   - user_id（**或公开**：`user_id IS NULL` 让多人共享的运行也可见）
//   - root_session_id（只看本会话派发的）
//   - status 过滤（空串表示不过滤）
//   - limit
//
// `ORDER BY created_at DESC`：最新的在前，符合「刚才派了什么」的使用场景。
const ListSubagentRunsSQL = `
SELECT id, parent_run_id, status, profile_name, summary, steps, read_only,
       input_tokens, output_tokens, error, created_at, finished_at
  FROM subagent_runs
 WHERE tenant_id = $1
   AND (user_id = $2 OR user_id IS NULL)
   AND root_session_id = $3
   AND ($4 = '' OR status = $4)
 ORDER BY created_at DESC
 LIMIT $5
`

// SubagentListHint 是列表末尾的提示。
//
// 对应 hint。**告诉模型下一步用什么工具**：知道有失败的任务之后，
// 它需要知道怎么去看详情、怎么重跑。
const SubagentListHint = "用 read_subagent_result(run_id) 取某个 run 的完整过程；" +
	"rerun_subagent(run_id) 可重跑一个已结束的 run。"

// NormalizeStatusFilter 归一状态过滤值。
//
// 对应 `wanted = (status or "").strip().lower()` 与合法性检查。
// 返回 (归一值, 错误消息)。空串表示不过滤。
func NormalizeStatusFilter(status string) (string, string) {
	wanted := strings.ToLower(strings.TrimSpace(status))
	if wanted == "" {
		return "", ""
	}
	for _, valid := range SubagentRunStatuses {
		if wanted == valid {
			return wanted, ""
		}
	}
	return "", fmt.Sprintf("unknown status filter: %s（可选：%s）",
		status, strings.Join(SubagentRunStatuses, ", "))
}

// ClampListLimit 把返回条数夹到 1..50。
//
// 对应 `cap = max(1, min(cap, MAX_LIMIT))`。**0 或负数取默认值 20**：
// 调用方传 0 的意思是「用默认」，不是「返回 0 条」。
func ClampListLimit(limit int) int {
	if limit <= 0 {
		return DefaultListLimit
	}
	if limit > MaxListLimit {
		return MaxListLimit
	}
	return limit
}

// SubagentRunItem 是列表里的一项。对应 list_subagent_runs 里的 item 字典。
type SubagentRunItem struct {
	RunID    string
	Status   string
	Profile  string
	Summary  string
	Steps    int
	ReadOnly bool

	InputTokens  int
	OutputTokens int

	// 以下是可选字段，缺失时不输出。
	ParentRunID string
	Error       string
	CreatedAt   *time.Time
	FinishedAt  *time.Time
}

// Dict 转成对外字典。
//
// **可选字段在缺失时省略**：让调用方能区分「没有父运行」
// 与「父运行是空串」。
func (i SubagentRunItem) Dict() map[string]any {
	out := map[string]any{
		"run_id":  i.RunID,
		"status":  i.Status,
		"profile": i.Profile,
		"summary": i.Summary,
		"steps":   i.Steps,
		"usage": map[string]any{
			"input_tokens":  i.InputTokens,
			"output_tokens": i.OutputTokens,
		},
		"read_only": i.ReadOnly,
	}
	if i.ParentRunID != "" {
		out["parent_run_id"] = i.ParentRunID
	}
	if i.Error != "" {
		out["error"] = i.Error
	}
	if i.CreatedAt != nil {
		out["created_at"] = i.CreatedAt.Format(time.RFC3339)
	}
	if i.FinishedAt != nil {
		out["finished_at"] = i.FinishedAt.Format(time.RFC3339)
	}
	return out
}

// MapSubagentRunRow 把一行数据库结果映射成列表项。
//
// 对应 list_subagent_runs 里的 for 循环。四处注意：
//   - summary 截到 400 字符（**按 rune**，中文不能按字节）
//   - steps 与 token 用 0 兜底（NULL 转 int 会失败）
//   - read_only 用真假值兜底
//   - 时间戳转 RFC3339
func MapSubagentRunRow(row map[string]any) SubagentRunItem {
	item := SubagentRunItem{
		RunID:        asText(row["id"]),
		Status:       asText(row["status"]),
		Profile:      asText(row["profile_name"]),
		Summary:      truncateRunes(asText(row["summary"]), SummaryMaxChars),
		Steps:        asIntValue(row["steps"]),
		ReadOnly:     asBoolValue(row["read_only"]),
		InputTokens:  asIntValue(row["input_tokens"]),
		OutputTokens: asIntValue(row["output_tokens"]),
		ParentRunID:  asText(row["parent_run_id"]),
		Error:        asText(row["error"]),
		CreatedAt:    asTimeValue(row["created_at"]),
		FinishedAt:   asTimeValue(row["finished_at"]),
	}
	return item
}

// asText 取值并转成字符串（nil → 空串）。
func asText(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// asIntValue 取值并转成整数（nil 或非法 → 0）。
func asIntValue(value any) int {
	switch typed := value.(type) {
	case bool:
		return 0
	case int:
		return typed
	case int32:
		return int(typed)
	case int64:
		return int(typed)
	case float32:
		return int(typed)
	case float64:
		return int(typed)
	case string:
		var parsed int
		if _, err := fmt.Sscanf(strings.TrimSpace(typed), "%d", &parsed); err != nil {
			return 0
		}
		return parsed
	default:
		return 0
	}
}

// asBoolValue 取值并转成布尔（非法 → false）。
func asBoolValue(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	case string:
		lowered := strings.ToLower(strings.TrimSpace(typed))
		return lowered == "true" || lowered == "1" || lowered == "t"
	default:
		return false
	}
}

// asTimeValue 取值并转成时间（nil 或非法 → nil）。
func asTimeValue(value any) *time.Time {
	switch typed := value.(type) {
	case time.Time:
		copied := typed
		return &copied
	case *time.Time:
		return typed
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return nil
		}
		// 尝试几种常见格式
		for _, layout := range []string{
			time.RFC3339Nano,
			time.RFC3339,
			"2006-01-02 15:04:05.999999-07",
			"2006-01-02 15:04:05",
			"2006-01-02T15:04:05",
		} {
			if parsed, err := time.Parse(layout, trimmed); err == nil {
				return &parsed
			}
		}
		return nil
	default:
		return nil
	}
}

// ListSubagentRunsResult 是列表结果。
type ListSubagentRunsResult struct {
	Runs  []SubagentRunItem
	Count int
	Hint  string
	Error string
}

// Dict 转成对外字典。
func (r ListSubagentRunsResult) Dict() map[string]any {
	if r.Error != "" {
		return map[string]any{"error": r.Error}
	}
	runs := make([]map[string]any, 0, len(r.Runs))
	for _, item := range r.Runs {
		runs = append(runs, item.Dict())
	}
	return map[string]any{
		"runs":  runs,
		"count": r.Count,
		"hint":  r.Hint,
	}
}

// BuildSubagentList 把行映射成列表结果。
//
// 对应 list_subagent_runs 的返回。错误情况由调用方先处理：
//   - 未知状态过滤 → 直接返回带 error 的结果
//   - 数据库不可用 / 无会话 / 查询失败 → 各自的 error 文案
func BuildSubagentList(rows []map[string]any, status string, limit int) ListSubagentRunsResult {
	wanted, statusError := NormalizeStatusFilter(status)
	if statusError != "" {
		return ListSubagentRunsResult{Error: statusError}
	}

	// 归一后的状态与条数由调用方用于查询；这里只做映射。
	_ = wanted
	_ = ClampListLimit(limit)

	runs := make([]SubagentRunItem, 0, len(rows))
	for _, row := range rows {
		runs = append(runs, MapSubagentRunRow(row))
	}

	return ListSubagentRunsResult{
		Runs:  runs,
		Count: len(runs),
		Hint:  SubagentListHint,
	}
}

// 三种基础设施错误的文案。对应 list_subagent_runs 里的三处 error。
const (
	// ErrSubagentDBUnavailable 表示数据库不可用。
	ErrSubagentDBUnavailable = "database unavailable"
	// ErrSubagentNoSession 表示没有会话上下文。
	ErrSubagentNoSession = "no active session context"
	// ErrSubagentStoreUnavailable 表示运行表不可用（可能是缺迁移）。
	ErrSubagentStoreUnavailable = "subagent run store unavailable (check migration 5e244b718fd1)"
)

// FormatDBUnavailable 格式化数据库不可用的错误。
//
// 对应 `f"database unavailable: {str(exc)[:120]}"`。
// **截到 120 字符**：连接错误常常带整段驱动堆栈。
func FormatDBUnavailable(err error) string {
	if err == nil {
		return ErrSubagentDBUnavailable
	}
	detail := truncateRunes(err.Error(), 120)
	if detail == "" {
		return ErrSubagentDBUnavailable
	}
	return ErrSubagentDBUnavailable + ": " + detail
}

// NativeRule 表示子代理运行表的可见性规则（用于文档与测试）。
//
// 对应 SQL 里的 `AND (user_id = $2 OR user_id IS NULL)`。
const VisibilityRule = "tenant_id = $1 AND (user_id = $2 OR user_id IS NULL) " +
	"AND root_session_id = $3"

// truncateRunes 按 rune 截断。
//
// **按 rune 而不是字节**：中文一字三字节，
// 按字节截断会切在多字节字符中间，产生乱码。
func truncateRunes(text string, limit int) string {
	if limit <= 0 {
		return text
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}
