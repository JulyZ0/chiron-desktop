package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

// ---------- 任务 ----------

func TestParseAgentTask(t *testing.T) {
	data := map[string]any{
		"task_id":       "task-1",
		"tenant_id":     float64(42),
		"user_id":       "u1",
		"session_id":    "s1",
		"content":       "帮我改代码",
		"turn_id":       "turn-1",
		"system_prompt": "你是助手",
		"max_turns":     float64(10),
	}

	task := ParseAgentTask(data)

	if task.ID != "task-1" || task.UserID != "u1" || task.SessionID != "s1" {
		t.Fatalf("基础字段不对：%+v", task)
	}
	if task.TenantID != 42 {
		t.Fatalf("tenant_id 不对：%d", task.TenantID)
	}
	if task.Content != "帮我改代码" {
		t.Fatalf("content 不对：%q", task.Content)
	}
	if task.MaxTurns != 10 {
		t.Fatalf("max_turns 不对：%d", task.MaxTurns)
	}
}

// **max_turns 缺失时用默认值**：0 会导致任务立刻结束。
func TestParseAgentTaskDefaultMaxTurns(t *testing.T) {
	task := ParseAgentTask(map[string]any{"task_id": "x"})

	if task.MaxTurns != DefaultMaxTurns {
		t.Fatalf("应用默认值 %d，实际 %d", DefaultMaxTurns, task.MaxTurns)
	}

	// 显式给 0 也用默认值
	task = ParseAgentTask(map[string]any{"max_turns": float64(0)})
	if task.MaxTurns != DefaultMaxTurns {
		t.Fatalf("0 应用默认值，实际 %d", task.MaxTurns)
	}
}

func TestParseAgentTaskNil(t *testing.T) {
	task := ParseAgentTask(nil)
	if task.MaxTurns != DefaultMaxTurns {
		t.Fatalf("nil 也应有默认轮数：%d", task.MaxTurns)
	}
}

// **tenant_id 的 bool 陷阱**：true 不该变成 1。
func TestParseAgentTaskBoolTenant(t *testing.T) {
	task := ParseAgentTask(map[string]any{"tenant_id": true})
	if task.TenantID != 0 {
		t.Fatalf("bool 不该转成整数：%d", task.TenantID)
	}
}

// 数字字符串也接受。
func TestParseAgentTaskStringTenant(t *testing.T) {
	task := ParseAgentTask(map[string]any{"tenant_id": "42"})
	if task.TenantID != 42 {
		t.Fatalf("数字字符串应接受：%d", task.TenantID)
	}
}

func TestAgentTaskAuthContext(t *testing.T) {
	task := AgentTask{ID: "t1", TenantID: 42, UserID: "u1", SessionID: "s1"}
	context := task.AuthContext()

	if context["tenant_id"] != int64(42) {
		t.Fatalf("tenant_id 不对：%v", context["tenant_id"])
	}
	if context["user_id"] != "u1" {
		t.Fatalf("user_id 不对：%v", context)
	}
}

func TestAgentTaskIsSubagent(t *testing.T) {
	main := AgentTask{SubagentDepth: 0}
	if main.IsSubagent() {
		t.Fatal("深度 0 不是子代理")
	}

	sub := AgentTask{SubagentDepth: 1}
	if !sub.IsSubagent() {
		t.Fatal("深度 1 是子代理")
	}
}

// ---------- 事件 ----------

func TestNewAgentEvent(t *testing.T) {
	event := NewAgentEvent("text")

	if event.Type != "text" {
		t.Fatalf("type 不对：%q", event.Type)
	}
	if event.Timestamp == 0 {
		t.Fatal("应自动填时间戳")
	}
}

// **空字段省略**：减小传输量。
func TestAgentEventDictOmitsEmpty(t *testing.T) {
	event := AgentEvent{Type: "text"}

	dict := event.Dict()
	if dict["type"] != "text" {
		t.Fatalf("type 不对：%v", dict)
	}
	// 空字段不该出现
	for _, key := range []string{
		"content", "tool_call_id", "tool_name", "options",
		"input_tokens", "model", "budget", "error",
	} {
		if _, exists := dict[key]; exists {
			t.Errorf("%q 不该出现：%v", key, dict)
		}
	}
}

func TestAgentEventDictWithFields(t *testing.T) {
	event := AgentEvent{
		Type:         "tool_call",
		Content:      "调用工具",
		ToolCallID:   "call-1",
		ToolName:     "read_file",
		Options:      []string{"a", "b"},
		InputTokens:  100,
		OutputTokens: 50,
		CachedTokens: 20,
		Model:        "gpt-4o",
		Budget:       map[string]any{"used": 100},
		Error:        "出错了",
		TraceID:      "trace-1",
		DurationMS:   250,
		Revision:     3,
	}

	dict := event.Dict()

	if dict["tool_call_id"] != "call-1" {
		t.Fatalf("tool_call_id 不对：%v", dict)
	}
	if dict["input_tokens"] != 100 {
		t.Fatalf("input_tokens 不对：%v", dict)
	}
	if dict["cached_tokens"] != 20 {
		t.Fatalf("cached_tokens 不对：%v", dict)
	}
	if dict["duration_ms"] != 250 {
		t.Fatalf("duration_ms 不对：%v", dict)
	}
	if dict["revision"] != 3 {
		t.Fatalf("revision 不对：%v", dict)
	}
}

// ---------- 审批凭据 ----------

func TestApprovalTicketRoundTrip(t *testing.T) {
	ticket := ApprovalTicket{
		ToolCallID: "call-1",
		ToolName:   "write_file",
		ArgsHash:   "abc123",
		TurnID:     "turn-1",
	}

	encoded, err := ticket.ToJSON()
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	restored, ok := ApprovalTicketFromJSON(encoded)
	if !ok {
		t.Fatal("应能还原")
	}
	if restored != ticket {
		t.Fatalf("往返不一致：%+v vs %+v", restored, ticket)
	}
}

// **任何异常都返回失败**（fail-closed）：损坏的凭据不能被当成有效凭据。
func TestApprovalTicketFromJSONFailClosed(t *testing.T) {
	invalid := []string{
		"",
		"not json",
		"{}",
		`{"tool_name":"x"}`,   // 缺 tool_call_id
		`{"tool_call_id":""}`, // 空 tool_call_id
		`[1,2,3]`,             // 不是对象
	}

	for _, raw := range invalid {
		if _, ok := ApprovalTicketFromJSON(raw); ok {
			t.Errorf("%q 不该被接受", raw)
		}
	}
}

// ---------- 审批决策 ----------

func TestApprovedProperty(t *testing.T) {
	// approve 算批准
	if !(ApprovalDecision{Decision: DecisionApprove}).Approved() {
		t.Fatal("approve 应算批准")
	}
	// **edit 也算批准**：用户改了参数后执行，语义上是同意了
	if !(ApprovalDecision{Decision: DecisionEdit}).Approved() {
		t.Fatal("edit 应算批准")
	}
	// reject 不算
	if (ApprovalDecision{Decision: DecisionReject}).Approved() {
		t.Fatal("reject 不该算批准")
	}
}

func TestIsValidDecision(t *testing.T) {
	for _, decision := range []string{"approve", "reject", "edit"} {
		if !IsValidDecision(decision) {
			t.Errorf("%q 应合法", decision)
		}
	}
	for _, decision := range []string{"", "maybe", "APPROVE"} {
		if IsValidDecision(decision) {
			t.Errorf("%q 不该合法", decision)
		}
	}
}

// JSON 形态。
func TestParseApprovalDecisionJSON(t *testing.T) {
	raw := `{"decision":"approve","reason":"看起来没问题","user_id":"u1"}`
	decision, ok := ParseApprovalDecision(raw)

	if !ok {
		t.Fatal("应能解析")
	}
	if decision.Decision != DecisionApprove {
		t.Fatalf("决策不对：%q", decision.Decision)
	}
	if decision.Reason != "看起来没问题" {
		t.Fatalf("reason 不对：%q", decision.Reason)
	}
	if decision.UserID != "u1" {
		t.Fatalf("user_id 不对：%q", decision.UserID)
	}
}

// edit 带参数。
func TestParseApprovalDecisionEdit(t *testing.T) {
	raw := `{"decision":"edit","arguments":{"path":"b.txt"}}`
	decision, ok := ParseApprovalDecision(raw)

	if !ok {
		t.Fatal("应能解析")
	}
	if decision.Decision != DecisionEdit {
		t.Fatalf("决策不对：%q", decision.Decision)
	}
	if decision.Arguments["path"] != "b.txt" {
		t.Fatalf("参数不对：%v", decision.Arguments)
	}
	if !decision.Approved() {
		t.Fatal("edit 应算批准")
	}
}

// **简写形态**。
func TestParseApprovalDecisionShorthand(t *testing.T) {
	approvals := []string{"1", "true", "TRUE", " 1 "}
	for _, raw := range approvals {
		decision, ok := ParseApprovalDecision(raw)
		if !ok {
			t.Errorf("%q 应能解析", raw)
			continue
		}
		if decision.Decision != DecisionApprove {
			t.Errorf("%q 应解析成 approve，实际 %q", raw, decision.Decision)
		}
	}

	rejects := []string{"0", "false", "FALSE", " 0 "}
	for _, raw := range rejects {
		decision, ok := ParseApprovalDecision(raw)
		if !ok {
			t.Errorf("%q 应能解析", raw)
			continue
		}
		if decision.Decision != DecisionReject {
			t.Errorf("%q 应解析成 reject，实际 %q", raw, decision.Decision)
		}
	}
}

// 字节形态。
func TestParseApprovalDecisionBytes(t *testing.T) {
	decision, ok := ParseApprovalDecision([]byte(`{"decision":"reject"}`))
	if !ok {
		t.Fatal("应能解析字节")
	}
	if decision.Decision != DecisionReject {
		t.Fatalf("决策不对：%q", decision.Decision)
	}
}

// **fail-closed**：非法决策不能被当成批准。
func TestParseApprovalDecisionFailClosed(t *testing.T) {
	invalid := []any{
		nil,
		"",
		"   ",
		`{"decision":"maybe"}`, // 非法决策
		`{"decision":""}`,      // 空决策
		`{"reason":"x"}`,       // 缺 decision
		`{bad json`,            // 坏 JSON
		`[1,2,3]`,              // 不是对象开头 → 走简写分支 → 不匹配
		"maybe",
		"2",
	}

	for _, raw := range invalid {
		if _, ok := ParseApprovalDecision(raw); ok {
			t.Errorf("%v 不该被接受", raw)
		}
	}
}

func TestApprovalDecisionRoundTrip(t *testing.T) {
	original := ApprovalDecision{
		Decision:  DecisionEdit,
		Arguments: map[string]any{"path": "a.txt"},
		Reason:    "改个路径",
		UserID:    "u1",
	}

	encoded, err := original.ToJSON()
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	restored, ok := ParseApprovalDecision(encoded)
	if !ok {
		t.Fatal("应能还原")
	}
	if restored.Decision != original.Decision {
		t.Fatalf("决策不一致：%q vs %q", restored.Decision, original.Decision)
	}
	if restored.Arguments["path"] != "a.txt" {
		t.Fatalf("参数丢失：%v", restored.Arguments)
	}
}

// 空字段不输出。
func TestApprovalDecisionToJSONOmitsEmpty(t *testing.T) {
	decision := ApprovalDecision{Decision: DecisionApprove}

	encoded, err := decision.ToJSON()
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	if strings.Contains(encoded, "reason") {
		t.Fatalf("空 reason 不该输出：%q", encoded)
	}
	if strings.Contains(encoded, "arguments") {
		t.Fatalf("nil arguments 不该输出：%q", encoded)
	}
}

func TestDescribeDecision(t *testing.T) {
	desc := DescribeDecision(ApprovalDecision{Decision: DecisionApprove})
	if desc != "approve" {
		t.Fatalf("描述不对：%q", desc)
	}

	desc = DescribeDecision(ApprovalDecision{Decision: DecisionReject, Reason: "太危险"})
	if !strings.Contains(desc, "太危险") {
		t.Fatalf("应含原因：%q", desc)
	}
}

// ---------- 结果分层 ----------

func TestClassifyResultSize(t *testing.T) {
	// 小于 16KB → inline
	small := strings.Repeat("x", 1000)
	if got := ClassifyResultSize(small); got != ResultTierInline {
		t.Fatalf("小结果应是 inline：%q", got)
	}

	// 16KB-256KB → compact
	medium := strings.Repeat("x", ResultInlineLimit+100)
	if got := ClassifyResultSize(medium); got != ResultTierCompact {
		t.Fatalf("中等结果应是 compact：%q", got)
	}

	// 超 256KB → ref_only
	large := strings.Repeat("x", ResultSummaryLimit+100)
	if got := ClassifyResultSize(large); got != ResultTierRefOnly {
		t.Fatalf("大结果应是 ref_only：%q", got)
	}
}

// **按字节数分层**：中文一字三字节。
func TestClassifyResultSizeBytes(t *testing.T) {
	// 6000 个中文 = 18000 字节 > 16KB
	chinese := strings.Repeat("中", 6000)
	if got := ClassifyResultSize(chinese); got != ResultTierCompact {
		t.Fatalf("应按字节分层，实际 %q", got)
	}
}

// ---------- 压缩策略 ----------

// JSON 对象走 JSON 策略。
func TestCompactResultJSONObject(t *testing.T) {
	text := `{"name":"test","value":42,"nested":{"a":1}}`

	result := CompactResult(text, 3000)

	if result.Strategy != StrategyJSON {
		t.Fatalf("应是 json 策略：%q", result.Strategy)
	}
	if !strings.Contains(result.Text, "dict") {
		t.Fatalf("应说明是 dict：%q", result.Text)
	}
	// 应含键名
	for _, key := range []string{"name", "value", "nested"} {
		if !strings.Contains(result.Text, key) {
			t.Errorf("应含键 %q：%q", key, result.Text)
		}
	}
}

// JSON 数组走 JSON 策略。
func TestCompactResultJSONArray(t *testing.T) {
	text := `[1,2,3,4,5]`

	result := CompactResult(text, 3000)

	if result.Strategy != StrategyJSON {
		t.Fatalf("应是 json 策略：%q", result.Strategy)
	}
	if !strings.Contains(result.Text, "数组") {
		t.Fatalf("应说明是数组：%q", result.Text)
	}
	if !strings.Contains(result.Text, "5 项") {
		t.Fatalf("应含项数：%q", result.Text)
	}
}

// **只保留形状不保留值**。
func TestCompactResultJSONShape(t *testing.T) {
	text := `{"big":{"a":1,"b":2,"c":3},"list":[1,2,3,4,5]}`

	result := CompactResult(text, 3000)

	// 应说明是 object(3 keys)
	if !strings.Contains(result.Text, "object(3 keys)") {
		t.Fatalf("应说明形状：%q", result.Text)
	}
	// 应说明 array(5)
	if !strings.Contains(result.Text, "array(5)") {
		t.Fatalf("应说明数组长度：%q", result.Text)
	}
}

// 行摘要。
func TestCompactResultLines(t *testing.T) {
	var builder strings.Builder
	builder.WriteString("开始处理\n")
	builder.WriteString("步骤 1\n")
	builder.WriteString("步骤 2\n")
	builder.WriteString("步骤 3\n")
	builder.WriteString("步骤 4\n")
	builder.WriteString("ERROR: 出错了\n")
	builder.WriteString("步骤 5\n")
	builder.WriteString("步骤 6\n")
	builder.WriteString("完成\n")

	result := CompactResult(builder.String(), 3000)

	if result.Strategy != StrategyLines {
		t.Fatalf("应是 lines 策略：%q", result.Strategy)
	}
	// 应含开头
	if !strings.Contains(result.Text, "开始处理") {
		t.Fatalf("应含开头：%q", result.Text)
	}
	// **应含关键行**
	if !strings.Contains(result.Text, "ERROR: 出错了") {
		t.Fatalf("应含关键行：%q", result.Text)
	}
	// 应含结尾
	if !strings.Contains(result.Text, "完成") {
		t.Fatalf("应含结尾：%q", result.Text)
	}
	// 应说明总行数
	if !strings.Contains(result.Text, "共 9 行") {
		t.Fatalf("应含总行数：%q", result.Text)
	}
}

// 中文关键词也要认。
func TestCompactResultChineseKeywords(t *testing.T) {
	var builder strings.Builder
	builder.WriteString("第一行\n")
	builder.WriteString("第二行\n")
	builder.WriteString("第三行\n")
	builder.WriteString("第四行\n")
	builder.WriteString("第五行\n")
	builder.WriteString("错误：文件不存在\n")
	builder.WriteString("第六行\n")
	builder.WriteString("第七行\n")

	result := CompactResult(builder.String(), 3000)

	if !strings.Contains(result.Text, "错误：文件不存在") {
		t.Fatalf("应识别中文关键词：%q", result.Text)
	}
}

// 没有关键行时明确说明。
func TestCompactResultNoImportantLines(t *testing.T) {
	var builder strings.Builder
	for i := 0; i < 10; i++ {
		builder.WriteString("普通行\n")
	}

	result := CompactResult(builder.String(), 3000)

	if !strings.Contains(result.Text, "无 error/warn/失败 命中") {
		t.Fatalf("应说明没有关键行：%q", result.Text)
	}
}

// 路径列表走路径策略。
func TestCompactResultPaths(t *testing.T) {
	var builder strings.Builder
	for i := 0; i < 10; i++ {
		builder.WriteString("src/dir1/file" + string(rune('a'+i)) + ".py\n")
	}
	for i := 0; i < 5; i++ {
		builder.WriteString("test/dir2/test" + string(rune('a'+i)) + ".py\n")
	}

	result := CompactResult(builder.String(), 3000)

	if result.Strategy != StrategyPaths {
		t.Fatalf("应是 paths 策略：%q", result.Strategy)
	}
	// 应按目录聚合
	if !strings.Contains(result.Text, "src/dir1") {
		t.Fatalf("应含目录：%q", result.Text)
	}
	if !strings.Contains(result.Text, "15 项") {
		t.Fatalf("应含总数：%q", result.Text)
	}
}

// 短文本走头尾截断。
func TestCompactResultHeadTail(t *testing.T) {
	text := strings.Repeat("x", 5000)

	result := CompactResult(text, 1000)

	if result.Strategy != StrategyHeadTail {
		t.Fatalf("应是 head_tail 策略：%q", result.Strategy)
	}
	if result.ClipReason != ClipHeadTail {
		t.Fatalf("截断原因不对：%q", result.ClipReason)
	}
	// 应说明省略量
	if !strings.Contains(result.Text, "省略 4000 字符") {
		t.Fatalf("应说明省略量：%q", result.Text)
	}
}

// 短文本不截断。
func TestCompactResultNoClip(t *testing.T) {
	text := "短文本"

	result := CompactResult(text, 3000)

	if result.ClipReason != ClipNone {
		t.Fatalf("不该截断：%q", result.ClipReason)
	}
	if result.Text != text {
		t.Fatalf("应原样：%q", result.Text)
	}
}

// 记录原始字节数。
func TestCompactResultOriginalBytes(t *testing.T) {
	text := strings.Repeat("中", 1000) // 3000 字节

	result := CompactResult(text, 100)

	if result.OriginalBytes != 3000 {
		t.Fatalf("原始字节数不对：%d", result.OriginalBytes)
	}
}

// **键名排序保证确定性**。
func TestCompactResultJSONDeterministic(t *testing.T) {
	text := `{"z":1,"a":2,"m":3}`

	first := CompactResult(text, 3000).Text
	second := CompactResult(text, 3000).Text

	if first != second {
		t.Fatalf("同样的输入应得同样的输出：%q vs %q", first, second)
	}

	// 键应按字典序
	aIndex := strings.Index(first, "a:")
	mIndex := strings.Index(first, "m:")
	zIndex := strings.Index(first, "z:")
	if !(aIndex < mIndex && mIndex < zIndex) {
		t.Fatalf("键应按字典序：%d %d %d", aIndex, mIndex, zIndex)
	}
}

func TestSummarizeResult(t *testing.T) {
	text := strings.Repeat("x", 5000)
	summary := SummarizeResult(text, 100)

	if len([]rune(summary)) >= 5000 {
		t.Fatalf("应压缩：%d", len([]rune(summary)))
	}
}

func TestCompactionDict(t *testing.T) {
	compaction := Compaction{
		Text:          "摘要",
		Tier:          ResultTierCompact,
		Strategy:      StrategyLines,
		ClipReason:    ClipNone,
		OriginalBytes: 1000,
	}

	dict := compaction.Dict()
	if dict["tier"] != ResultTierCompact {
		t.Fatalf("tier 不对：%v", dict)
	}
	if dict["original_bytes"] != 1000 {
		t.Fatalf("original_bytes 不对：%v", dict)
	}
}

// ---------- 辅助函数 ----------

func TestToInt64Value(t *testing.T) {
	cases := []struct {
		value any
		want  int64
	}{
		{42, 42},
		{int64(7), 7},
		{float64(9), 9},
		{"5", 5},
		{"abc", 0},
		{true, 0}, // bool 不算
		{nil, 0},
	}

	for _, c := range cases {
		if got := toInt64Value(c.value); got != c.want {
			t.Errorf("toInt64Value(%v) = %d，期望 %d", c.value, got, c.want)
		}
	}
}

func TestStringValue(t *testing.T) {
	if got := stringValue("text"); got != "text" {
		t.Fatalf("应取值：%q", got)
	}
	if got := stringValue(42); got != "" {
		t.Fatalf("非字符串应返回空：%q", got)
	}
	if got := stringValue(nil); got != "" {
		t.Fatalf("nil 应返回空：%q", got)
	}
}

// ---------- 端到端 ----------

// 任务 → 事件 → 决策的完整链路。
func TestRuntimeEndToEnd(t *testing.T) {
	// 1. 解析任务
	task := ParseAgentTask(map[string]any{
		"task_id":    "task-1",
		"tenant_id":  float64(1),
		"user_id":    "u1",
		"session_id": "s1",
		"content":    "改代码",
	})

	// 2. 构造事件
	event := NewAgentEvent("tool_call")
	event.ToolCallID = "call-1"
	event.ToolName = "write_file"
	event.Content = "准备写文件"

	dict := event.Dict()

	// 3. 构造审批凭据
	ticket := ApprovalTicket{
		ToolCallID: event.ToolCallID,
		ToolName:   event.ToolName,
		ArgsHash:   ArgsHash(event.ToolName, map[string]any{"path": "a.txt"}),
		TurnID:     "turn-1",
	}

	encoded, err := ticket.ToJSON()
	if err != nil {
		t.Fatalf("凭据序列化失败：%v", err)
	}

	restored, ok := ApprovalTicketFromJSON(encoded)
	if !ok {
		t.Fatalf("凭据还原失败：%q", encoded)
	}
	if restored.ToolCallID != "call-1" {
		t.Fatalf("凭据不一致：%+v", restored)
	}

	// 4. 解析决策
	decision, ok := ParseApprovalDecision(`{"decision":"approve"}`)
	if !ok {
		t.Fatal("决策解析失败")
	}
	if !decision.Approved() {
		t.Fatal("应批准")
	}

	// 5. 压缩工具结果
	result := CompactResult(strings.Repeat("x", 5000), 500)
	if result.OriginalBytes != 5000 {
		t.Fatalf("压缩记录不对：%d", result.OriginalBytes)
	}

	_ = task
	_ = dict
}

// JSON 数字解码后是 float64，验证这条链路。
func TestJSONNumbersAsFloat64(t *testing.T) {
	var parsed map[string]any
	if err := json.Unmarshal([]byte(`{"n":42}`), &parsed); err != nil {
		t.Fatalf("解析失败：%v", err)
	}

	if _, ok := parsed["n"].(float64); !ok {
		t.Fatalf("JSON 数字应是 float64：%T", parsed["n"])
	}

	// 经过 toInt64Value 后变成整数
	if got := toInt64Value(parsed["n"]); got != 42 {
		t.Fatalf("转换失败：%d", got)
	}
}
