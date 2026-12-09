package subagent

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// 子代理结果读取的常量。对应 subagent_result.py:12。
const (
	// StepReadMaxChars 是单步内容的截断长度。
	//
	// 8000：一步可能就是一次完整的工具调用（含文件内容），
	// 比摘要的 400 大得多。但要有个上限，否则一次读取能塞满上下文。
	StepReadMaxChars = 8000
	// DefaultReadMaxSteps 是默认返回步数。
	DefaultReadMaxSteps = 50
	// MaxReadMaxSteps 是步数上限。
	//
	// 200：再多的话单次读取就是几 MB，超出任何上下文预算。
	MaxReadMaxSteps = 200
)

// ReadRunSQL 是读取运行头的查询。
//
// 对应 RUN_SQL。访问子句拼接在末尾，参数顺序是
// (run_id, tenant_id, user_id, root_session_id)。
const ReadRunSQL = `
SELECT id, status, profile_name, summary, artifacts, input_tokens, output_tokens,
       steps, redacted_count, error, created_at
  FROM subagent_runs
 WHERE id = $1` + RunAccessClause

// ReadStepsSQL 是读取步骤的查询。
//
// 对应 STEPS_SQL。**只按 run_id 过滤，不再做访问控制**：
// 能读出运行头说明已经通过了访问检查，步骤是同一次运行的内容。
//
// `ORDER BY seq` 保证时间顺序；`LIMIT $2` 取最早的若干步。
const ReadStepsSQL = `
SELECT seq, kind, role, tool_name, tool_call_id, content, truncated
  FROM subagent_run_steps
 WHERE run_id = $1
 ORDER BY seq
 LIMIT $2
`

// ClampReadMaxSteps 把步数夹到 1..200。
//
// 对应 `max(1, min(int(max_steps or 50), 200))`。
func ClampReadMaxSteps(maxSteps int) int {
	if maxSteps <= 0 {
		maxSteps = DefaultReadMaxSteps
	}
	if maxSteps < 1 {
		return 1
	}
	if maxSteps > MaxReadMaxSteps {
		return MaxReadMaxSteps
	}
	return maxSteps
}

// SubagentStep 是一条运行步骤。
type SubagentStep struct {
	Seq        int
	Kind       string
	Role       string
	Tool       string
	ToolCallID string
	Content    string
	// Truncated 表示内容被截断过。
	//
	// **两个来源都要算**：数据库里标记过的，或本次读取时截断的。
	// 只信数据库标记会漏掉「库里存全了但这次读被截」的情况。
	Truncated bool
}

// Dict 转成对外字典。
func (s SubagentStep) Dict() map[string]any {
	return map[string]any{
		"seq":       s.Seq,
		"kind":      s.Kind,
		"role":      s.Role,
		"tool":      s.Tool,
		"content":   s.Content,
		"truncated": s.Truncated,
	}
}

// MapSubagentStepRow 把一行步骤映射成结构。
//
// 对应步骤列表推导式里的字典构造。四处：
//   - seq 必填（缺失为 0）
//   - role / tool / content 用空串兜底
//   - content 截到 8000 字符（**按 rune**）
//   - truncated = 库里标记 OR 本次确实截断了
func MapSubagentStepRow(row map[string]any) SubagentStep {
	content := asText(row["content"])

	cliTruncated := false
	if runes := []rune(content); len(runes) > StepReadMaxChars {
		content = string(runes[:StepReadMaxChars])
		cliTruncated = true
	}

	return SubagentStep{
		Seq:        asIntValue(row["seq"]),
		Kind:       asText(row["kind"]),
		Role:       asText(row["role"]),
		Tool:       asText(row["tool_name"]),
		ToolCallID: asText(row["tool_call_id"]),
		Content:    content,
		Truncated:  asBoolValue(row["truncated"]) || cliTruncated,
	}
}

// SubagentRunResult 是一次结果读取。对应 read_subagent_result 的返回值。
type SubagentRunResult struct {
	RunID   string
	Status  string
	Profile string
	Summary string

	// Output 是子 Agent 的输出正文。
	//
	// **补齐说明**：这个字段与下面的 Truncated 在早期迁移里
	// 被漏掉了，而源实现的 SubagentRunResult 有它们（见
	// subagent_runner.py 的 14 个字段）。`result_from_payload` 要还原
	// 远程返回的 output，没这个字段就无处安放。
	Output string
	// Truncated 表示输出被截断过。
	Truncated bool

	InputTokens  int
	OutputTokens int
	Steps        int

	RedactedCount int

	// Artifacts 是产物（已解析）。
	Artifacts any
	Error     string
	CreatedAt *time.Time

	// StepList 是步骤明细（include_steps 为真时才有）。
	StepList []SubagentStep

	// ErrMsg 是错误消息（与 Error 字段不同：ErrMsg 表示读取失败）。
	ErrMsg string
}

// Dict 转成对外字典。
func (r SubagentRunResult) Dict() map[string]any {
	if r.ErrMsg != "" {
		return map[string]any{"error": r.ErrMsg}
	}

	out := map[string]any{
		"run_id":  r.RunID,
		"status":  r.Status,
		"profile": r.Profile,
		"summary": r.Summary,
		"usage": map[string]any{
			"input_tokens":  r.InputTokens,
			"output_tokens": r.OutputTokens,
			"steps":         r.Steps,
		},
		"redacted_count": r.RedactedCount,
	}
	if r.Artifacts != nil {
		out["artifacts"] = r.Artifacts
	}
	if r.Error != "" {
		out["error"] = r.Error
	}
	if r.CreatedAt != nil {
		out["created_at"] = r.CreatedAt.Format(time.RFC3339)
	}
	if r.StepList != nil {
		steps := make([]map[string]any, 0, len(r.StepList))
		for _, step := range r.StepList {
			steps = append(steps, step.Dict())
		}
		out["steps"] = steps
	}
	return out
}

// ParseArtifacts 解析产物字段。
//
// 对应 `if isinstance(artifacts, str): json.loads(...)`。
// **解析失败时原样返回**：产物形状不对时，把原始字符串给出去
// 比丢掉更有用——调用方至少能看到有什么。
func ParseArtifacts(raw any) any {
	text, isString := raw.(string)
	if !isString {
		return raw
	}
	if strings.TrimSpace(text) == "" {
		return nil
	}

	var parsed any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		return raw // 形状不合预期就原样给出
	}
	return parsed
}

// BuildSubagentRunResult 把运行头与步骤映射成结果。
//
// 对应 read_subagent_result 里的 payload 构造。
// **includeSteps 为假时不带 steps 字段**（nil 与空切片要区分）：
// 前者表示「没查」，后者表示「查了但没步骤」。
func BuildSubagentRunResult(row map[string]any, stepRows []map[string]any, includeSteps bool) SubagentRunResult {
	result := SubagentRunResult{
		RunID:         asText(row["id"]),
		Status:        asText(row["status"]),
		Profile:       asText(row["profile_name"]),
		Summary:       asText(row["summary"]),
		InputTokens:   asIntValue(row["input_tokens"]),
		OutputTokens:  asIntValue(row["output_tokens"]),
		Steps:         asIntValue(row["steps"]),
		RedactedCount: asIntValue(row["redacted_count"]),
		Error:         asText(row["error"]),
		CreatedAt:     asTimeValue(row["created_at"]),
	}

	// 产物：非空才带
	if rawArtifacts := row["artifacts"]; rawArtifacts != nil {
		if parsed := ParseArtifacts(rawArtifacts); parsed != nil {
			result.Artifacts = parsed
		}
	}

	if includeSteps {
		// **即使为空也要给空切片**：表示「查过了，没有步骤」
		result.StepList = make([]SubagentStep, 0, len(stepRows))
		for _, stepRow := range stepRows {
			result.StepList = append(result.StepList, MapSubagentStepRow(stepRow))
		}
	}

	return result
}

// 结果读取的错误文案。对应 read_subagent_result 里的各处 error。
const (
	// ErrRunIDRequired 表示缺 run_id。
	ErrRunIDRequired = "run_id is required"
	// ErrRunNotFoundPrefix 是「找不到运行」的前缀。
	ErrRunNotFoundPrefix = "subagent run not found: "
	// ErrStepsUnavailable 表示读步骤失败（头读到了但步骤没有）。
	ErrStepsUnavailable = "steps unavailable"
)

// FormatRunNotFound 构造「找不到运行」的消息。
func FormatRunNotFound(runID string) string {
	return ErrRunNotFoundPrefix + runID
}

// FormatDatabaseUnavailable 格式化数据库不可用（复用 subagent_list 的实现）。
func FormatDatabaseUnavailable(err error) string {
	return FormatDBUnavailable(err)
}

// FormatStoreUnavailable 是运行表不可用的文案。
//
// 与 subagent_list 的文案一致：同一种故障不该有两种说法。
const FormatStoreUnavailable = ErrSubagentStoreUnavailable

// DescribeRunResult 返回结果的一行描述。
func DescribeRunResult(result SubagentRunResult) string {
	if result.ErrMsg != "" {
		return "subagent result error: " + result.ErrMsg
	}
	parts := []string{
		fmt.Sprintf("run=%s", result.RunID),
		fmt.Sprintf("status=%s", result.Status),
		fmt.Sprintf("steps=%d", result.Steps),
	}
	if len(result.StepList) > 0 {
		parts = append(parts, fmt.Sprintf("loaded=%d", len(result.StepList)))
	}
	return strings.Join(parts, " ")
}
