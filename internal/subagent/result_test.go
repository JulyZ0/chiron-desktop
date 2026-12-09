package subagent

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// ---------- 访问子句 ----------

func TestRunAccessClause(t *testing.T) {
	checks := []string{
		"tenant_id = $2",
		"user_id = $3 OR user_id IS NULL", // 本人或公开
		"root_session_id = $4",
	}
	for _, check := range checks {
		if !strings.Contains(RunAccessClause, check) {
			t.Errorf("子句应含 %q", check)
		}
	}

	// 参数从 $2 开始（$1 是 run_id）
	if strings.Contains(RunAccessClause, "$1") {
		t.Fatal("不该占用 $1")
	}
}

// SQL 里应拼上访问子句。
func TestRunSQLsIncludeAccessClause(t *testing.T) {
	for name, sql := range map[string]string{
		"ReadRunSQL":  ReadRunSQL,
		"RerunRunSQL": RerunRunSQL,
	} {
		if !strings.Contains(sql, "tenant_id = $2") {
			t.Errorf("%s 应含访问子句", name)
		}
		if !strings.Contains(sql, "WHERE id = $1") {
			t.Errorf("%s 应以 run_id 为 $1", name)
		}
	}

	// 步骤查询不做访问控制（头已过滤过）
	if strings.Contains(ReadStepsSQL, "tenant_id") {
		t.Fatal("步骤查询不该重复访问控制")
	}
	if !strings.Contains(ReadStepsSQL, "ORDER BY seq") {
		t.Fatal("步骤查询应按 seq 排序")
	}
}

// ---------- 结果读取常量 ----------

func TestResultConstants(t *testing.T) {
	if StepReadMaxChars != 8000 {
		t.Fatalf("单步上限应为 8000，实际 %d", StepReadMaxChars)
	}
	if DefaultReadMaxSteps != 50 {
		t.Fatalf("默认步数应为 50，实际 %d", DefaultReadMaxSteps)
	}
	if MaxReadMaxSteps != 200 {
		t.Fatalf("步数上限应为 200，实际 %d", MaxReadMaxSteps)
	}
}

func TestClampReadMaxSteps(t *testing.T) {
	if got := ClampReadMaxSteps(0); got != DefaultReadMaxSteps {
		t.Fatalf("0 应用默认：%d", got)
	}
	if got := ClampReadMaxSteps(-5); got != DefaultReadMaxSteps {
		t.Fatalf("负数应用默认：%d", got)
	}
	if got := ClampReadMaxSteps(1); got != 1 {
		t.Fatalf("1 应保留：%d", got)
	}
	if got := ClampReadMaxSteps(100); got != 100 {
		t.Fatalf("100 应保留：%d", got)
	}
	if got := ClampReadMaxSteps(500); got != MaxReadMaxSteps {
		t.Fatalf("超上限应夹到 %d：%d", MaxReadMaxSteps, got)
	}
}

// ---------- 步骤映射 ----------

func TestMapSubagentStepRow(t *testing.T) {
	row := map[string]any{
		"seq":          int64(3),
		"kind":         "tool_call",
		"role":         "assistant",
		"tool_name":    "read_file",
		"tool_call_id": "call-1",
		"content":      "读取了 a.txt",
		"truncated":    false,
	}

	step := MapSubagentStepRow(row)

	if step.Seq != 3 {
		t.Fatalf("seq 不对：%d", step.Seq)
	}
	if step.Kind != "tool_call" {
		t.Fatalf("kind 不对：%q", step.Kind)
	}
	if step.Tool != "read_file" {
		t.Fatalf("tool 不对：%q", step.Tool)
	}
	if step.Truncated {
		t.Fatal("不该标记截断")
	}
}

// **truncated 有两个来源**。
func TestMapSubagentStepRowTruncated(t *testing.T) {
	// 来源 1：数据库标记
	row := map[string]any{"seq": int64(1), "content": "短", "truncated": true}
	if step := MapSubagentStepRow(row); !step.Truncated {
		t.Fatal("库里标记的要算")
	}

	// 来源 2：本次读取截断
	long := strings.Repeat("x", StepReadMaxChars+100)
	row = map[string]any{"seq": int64(1), "content": long}
	step := MapSubagentStepRow(row)
	if !step.Truncated {
		t.Fatal("本次截断的也要算")
	}
	if len([]rune(step.Content)) != StepReadMaxChars {
		t.Fatalf("应截到 %d，实际 %d", StepReadMaxChars, len([]rune(step.Content)))
	}
}

// **按 rune 截断**。
func TestMapSubagentStepRowChinese(t *testing.T) {
	long := strings.Repeat("中", StepReadMaxChars+50)
	row := map[string]any{"seq": int64(1), "content": long}

	step := MapSubagentStepRow(row)

	if len([]rune(step.Content)) != StepReadMaxChars {
		t.Fatalf("应按 rune 截到 %d，实际 %d", StepReadMaxChars, len([]rune(step.Content)))
	}
	if !strings.HasPrefix(step.Content, "中") {
		t.Fatal("不该破坏字符")
	}
}

// NULL 值兜底。
func TestMapSubagentStepRowNil(t *testing.T) {
	row := map[string]any{"seq": nil, "kind": nil, "content": nil}

	step := MapSubagentStepRow(row)

	if step.Seq != 0 || step.Kind != "" || step.Content != "" {
		t.Fatalf("应全部兜底：%+v", step)
	}
}

func TestSubagentStepDict(t *testing.T) {
	step := SubagentStep{Seq: 1, Kind: "k", Role: "r", Tool: "t", Content: "c", Truncated: true}

	dict := step.Dict()
	if dict["seq"] != 1 {
		t.Fatalf("seq 不对：%v", dict)
	}
	if dict["truncated"] != true {
		t.Fatalf("truncated 不对：%v", dict)
	}
}

// ---------- 产物解析 ----------

// **解析失败时原样返回**：形状不对时原始字符串更有用。
func TestParseArtifacts(t *testing.T) {
	// 正常 JSON
	got := ParseArtifacts(`{"files":["a.txt"]}`)
	object, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("应解析成字典：%v", got)
	}
	if object["files"] == nil {
		t.Fatalf("内容丢失：%v", object)
	}

	// 已是字典
	original := map[string]any{"a": 1}
	if got := ParseArtifacts(original); got == nil {
		t.Fatal("不该丢掉")
	}

	// **坏 JSON 原样返回**
	bad := "not json"
	if got := ParseArtifacts(bad); got != bad {
		t.Fatalf("坏 JSON 应原样返回：%v", got)
	}

	// 空字符串
	if got := ParseArtifacts(""); got != nil {
		t.Fatalf("空串应返回 nil：%v", got)
	}

	// nil
	if got := ParseArtifacts(nil); got != nil {
		t.Fatalf("nil 应返回 nil：%v", got)
	}
}

// ---------- 结果构造 ----------

func TestBuildSubagentRunResult(t *testing.T) {
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	row := map[string]any{
		"id":             "run-1",
		"status":         "completed",
		"profile_name":   "reviewer",
		"summary":        "完成了",
		"input_tokens":   int64(1000),
		"output_tokens":  int64(500),
		"steps":          int64(8),
		"redacted_count": int64(2),
		"error":          "",
		"created_at":     created,
		"artifacts":      `{"files":["a.txt"]}`,
	}

	stepRows := []map[string]any{
		{"seq": int64(1), "kind": "tool_call", "content": "第一步"},
		{"seq": int64(2), "kind": "tool_result", "content": "第二步"},
	}

	result := BuildSubagentRunResult(row, stepRows, true)

	if result.RunID != "run-1" {
		t.Fatalf("run_id 不对：%q", result.RunID)
	}
	if result.InputTokens != 1000 {
		t.Fatalf("token 不对：%d", result.InputTokens)
	}
	if result.RedactedCount != 2 {
		t.Fatalf("脱敏数不对：%d", result.RedactedCount)
	}
	if len(result.StepList) != 2 {
		t.Fatalf("应有 2 步：%d", len(result.StepList))
	}
	if result.Artifacts == nil {
		t.Fatal("产物应解析")
	}
}

// **include_steps 为假时不带 steps**（nil 与空切片要区分）。
func TestBuildSubagentRunResultNoSteps(t *testing.T) {
	row := map[string]any{"id": "run-1", "status": "completed"}

	result := BuildSubagentRunResult(row, nil, false)

	if result.StepList != nil {
		t.Fatalf("不该有步骤：%v", result.StepList)
	}

	dict := result.Dict()
	if _, exists := dict["steps"]; exists {
		t.Fatalf("字典里不该有 steps：%v", dict)
	}
}

// **include_steps 为真但没步骤时给空切片**。
func TestBuildSubagentRunResultEmptySteps(t *testing.T) {
	row := map[string]any{"id": "run-1", "status": "completed"}

	result := BuildSubagentRunResult(row, nil, true)

	if result.StepList == nil {
		t.Fatal("应是空切片而不是 nil")
	}
	if len(result.StepList) != 0 {
		t.Fatalf("应是空的：%v", result.StepList)
	}

	dict := result.Dict()
	if _, exists := dict["steps"]; !exists {
		t.Fatal("字典里应有 steps")
	}
}

// 产物为空时不带。
func TestBuildSubagentRunResultNoArtifacts(t *testing.T) {
	row := map[string]any{"id": "run-1", "artifacts": nil}

	result := BuildSubagentRunResult(row, nil, false)

	if result.Artifacts != nil {
		t.Fatalf("不该有产物：%v", result.Artifacts)
	}
	if _, exists := result.Dict()["artifacts"]; exists {
		t.Fatal("字典里不该有 artifacts")
	}
}

func TestSubagentRunResultDictError(t *testing.T) {
	result := SubagentRunResult{ErrMsg: "run_id is required"}

	dict := result.Dict()
	if dict["error"] != "run_id is required" {
		t.Fatalf("error 不对：%v", dict)
	}
	// 失败时只输出 error
	if len(dict) != 1 {
		t.Fatalf("失败时只该有 error：%v", dict)
	}
}

func TestFormatRunNotFound(t *testing.T) {
	msg := FormatRunNotFound("run-9")

	if !strings.HasPrefix(msg, ErrRunNotFoundPrefix) {
		t.Fatalf("应含前缀：%q", msg)
	}
	if !strings.Contains(msg, "run-9") {
		t.Fatalf("应含 ID：%q", msg)
	}
}

func TestDescribeRunResult(t *testing.T) {
	// 错误
	desc := DescribeRunResult(SubagentRunResult{ErrMsg: "出错了"})
	if !strings.Contains(desc, "error") {
		t.Fatalf("应说明错误：%q", desc)
	}

	// 正常
	desc = DescribeRunResult(SubagentRunResult{
		RunID: "run-1", Status: "completed", Steps: 5,
		StepList: []SubagentStep{{Seq: 1}},
	})
	if !strings.Contains(desc, "run=run-1") {
		t.Fatalf("应含 ID：%q", desc)
	}
	if !strings.Contains(desc, "loaded=1") {
		t.Fatalf("应含加载数：%q", desc)
	}
}

// ---------- 重跑常量 ----------

func TestRerunConstants(t *testing.T) {
	if len(RerunnableStatuses) != 5 {
		t.Fatalf("应有 5 种可重跑状态：%v", RerunnableStatuses)
	}

	// **包含 partial**
	if !IsRerunnable("partial") {
		t.Fatal("partial 应可重跑")
	}
	// **不包含 running**
	if IsRerunnable("running") {
		t.Fatal("running 不该可重跑")
	}

	for _, status := range []string{"completed", "failed", "cancelled", "lost"} {
		if !IsRerunnable(status) {
			t.Errorf("%q 应可重跑", status)
		}
	}

	if RerunMaxDepth != 3 {
		t.Fatalf("最大深度应为 3，实际 %d", RerunMaxDepth)
	}
}

// ---------- 重跑校验 ----------

// **五项检查，顺序不可换**。
func TestValidateRerunTarget(t *testing.T) {
	validRow := map[string]any{"id": "run-1", "status": "completed"}

	// 全部通过
	row, refusal := ValidateRerunTarget("run-1", "s1", true, validRow)
	if refusal != nil {
		t.Fatalf("不该拒绝：%+v", refusal)
	}
	if row == nil {
		t.Fatal("应返回行")
	}

	// 1. 缺 run_id
	_, refusal = ValidateRerunTarget("", "s1", true, validRow)
	if refusal == nil || refusal.Code != RerunCodeInvalid {
		t.Fatalf("应是 invalid：%+v", refusal)
	}
	if refusal.Status != 400 {
		t.Fatalf("状态码应是 400：%d", refusal.Status)
	}

	// 2. 缺会话
	_, refusal = ValidateRerunTarget("run-1", "", true, validRow)
	if refusal == nil || refusal.Code != RerunCodeNoSession {
		t.Fatalf("应是 no_session：%+v", refusal)
	}
	if !strings.Contains(refusal.Message, "must be dispatched into a session") {
		t.Fatalf("应说明：%q", refusal.Message)
	}

	// 3. 存储不可用
	_, refusal = ValidateRerunTarget("run-1", "s1", false, validRow)
	if refusal == nil || refusal.Code != RerunCodeStoreUnavailable {
		t.Fatalf("应是 store_unavailable：%+v", refusal)
	}

	// 4. 找不到
	_, refusal = ValidateRerunTarget("run-9", "s1", true, nil)
	if refusal == nil || refusal.Code != RerunCodeNotFound {
		t.Fatalf("应是 not_found：%+v", refusal)
	}
	if refusal.Status != 404 {
		t.Fatalf("状态码应是 404：%d", refusal.Status)
	}

	// 5. 状态不可重跑
	runningRow := map[string]any{"id": "run-1", "status": "running"}
	_, refusal = ValidateRerunTarget("run-1", "s1", true, runningRow)
	if refusal == nil || refusal.Code != RerunCodeNotTerminal {
		t.Fatalf("应是 run_not_terminal：%+v", refusal)
	}
	if !strings.Contains(refusal.Message, "already has an owner") {
		t.Fatalf("应说明有主：%q", refusal.Message)
	}
}

// 空白 ID 视同缺失。
func TestValidateRerunTargetWhitespace(t *testing.T) {
	_, refusal := ValidateRerunTarget("   ", "s1", true, nil)
	if refusal == nil || refusal.Code != RerunCodeInvalid {
		t.Fatalf("空白应视同缺失：%+v", refusal)
	}

	_, refusal = ValidateRerunTarget("run-1", "   ", true, nil)
	if refusal == nil || refusal.Code != RerunCodeNoSession {
		t.Fatalf("空白会话应视同缺失：%+v", refusal)
	}
}

// ---------- 任务解析 ----------

// **覆盖值优先，其次用存下来的**。
func TestResolveRerunTask(t *testing.T) {
	row := map[string]any{"task": "存下来的任务"}

	// 覆盖值优先
	task, refusal := ResolveRerunTask("run-1", "覆盖任务", row)
	if refusal != nil {
		t.Fatalf("不该拒绝：%+v", refusal)
	}
	if task != "覆盖任务" {
		t.Fatalf("应用覆盖值：%q", task)
	}

	// 无覆盖时用存下来的
	task, refusal = ResolveRerunTask("run-1", "", row)
	if refusal != nil {
		t.Fatalf("不该拒绝：%+v", refusal)
	}
	if task != "存下来的任务" {
		t.Fatalf("应用存的值：%q", task)
	}

	// 都没有
	_, refusal = ResolveRerunTask("run-1", "", map[string]any{"task": ""})
	if refusal == nil || refusal.Code != RerunCodeTaskMissing {
		t.Fatalf("应是 task_missing：%+v", refusal)
	}
	if !strings.Contains(refusal.Message, "resend the task") {
		t.Fatalf("应给出指引：%q", refusal.Message)
	}
}

// ---------- 深度计算 ----------

// **重跑深度不超过 MAX_DEPTH-1**。
func TestResolveRerunDepth(t *testing.T) {
	// 正常
	if got := ResolveRerunDepth(map[string]any{"depth": int64(1)}); got != 1 {
		t.Fatalf("应是 1：%d", got)
	}

	// **超上限要夹**
	if got := ResolveRerunDepth(map[string]any{"depth": int64(5)}); got != RerunMaxDepth-1 {
		t.Fatalf("应夹到 %d：%d", RerunMaxDepth-1, got)
	}

	// 缺失 → 1
	if got := ResolveRerunDepth(map[string]any{}); got != 1 {
		t.Fatalf("缺失应用 1：%d", got)
	}

	// 0 或负数 → 1
	if got := ResolveRerunDepth(map[string]any{"depth": int64(0)}); got != 1 {
		t.Fatalf("0 应用 1：%d", got)
	}
	if got := ResolveRerunDepth(map[string]any{"depth": int64(-1)}); got != 1 {
		t.Fatalf("负数应用 1：%d", got)
	}
}

// ---------- 载荷构造 ----------

// **dispatch 缺 run_id 要拒绝**。
func TestBuildRerunPayload(t *testing.T) {
	// 正常
	payload, refusal := BuildRerunPayload("run-1", map[string]any{
		"run_id":  "run-2",
		"profile": "reviewer",
	}, 1)

	if refusal != nil {
		t.Fatalf("不该拒绝：%+v", refusal)
	}
	if payload.NewRunID != "run-2" {
		t.Fatalf("新 ID 不对：%q", payload.NewRunID)
	}

	dict := payload.Dict()
	if dict["rerun_of"] != "run-1" {
		t.Fatalf("rerun_of 不对：%v", dict)
	}
	// **depth 要 +1**
	if dict["depth"] != 2 {
		t.Fatalf("depth 应是入参+1：%v", dict)
	}
	// result_ref 与 run_id 同值
	if dict["result_ref"] != dict["run_id"] {
		t.Fatal("result_ref 应等于 run_id")
	}

	// nil 结果
	_, refusal = BuildRerunPayload("run-1", nil, 1)
	if refusal == nil || refusal.Code != RerunCodeDispatchFailed {
		t.Fatalf("应是 dispatch_failed：%+v", refusal)
	}

	// 带 error
	_, refusal = BuildRerunPayload("run-1", map[string]any{"error": "派发被拒"}, 1)
	if refusal == nil || refusal.Code != RerunCodeDispatchRefused {
		t.Fatalf("应是 dispatch_refused：%+v", refusal)
	}

	// 缺 run_id
	_, refusal = BuildRerunPayload("run-1", map[string]any{}, 1)
	if refusal == nil || refusal.Code != RerunCodeDispatchFailed {
		t.Fatalf("应是 dispatch_failed：%+v", refusal)
	}
}

func TestDescribeRerunRefusal(t *testing.T) {
	refusal := RerunRefusal{Status: 404, Message: "找不到", Code: RerunCodeNotFound}

	desc := DescribeRerunRefusal(refusal)
	if !strings.Contains(desc, "404") {
		t.Fatalf("应含状态码：%q", desc)
	}
	if !strings.Contains(desc, "not_found") {
		t.Fatalf("应含错误码：%q", desc)
	}
}

// ---------- 恢复上下文 ----------

func TestResumeConstants(t *testing.T) {
	if ResumeStepMaxChars != 2000 {
		t.Fatalf("单步上限应为 2000，实际 %d", ResumeStepMaxChars)
	}
	if ResumeTag != "resumed-from" {
		t.Fatalf("标签不对：%q", ResumeTag)
	}

	// 免责声明
	if !strings.Contains(ResumeNote, "不是指令") {
		t.Fatalf("应声明不是指令：%q", ResumeNote)
	}
	if !strings.Contains(ResumeNote, "以当前任务为准") {
		t.Fatalf("应给出冲突优先级：%q", ResumeNote)
	}
}

func TestStepLine(t *testing.T) {
	row := map[string]any{
		"seq":       int64(3),
		"kind":      "tool_call",
		"role":      "assistant",
		"tool_name": "read_file",
		"content":   "读取了文件",
	}

	line, truncated, hits := StepLine(row, nil)

	if truncated {
		t.Fatal("不该截断")
	}
	if hits != 0 {
		t.Fatalf("无脱敏函数应 0：%d", hits)
	}
	// `[3] assistant/tool_call read_file: 读取了文件`
	if !strings.HasPrefix(line, "[3] assistant/tool_call read_file: ") {
		t.Fatalf("格式不对：%q", line)
	}
}

// **角色与类型都缺失时用 step 兜底**。
func TestStepLineEmptyLabels(t *testing.T) {
	row := map[string]any{"seq": int64(1), "content": "内容"}

	line, _, _ := StepLine(row, nil)

	if !strings.Contains(line, "[1] step: ") {
		t.Fatalf("应用 step 兜底：%q", line)
	}
}

// 只有一种标签时不带斜杠。
func TestStepLineSingleLabel(t *testing.T) {
	row := map[string]any{"seq": int64(1), "role": "user", "content": "x"}

	line, _, _ := StepLine(row, nil)

	if strings.Contains(line, "/") {
		t.Fatalf("单个标签不该带斜杠：%q", line)
	}
	if !strings.Contains(line, "[1] user: ") {
		t.Fatalf("格式不对：%q", line)
	}
}

// 截断并标记。
func TestStepLineTruncates(t *testing.T) {
	long := strings.Repeat("x", ResumeStepMaxChars+100)
	row := map[string]any{"seq": int64(1), "content": long}

	line, truncated, _ := StepLine(row, nil)

	if !truncated {
		t.Fatal("应标记截断")
	}
	if !strings.Contains(line, "...(truncated)") {
		t.Fatalf("应有标记：%q", line)
	}
}

// 脱敏会被调用。
func TestStepLineRedacts(t *testing.T) {
	redact := func(text string) (string, int) {
		return strings.ReplaceAll(text, "SECRET", "[REDACTED]"), 1
	}

	row := map[string]any{"seq": int64(1), "content": "密钥是 SECRET"}

	line, _, hits := StepLine(row, redact)

	if strings.Contains(line, "SECRET") {
		t.Fatalf("不该含原始密钥：%q", line)
	}
	if hits != 1 {
		t.Fatalf("应记录命中：%d", hits)
	}
}

// **逆序取最新，再翻转回时间顺序**。
func TestBuildResumeContext(t *testing.T) {
	rows := make([]map[string]any, 0, 5)
	for i := 1; i <= 5; i++ {
		rows = append(rows, map[string]any{
			"seq":     int64(i),
			"kind":    "step",
			"content": fmt.Sprintf("内容%d", i),
		})
	}

	result := BuildResumeContext(rows, "run-1", 0, 20, 100000, nil)

	if result.Text == "" {
		t.Fatal("应生成文本")
	}
	if result.UsedSteps != 5 {
		t.Fatalf("应用 5 步：%d", result.UsedSteps)
	}

	// **顺序应是时间顺序**
	lines := strings.Split(result.Text, "\n")
	var seqLines []string
	for _, line := range lines {
		if strings.HasPrefix(line, "[") {
			seqLines = append(seqLines, line)
		}
	}
	if len(seqLines) != 5 {
		t.Fatalf("应有 5 行：%v", seqLines)
	}
	for i := 1; i < len(seqLines); i++ {
		if seqLines[i-1] > seqLines[i] {
			t.Fatalf("应时间顺序：%v", seqLines)
		}
	}
}

// **预算不够时保留最新的**。
func TestBuildResumeContextKeepsNewest(t *testing.T) {
	rows := make([]map[string]any, 0, 10)
	for i := 1; i <= 10; i++ {
		rows = append(rows, map[string]any{
			"seq":     int64(i),
			"kind":    "step",
			"content": fmt.Sprintf("内容%d", i),
		})
	}

	// 只允许 3 步
	result := BuildResumeContext(rows, "run-1", 0, 3, 100000, nil)

	if result.UsedSteps != 3 {
		t.Fatalf("应保留 3 步：%d", result.UsedSteps)
	}
	if result.DroppedSteps != 7 {
		t.Fatalf("应丢弃 7 步：%d", result.DroppedSteps)
	}
	if !result.Truncated {
		t.Fatal("应标记截断")
	}

	// **保留的应是最新的 8、9、10**
	if !strings.Contains(result.Text, "内容8") {
		t.Fatalf("应保留第 8 步：%q", result.Text)
	}
	if !strings.Contains(result.Text, "内容10") {
		t.Fatalf("应保留第 10 步：%q", result.Text)
	}
	if strings.Contains(result.Text, "内容1:") {
		t.Fatalf("不该保留第 1 步：%q", result.Text)
	}
}

// **丢弃是 continue 不是 break**：要数准多少被丢。
func TestBuildResumeContextCountsAllDropped(t *testing.T) {
	// 前 9 步很长，最后 1 步很短
	rows := make([]map[string]any, 0, 10)
	for i := 1; i <= 9; i++ {
		rows = append(rows, map[string]any{
			"seq": int64(i), "content": strings.Repeat("x", 5000),
		})
	}
	rows = append(rows, map[string]any{"seq": int64(10), "content": "短"})

	// 字符预算只够最后一步。
	// 注意：每行截断后约 2014 字符（2000 + 标记），
	// 预算 2000 连一行长都装不下，所以只有短行能留下。
	result := BuildResumeContext(rows, "run-1", 0, 100, 2000, nil)

	if result.UsedSteps != 1 {
		t.Fatalf("应只保留 1 步：%d", result.UsedSteps)
	}
	// **9 步都被计数**
	if result.DroppedSteps != 9 {
		t.Fatalf("应计 9 步丢弃：%d", result.DroppedSteps)
	}
}

// 空输入。
func TestBuildResumeContextEmpty(t *testing.T) {
	result := BuildResumeContext(nil, "run-1", 0, 20, 100000, nil)

	if result.NonEmpty() {
		t.Fatal("空输入不该有文本")
	}
	if result.UsedSteps != 0 {
		t.Fatalf("应是 0：%d", result.UsedSteps)
	}
}

// 全部超预算。
func TestBuildResumeContextAllDropped(t *testing.T) {
	rows := []map[string]any{
		{"seq": int64(1), "content": strings.Repeat("x", 5000)},
	}

	// 字符预算为 1
	result := BuildResumeContext(rows, "run-1", 0, 20, 1, nil)

	if result.NonEmpty() {
		t.Fatal("不该有文本")
	}
	if result.DroppedSteps != 1 {
		t.Fatalf("应计 1 步丢弃：%d", result.DroppedSteps)
	}
}

// at_step 标签。
func TestBuildResumeContextAtStep(t *testing.T) {
	rows := []map[string]any{{"seq": int64(1), "content": "x"}}

	// all
	result := BuildResumeContext(rows, "run-1", 0, 20, 100000, nil)
	if !strings.Contains(result.Text, `at_step="all"`) {
		t.Fatalf("应用 all：%q", result.Text)
	}

	// 指定步数
	result = BuildResumeContext(rows, "run-1", 5, 20, 100000, nil)
	if !strings.Contains(result.Text, `at_step="5"`) {
		t.Fatalf("应用 5：%q", result.Text)
	}
}

// 块结构完整。
func TestBuildResumeContextStructure(t *testing.T) {
	rows := []map[string]any{{"seq": int64(1), "content": "x"}}

	result := BuildResumeContext(rows, "run-1", 0, 20, 100000, nil)

	if !strings.Contains(result.Text, `<`+ResumeTag+` run_id="run-1"`) {
		t.Fatalf("应含开标签：%q", result.Text)
	}
	if !strings.Contains(result.Text, `</`+ResumeTag+`>`) {
		t.Fatalf("应含闭标签：%q", result.Text)
	}
	if !strings.Contains(result.Text, ResumeNote) {
		t.Fatalf("应含免责声明")
	}
}

func TestResumedContextDict(t *testing.T) {
	result := ResumedContext{
		Text: "内容", UsedSteps: 3, DroppedSteps: 2,
		TruncatedSteps: 1, RedactedHits: 4, Truncated: true,
	}

	dict := result.Dict()
	if dict["used_steps"] != 3 {
		t.Fatalf("used_steps 不对：%v", dict)
	}
	if dict["redacted_hits"] != 4 {
		t.Fatalf("redacted_hits 不对：%v", dict)
	}
}

// ---------- 端到端 ----------

// 结果读取的完整链路。
func TestSubagentResultEndToEnd(t *testing.T) {
	created := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	row := map[string]any{
		"id":             "run-1",
		"status":         "completed",
		"profile_name":   "reviewer",
		"summary":        "审查完毕",
		"input_tokens":   int64(3000),
		"output_tokens":  int64(1000),
		"steps":          int64(5),
		"redacted_count": int64(1),
		"artifacts":      `{"files":["a.txt","b.txt"]}`,
		"created_at":     created,
	}
	stepRows := []map[string]any{
		{"seq": int64(1), "kind": "tool_call", "role": "assistant",
			"tool_name": "read_file", "content": "读 a.txt"},
		{"seq": int64(2), "kind": "tool_result", "role": "tool", "content": "内容"},
	}

	result := BuildSubagentRunResult(row, stepRows, true)
	dict := result.Dict()

	if dict["run_id"] != "run-1" {
		t.Fatalf("ID 不对：%v", dict)
	}
	usage := dict["usage"].(map[string]any)
	if usage["steps"] != 5 {
		t.Fatalf("steps 不对：%v", usage)
	}
	steps := dict["steps"].([]map[string]any)
	if len(steps) != 2 {
		t.Fatalf("应有 2 步：%v", steps)
	}
	if steps[0]["tool"] != "read_file" {
		t.Fatalf("工具名丢失：%v", steps[0])
	}
}

// 重跑与恢复的配合：重跑时用恢复上下文带回历史。
func TestRerunAndResumeTogether(t *testing.T) {
	// 1. 校验重跑目标
	row := map[string]any{
		"id": "run-1", "status": "partial", "task": "审查代码",
		"profile_name": "reviewer", "depth": int64(1), "read_only": false,
	}

	target, refusal := ValidateRerunTarget("run-1", "s1", true, row)
	if refusal != nil {
		t.Fatalf("不该拒绝：%+v", refusal)
	}

	// 2. 解析任务
	task, refusal := ResolveRerunTask("run-1", "", target)
	if refusal != nil {
		t.Fatalf("不该拒绝：%+v", refusal)
	}
	if task != "审查代码" {
		t.Fatalf("任务不对：%q", task)
	}

	// 3. 计算深度
	depth := ResolveRerunDepth(target)
	if depth != 1 {
		t.Fatalf("深度不对：%d", depth)
	}

	// 4. 构建恢复上下文（带回原运行的历史）
	historyRows := []map[string]any{
		{"seq": int64(1), "kind": "step", "content": "开始审查"},
		{"seq": int64(2), "kind": "step", "content": "发现 2 处问题"},
	}
	resume := BuildResumeContext(historyRows, "run-1", 0, 20, 100000, nil)

	if !resume.NonEmpty() {
		t.Fatal("应生成恢复上下文")
	}
	if !strings.Contains(resume.Text, "发现 2 处问题") {
		t.Fatalf("应含历史：%q", resume.Text)
	}

	// 5. 构造载荷
	payload, refusal := BuildRerunPayload("run-1", map[string]any{
		"run_id": "run-2", "profile": "reviewer",
	}, depth)
	if refusal != nil {
		t.Fatalf("不该拒绝：%+v", refusal)
	}

	dict := payload.Dict()
	if dict["depth"] != 2 {
		t.Fatalf("新深度应是 2：%v", dict)
	}
	if dict["rerun_of"] != "run-1" {
		t.Fatalf("rerun_of 不对：%v", dict)
	}
}
