package agent

import (
	"encoding/json"
	"fmt"
	"time"
)

// AgentTask 是一次 agent 任务。对应 AgentTask。
//
// **字段很多是历史累积的结果**：context 类字段（workbench / memory /
// hook / report / knowledge）分开保存而不是合并成一个 map，
// 因为它们的注入位置与优先级不同。
type AgentTask struct {
	ID        string
	TenantID  int64
	UserID    string
	SessionID string
	Content   string

	TurnID       string
	SystemPrompt string
	History      []map[string]any
	Tools        []map[string]any
	LLMConfig    map[string]any

	MaxTurns int
	// SubagentDepth 是子代理嵌套深度，0 表示主代理。
	SubagentDepth int
	// SubagentLine 是子代理的行账本句柄。
	SubagentLine string
	// RunToken 是本轮的围栏令牌（见 interrupt）。
	RunToken string

	WorkbenchContext map[string]any
	MemoryContext    string
	HookContexts     []string
	ReportContext    string
	KnowledgeContext string
	Attachments      []map[string]any
}

// DefaultMaxTurns 是任务的默认轮数上限。
//
// 40：够完成一个中等复杂度的任务，又不至于让一次对话
// 消耗太多 token。
const DefaultMaxTurns = 40

// ParseAgentTask 从字典解析任务。
//
// 对应 AgentTask.parse。**只解析核心字段**：
// 其余字段（subagent / run_token / 各种 context）由运行时的
// 装配层填充，不从外部输入读——它们不该被调用方控制。
//
// max_turns 缺失时用默认值：0 会导致任务立刻结束。
func ParseAgentTask(data map[string]any) AgentTask {
	if data == nil {
		return AgentTask{MaxTurns: DefaultMaxTurns}
	}

	task := AgentTask{
		ID:           stringValue(data["task_id"]),
		TenantID:     toInt64Value(data["tenant_id"]),
		UserID:       stringValue(data["user_id"]),
		SessionID:    stringValue(data["session_id"]),
		Content:      stringValue(data["content"]),
		TurnID:       stringValue(data["turn_id"]),
		SystemPrompt: stringValue(data["system_prompt"]),
		History:      toDictSlice(data["history"]),
		Tools:        toDictSlice(data["tools"]),
		LLMConfig:    toDict(data["llm_config"]),
		MaxTurns:     DefaultMaxTurns,
		Attachments:  toDictSlice(data["attachments"]),
	}

	// max_turns 只在给了正的整数时才覆盖默认值
	if raw, ok := data["max_turns"]; ok {
		if value := toIntOrZero(raw); value > 0 {
			task.MaxTurns = value
		}
	}
	return task
}

// toDictSlice 把值转成字典切片。
func toDictSlice(value any) []map[string]any {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if entry, ok := item.(map[string]any); ok {
			out = append(out, entry)
		}
	}
	return out
}

// toDict 把值转成字典。
func toDict(value any) map[string]any {
	if object, ok := value.(map[string]any); ok {
		return object
	}
	return nil
}

// toIntOrZero 取整数，非整数返回 0。
func toIntOrZero(value any) int {
	switch typed := value.(type) {
	case bool:
		return 0
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0
		}
		return int(parsed)
	default:
		return 0
	}
}

// AuthContext 返回任务的认证上下文（用于日志与审计）。
func (t AgentTask) AuthContext() map[string]any {
	return map[string]any{
		"tenant_id":  t.TenantID,
		"user_id":    t.UserID,
		"session_id": t.SessionID,
		"task_id":    t.ID,
	}
}

// IsSubagent 判断是否是子代理任务。
func (t AgentTask) IsSubagent() bool {
	return t.SubagentDepth > 0
}

// AgentEvent 是一条 agent 事件。对应 AgentEvent。
type AgentEvent struct {
	Type    string
	Content string

	ToolCallID    string
	ToolName      string
	ToolArguments string

	Options      []string
	InputTokens  int
	OutputTokens int
	CachedTokens int
	Model        string

	Budget       map[string]any
	Context      map[string]any
	Cache        map[string]any
	Verification map[string]any

	Error      string
	Timestamp  float64
	TraceID    string
	SpanName   string
	DurationMS int
	Revision   int
}

// Dict 转成对外字典。
//
// 与 SubagentEvent.Dict 的取舍一致：空字段省略以减小传输量。
func (e AgentEvent) Dict() map[string]any {
	out := map[string]any{"type": e.Type}

	if e.Content != "" {
		out["content"] = e.Content
	}
	if e.ToolCallID != "" {
		out["tool_call_id"] = e.ToolCallID
	}
	if e.ToolName != "" {
		out["tool_name"] = e.ToolName
	}
	if e.ToolArguments != "" {
		out["tool_arguments"] = e.ToolArguments
	}
	if len(e.Options) > 0 {
		out["options"] = e.Options
	}
	if e.InputTokens > 0 {
		out["input_tokens"] = e.InputTokens
	}
	if e.OutputTokens > 0 {
		out["output_tokens"] = e.OutputTokens
	}
	if e.CachedTokens > 0 {
		out["cached_tokens"] = e.CachedTokens
	}
	if e.Model != "" {
		out["model"] = e.Model
	}
	if len(e.Budget) > 0 {
		out["budget"] = e.Budget
	}
	if len(e.Context) > 0 {
		out["context"] = e.Context
	}
	if len(e.Cache) > 0 {
		out["cache"] = e.Cache
	}
	if len(e.Verification) > 0 {
		out["verification"] = e.Verification
	}
	if e.Error != "" {
		out["error"] = e.Error
	}
	if e.TraceID != "" {
		out["trace_id"] = e.TraceID
	}
	if e.SpanName != "" {
		out["span_name"] = e.SpanName
	}
	if e.DurationMS > 0 {
		out["duration_ms"] = e.DurationMS
	}
	if e.Revision > 0 {
		out["revision"] = e.Revision
	}
	return out
}

// NewAgentEvent 构造一条事件。
//
// 时间戳在这里填：让调用方不必每次都写。
func NewAgentEvent(eventType string) AgentEvent {
	return AgentEvent{
		Type:      eventType,
		Timestamp: float64(time.Now().UnixNano()) / 1e9,
	}
}

// ApprovalTicket 是一次审批的凭据。对应 ApprovalTicket。
//
// **四元组是审批的最小充分信息**：知道是哪次调用（tool_call_id）、
// 哪个工具、参数哈希、哪一轮（turn_id），就能判断这次审批
// 是否仍然适用于当前的调用。
type ApprovalTicket struct {
	ToolCallID string `json:"tool_call_id"`
	ToolName   string `json:"tool_name"`
	ArgsHash   string `json:"args_hash"`
	TurnID     string `json:"turn_id"`
}

// ToJSON 序列化凭据。
//
// 对应 to_json。**键按字典序**（Go 的 json.Marshal 对 map 会排序，
// 但这里用结构体，字段顺序固定）——签名与比对时要求确定性。
func (t ApprovalTicket) ToJSON() (string, error) {
	encoded, err := marshalNoEscape(map[string]any{
		"tool_call_id": t.ToolCallID,
		"tool_name":    t.ToolName,
		"args_hash":    t.ArgsHash,
		"turn_id":      t.TurnID,
	})
	if err != nil {
		return "", err
	}
	return encoded, nil
}

// FromJSON 反序列化凭据。
//
// 对应 from_json。**任何异常都返回失败**（fail-closed）：
// 损坏的凭据不能被当成有效凭据——那会让一次未审批的调用通过。
func ApprovalTicketFromJSON(raw string) (ApprovalTicket, bool) {
	if raw == "" {
		return ApprovalTicket{}, false
	}

	var data map[string]any
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return ApprovalTicket{}, false
	}
	if data == nil {
		return ApprovalTicket{}, false
	}

	toolCallID := stringValue(data["tool_call_id"])
	if toolCallID == "" {
		return ApprovalTicket{}, false
	}

	return ApprovalTicket{
		ToolCallID: toolCallID,
		ToolName:   stringValue(data["tool_name"]),
		ArgsHash:   stringValue(data["args_hash"]),
		TurnID:     stringValue(data["turn_id"]),
	}, true
}

// 审批决策的三种取值。对应 DECISION_*。
const (
	// DecisionApprove 表示批准。
	DecisionApprove = "approve"
	// DecisionReject 表示拒绝。
	DecisionReject = "reject"
	// DecisionEdit 表示批准但修改了参数。
	DecisionEdit = "edit"
)

// ValidDecisions 是全部合法决策。
var ValidDecisions = []string{DecisionApprove, DecisionReject, DecisionEdit}

// IsValidDecision 判断决策是否合法。
func IsValidDecision(decision string) bool {
	for _, known := range ValidDecisions {
		if decision == known {
			return true
		}
	}
	return false
}

// ApprovalDecision 是一次审批决策。对应 ApprovalDecision。
type ApprovalDecision struct {
	Decision  string
	Arguments map[string]any
	Reason    string
	UserID    string
}

// Approved 判断是否算批准。
//
// 对应 approved 属性。**`edit` 也算批准**：用户改了参数后执行，
// 语义上是同意了这次操作。
func (d ApprovalDecision) Approved() bool {
	return d.Decision == DecisionApprove || d.Decision == DecisionEdit
}

// ToJSON 序列化决策。
func (d ApprovalDecision) ToJSON() (string, error) {
	payload := map[string]any{"decision": d.Decision}
	if d.Arguments != nil {
		payload["arguments"] = d.Arguments
	}
	if d.Reason != "" {
		payload["reason"] = d.Reason
	}
	if d.UserID != "" {
		payload["user_id"] = d.UserID
	}
	return marshalNoEscape(payload)
}

// ParseApprovalDecision 解析审批决策。
//
// 对应 from_raw。**要处理四种输入**：
//
//  1. nil / 空 → 失败
//  2. JSON 对象（`{...}` 开头）→ 取 decision 字段，必须在合法集合里
//  3. `"1"` / `"true"` → approve
//  4. `"0"` / `"false"` → reject
//
// 第 2 条里的「必须在合法集合里」是 fail-closed：一个写成
// `{"decision":"maybe"}` 的响应不能被当成批准。
func ParseApprovalDecision(raw any) (ApprovalDecision, bool) {
	if raw == nil {
		return ApprovalDecision{}, false
	}

	text := ""
	switch typed := raw.(type) {
	case []byte:
		text = string(typed)
	case string:
		text = typed
	default:
		text = fmt.Sprint(raw)
	}

	text = trimSpaceASCII(text)
	if text == "" {
		return ApprovalDecision{}, false
	}

	// JSON 形态
	if text[0] == '{' {
		var data map[string]any
		if err := json.Unmarshal([]byte(text), &data); err != nil {
			return ApprovalDecision{}, false
		}
		if data == nil {
			return ApprovalDecision{}, false
		}

		decision := stringValue(data["decision"])
		if !IsValidDecision(decision) {
			return ApprovalDecision{}, false
		}

		var arguments map[string]any
		if rawArgs, ok := data["arguments"].(map[string]any); ok {
			arguments = rawArgs
		}

		return ApprovalDecision{
			Decision:  decision,
			Arguments: arguments,
			Reason:    stringValue(data["reason"]),
			UserID:    stringValue(data["user_id"]),
		}, true
	}

	// 简写形态
	switch lowerASCII(text) {
	case "1", "true":
		return ApprovalDecision{Decision: DecisionApprove}, true
	case "0", "false":
		return ApprovalDecision{Decision: DecisionReject}, true
	}
	return ApprovalDecision{}, false
}

// trimSpaceASCII 去掉 ASCII 空白。
func trimSpaceASCII(text string) string {
	start, end := 0, len(text)
	for start < end && isASCIISpace(text[start]) {
		start++
	}
	for end > start && isASCIISpace(text[end-1]) {
		end--
	}
	return text[start:end]
}

func isASCIISpace(char byte) bool {
	return char == ' ' || char == '\t' || char == '\n' || char == '\r'
}

func lowerASCII(text string) string {
	out := make([]byte, 0, len(text))
	for i := 0; i < len(text); i++ {
		char := text[i]
		if char >= 'A' && char <= 'Z' {
			char += 'a' - 'A'
		}
		out = append(out, char)
	}
	return string(out)
}

// DescribeDecision 返回决策的一行摘要（便于日志）。
func DescribeDecision(decision ApprovalDecision) string {
	suffix := ""
	if decision.Reason != "" {
		suffix = "（" + decision.Reason + "）"
	}
	return decision.Decision + suffix
}
