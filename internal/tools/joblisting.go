package tools

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// 作业列表的常量。对应 tools/jobs.py:16-17 与 _list_jobs 里的字面量。
const (
	// JobTaskStreamKey 是任务流键。
	JobTaskStreamKey = "engine:tasks"
	// JobTTLHours 是作业记录的保留小时数。
	//
	// 24：后台作业的产物过期后再查会得到「不存在」，
	// 一天是「今天做的事还能翻回来」的窗口。
	JobTTLHours = 24
	// JobListDefaultLimit 是默认返回条数。
	JobListDefaultLimit = 20
	// JobListMaxLimit 是返回条数上限。
	JobListMaxLimit = 100
	// JobListMaxOutputChars 是列表里单条输出预览的字符上限。
	//
	// 4096：列表是概览，完整输出走 `job_output`。
	JobListMaxOutputChars = 4096
	// JobSessionDefault 是会话缺失时的替代值。
	JobSessionDefault = "default"
)

// JobIndexKey 生成会话的作业索引键。
//
// 对应 index_key。**空会话用 "default"**：没有会话标识的
// 作业仍需要一个归属桶，否则就无处可查。
func JobIndexKey(sessionID string) string {
	if sessionID == "" {
		sessionID = JobSessionDefault
	}
	return "job:index:" + sessionID
}

// DecodeJobValue 把存储值转成字符串。
//
// 对应 _decode。**三种输入**：
//   - bytes → UTF-8 解码，**非法字节替换而不是报错**
//   - nil → 空串
//   - 其他 → 字符串化
//
// 「替换而不是报错」是关键：作业输出里可能有截断的多字节字符，
// 一条坏数据不该让整个列表查询失败。
func DecodeJobValue(value any) string {
	if value == nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return typed
	case []byte:
		var builder strings.Builder
		builder.Grow(len(typed))
		for len(typed) > 0 {
			r, size := utf8.DecodeRune(typed)
			if r == utf8.RuneError && size == 1 {
				builder.WriteRune(utf8.RuneError)
			} else {
				builder.WriteRune(r)
			}
			typed = typed[size:]
		}
		return builder.String()
	default:
		return fmt.Sprint(value)
	}
}

// ClampJobListLimit 归一返回条数。
//
// 对应 `max(1, min(int(limit or 20), 100))`。**注意三步**：
//
//  1. `limit or 20`：**0 变成 20**（不是变成 1）
//  2. `min(.., 100)`：上限
//  3. `max(1, ..)`：下限
//
// 第 1 步的顺序很重要：传 0 表示「用默认」，传负数才表示
// 「要尽量少」，后者被夹到 1。
func ClampJobListLimit(limit int) int {
	value := limit
	if value == 0 {
		value = JobListDefaultLimit
	}
	if value > JobListMaxLimit {
		value = JobListMaxLimit
	}
	if value < 1 {
		value = 1
	}
	return value
}

// JobListEntry 是列表里的一条作业。
type JobListEntry struct {
	JobID           string
	Command         string
	Status          string
	ExitCode        *int
	CreatedAt       string
	UpdatedAt       string
	Output          string
	OutputTruncated bool
}

// Dict 转成对外字典。
func (e JobListEntry) Dict() map[string]any {
	out := map[string]any{
		"job_id":           e.JobID,
		"command":          e.Command,
		"status":           e.Status,
		"created_at":       e.CreatedAt,
		"updated_at":       e.UpdatedAt,
		"output":           e.Output,
		"output_truncated": e.OutputTruncated,
	}
	if e.ExitCode != nil {
		out["exit_code"] = *e.ExitCode
	} else {
		out["exit_code"] = nil
	}
	return out
}

// BuildJobListEntry 构造一条列表项。
//
// 对应 _list_jobs 里的字典构造。**四个回退链**：
//
//   - status：`result.status` → `meta.status` → `"running"`
//   - updated_at：`meta.updated_at` → `meta.created_at`
//   - exit_code：`result.exit_code` → `meta.exit_code`
//   - output：`result.output` → `""`
//
// **`output_truncated` 必须在截断之前判断**。
// 先切片再比长度永远得到 false——这是最容易写反的一处。
func BuildJobListEntry(jobID string, meta map[string]string, result map[string]any) JobListEntry {
	output := stringValue(result["output"])

	status := stringValue(result["status"])
	if status == "" {
		status = meta["status"]
	}
	if status == "" {
		status = JobStatusRunning
	}

	updatedAt := meta["updated_at"]
	if updatedAt == "" {
		updatedAt = meta["created_at"]
	}

	var exitCode *int
	if value, exists := result["exit_code"]; exists && value != nil {
		if code, ok := toIntPointer(value); ok {
			exitCode = &code
		}
	}
	if exitCode == nil {
		if raw, exists := meta["exit_code"]; exists && raw != "" {
			if code, ok := toIntPointer(raw); ok {
				exitCode = &code
			}
		}
	}

	// **先判定截断，再切片**
	truncated := len([]rune(output)) > JobListMaxOutputChars
	preview := output
	if truncated {
		preview = string([]rune(output)[:JobListMaxOutputChars])
	}

	return JobListEntry{
		JobID:           jobID,
		Command:         meta["command"],
		Status:          status,
		ExitCode:        exitCode,
		CreatedAt:       meta["created_at"],
		UpdatedAt:       updatedAt,
		Output:          preview,
		OutputTruncated: truncated,
	}
}

// ParseJobResultBlob 解析结果 JSON。
//
// 对应 `json.loads(_decode(raw_result))` 加 `isinstance(parsed, dict)`。
// **非对象或解析失败都返回空字典**：坏数据不该让列表失败，
// 但也不该被当成有效结果。
func ParseJobResultBlob(raw string) map[string]any {
	if strings.TrimSpace(raw) == "" {
		return map[string]any{}
	}
	var parsed any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return map[string]any{}
	}
	object, ok := parsed.(map[string]any)
	if !ok {
		return map[string]any{}
	}
	if object == nil {
		return map[string]any{}
	}
	return object
}

// DecodeJobMeta 把 meta 映射里的键值都解码。
func DecodeJobMeta(raw map[string]any) map[string]string {
	out := make(map[string]string, len(raw))
	for key, value := range raw {
		out[DecodeJobValue(key)] = DecodeJobValue(value)
	}
	return out
}

// BuildJobList 组装列表结果。
//
// 对应两个分支的返回。**两种来源**（Redis 优先，本地兜底）
// 都走这个函数，保证对外字段完全一致。
func BuildJobList(entries []JobListEntry, sessionID string) map[string]any {
	if sessionID == "" {
		sessionID = JobSessionDefault
	}
	jobs := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		jobs = append(jobs, entry.Dict())
	}
	return map[string]any{
		"jobs":       jobs,
		"count":      len(jobs),
		"session_id": sessionID,
	}
}

// AppendJobEntry 追加一条列表项并遵守上限。
//
// 返回 (新列表, 是否已满)。**满了要能提前退出**：
// 本地兜底分支是遍历所有本地任务，不提前退会白跑。
func AppendJobEntry(entries []JobListEntry, entry JobListEntry, limit int) ([]JobListEntry, bool) {
	entries = append(entries, entry)
	return entries, len(entries) >= limit
}

// LocalJobStatus 从本地任务状态推出作业状态。
//
// 对应本地兜底分支里的三态判断：
//   - 未完成 → running
//   - 已完成 → `result.status` 或 completed
//   - 取消 → cancelled
//   - 异常 → failed（异常消息作为输出）
func LocalJobStatus(done bool, cancelled bool, result map[string]any, err error) (string, string, *int) {
	if !done {
		return JobStatusRunning, "", nil
	}

	if cancelled {
		return JobStatusCancelled, "", nil
	}

	if err != nil {
		return JobStatusFailed, err.Error(), nil
	}

	status := stringValue(result["status"])
	if status == "" {
		status = JobStatusCompleted
	}
	output := stringValue(result["output"])

	var exitCode *int
	if code, ok := toIntPointer(result["exit_code"]); ok {
		exitCode = &code
	}
	return status, output, exitCode
}

// PreviewJobOutput 截断输出预览。
//
// **返回值里的 truncated 基于原始长度**，调用方不该自己再判。
func PreviewJobOutput(output string) (string, bool) {
	runes := []rune(output)
	if len(runes) <= JobListMaxOutputChars {
		return output, false
	}
	return string(runes[:JobListMaxOutputChars]), true
}

// toIntPointer 把值转成 int 指针。
func toIntPointer(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return 0, false
		}
		number, err := strconvAtoi(trimmed)
		if err != nil {
			return 0, false
		}
		return number, true
	default:
		return 0, false
	}
}

// DescribeJobList 返回列表的一行描述。
func DescribeJobList(entries []JobListEntry, sessionID string) string {
	running, done := 0, 0
	for _, entry := range entries {
		if entry.Status == JobStatusRunning {
			running++
		} else {
			done++
		}
	}
	return fmt.Sprintf("jobs for %s: %d total (%d running, %d finished)",
		JobIndexKey(sessionID), len(entries), running, done)
}

// strconvAtoi 是 strconv.Atoi 的包装。
func strconvAtoi(value string) (int, error) {
	return strconv.Atoi(value)
}
