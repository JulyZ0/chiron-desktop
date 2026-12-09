package subagent

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestListRunsConstants(t *testing.T) {
	// 与 subagent_list.py:12-15 一致
	if SummaryMaxChars != 400 {
		t.Fatalf("摘要上限应为 400，实际 %d", SummaryMaxChars)
	}
	if DefaultListLimit != 20 {
		t.Fatalf("默认限制应为 20，实际 %d", DefaultListLimit)
	}
	if MaxListLimit != 50 {
		t.Fatalf("上限应为 50，实际 %d", MaxListLimit)
	}

	// 五种状态
	if len(SubagentRunStatuses) != 5 {
		t.Fatalf("应有 5 种状态：%v", SubagentRunStatuses)
	}
	for _, want := range []string{"running", "completed", "failed", "cancelled", "lost"} {
		found := false
		for _, status := range SubagentRunStatuses {
			if status == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("缺状态 %q", want)
		}
	}
}

// SQL 里有五个参数与四条过滤。
func TestListSubagentRunsSQL(t *testing.T) {
	checks := []string{
		"tenant_id = $1",
		"user_id = $2 OR user_id IS NULL", // 公开或本人
		"root_session_id = $3",
		"($4 = '' OR status = $4)", // 状态过滤
		"ORDER BY created_at DESC", // 最新在前
		"LIMIT $5",
	}
	for _, check := range checks {
		if !strings.Contains(ListSubagentRunsSQL, check) {
			t.Errorf("SQL 应含 %q", check)
		}
	}
}

// ---------- 状态过滤 ----------

func TestNormalizeStatusFilter(t *testing.T) {
	// 合法
	for _, status := range SubagentRunStatuses {
		value, errMsg := NormalizeStatusFilter(status)
		if errMsg != "" {
			t.Errorf("%q 应合法：%q", status, errMsg)
		}
		if value != status {
			t.Errorf("%q 归一不对：%q", status, value)
		}
	}

	// 空串 → 不过滤
	value, errMsg := NormalizeStatusFilter("")
	if value != "" || errMsg != "" {
		t.Fatalf("空串应不过滤：%q %q", value, errMsg)
	}

	// 大小写与空白
	value, errMsg = NormalizeStatusFilter("  COMPLETED  ")
	if errMsg != "" || value != "completed" {
		t.Fatalf("应归一：%q %q", value, errMsg)
	}
}

// 未知状态要报错并列出可选值。
func TestNormalizeStatusFilterInvalid(t *testing.T) {
	_, errMsg := NormalizeStatusFilter("bogus")

	if errMsg == "" {
		t.Fatal("应报错")
	}
	if !strings.Contains(errMsg, "unknown status filter") {
		t.Fatalf("应说明：%q", errMsg)
	}
	// 应列出全部可选值
	for _, status := range SubagentRunStatuses {
		if !strings.Contains(errMsg, status) {
			t.Errorf("应列出 %q：%q", status, errMsg)
		}
	}
}

// ---------- 条数限制 ----------

// **0 或负数取默认值 20**：传 0 的意思是「用默认」。
func TestClampListLimit(t *testing.T) {
	if got := ClampListLimit(0); got != DefaultListLimit {
		t.Fatalf("0 应用默认：%d", got)
	}
	if got := ClampListLimit(-5); got != DefaultListLimit {
		t.Fatalf("负数应用默认：%d", got)
	}
	if got := ClampListLimit(1); got != 1 {
		t.Fatalf("1 应保留：%d", got)
	}
	if got := ClampListLimit(30); got != 30 {
		t.Fatalf("30 应保留：%d", got)
	}
	if got := ClampListLimit(1000); got != MaxListLimit {
		t.Fatalf("超上限应夹到 %d：%d", MaxListLimit, got)
	}
	if got := ClampListLimit(MaxListLimit); got != MaxListLimit {
		t.Fatalf("恰好上限应保留：%d", got)
	}
}

// ---------- 行映射 ----------

func TestMapSubagentRunRow(t *testing.T) {
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	row := map[string]any{
		"id":            "run-1",
		"parent_run_id": "run-0",
		"status":        "completed",
		"profile_name":  "reviewer",
		"summary":       "完成了审查",
		"steps":         int64(12),
		"read_only":     true,
		"input_tokens":  int64(1000),
		"output_tokens": int64(500),
		"error":         "",
		"created_at":    created,
		"finished_at":   created.Add(time.Minute),
	}

	item := MapSubagentRunRow(row)

	if item.RunID != "run-1" {
		t.Fatalf("run_id 不对：%q", item.RunID)
	}
	if item.Status != "completed" {
		t.Fatalf("status 不对：%q", item.Status)
	}
	if item.Profile != "reviewer" {
		t.Fatalf("profile 不对：%q", item.Profile)
	}
	if item.Steps != 12 {
		t.Fatalf("steps 不对：%d", item.Steps)
	}
	if !item.ReadOnly {
		t.Fatal("read_only 不对")
	}
	if item.InputTokens != 1000 || item.OutputTokens != 500 {
		t.Fatalf("token 不对：%d %d", item.InputTokens, item.OutputTokens)
	}
	if item.ParentRunID != "run-0" {
		t.Fatalf("父运行不对：%q", item.ParentRunID)
	}
	if item.CreatedAt == nil {
		t.Fatal("创建时间不该缺失")
	}
	if item.FinishedAt == nil {
		t.Fatal("完成时间不该缺失")
	}
}

// **NULL 值要兜底**。
func TestMapSubagentRunRowNilValues(t *testing.T) {
	row := map[string]any{
		"id":            "run-1",
		"status":        "running",
		"profile_name":  nil,
		"summary":       nil,
		"steps":         nil,
		"read_only":     nil,
		"input_tokens":  nil,
		"output_tokens": nil,
		"parent_run_id": nil,
		"error":         nil,
		"created_at":    nil,
		"finished_at":   nil,
	}

	item := MapSubagentRunRow(row)

	if item.Profile != "" {
		t.Fatalf("profile 应兜底为空：%q", item.Profile)
	}
	if item.Summary != "" {
		t.Fatalf("summary 应兜底为空：%q", item.Summary)
	}
	if item.Steps != 0 {
		t.Fatalf("steps 应兜底为 0：%d", item.Steps)
	}
	if item.ReadOnly {
		t.Fatal("read_only 应兜底为 false")
	}
	if item.CreatedAt != nil {
		t.Fatal("创建时间应是 nil")
	}
}

// **摘要按 rune 截断**：中文不能按字节。
func TestMapSubagentRunRowSummaryTruncated(t *testing.T) {
	long := strings.Repeat("中", 500)
	row := map[string]any{"id": "r", "summary": long}

	item := MapSubagentRunRow(row)

	if len([]rune(item.Summary)) != SummaryMaxChars {
		t.Fatalf("应截到 %d 个字符，实际 %d",
			SummaryMaxChars, len([]rune(item.Summary)))
	}
	// 不该出现乱码（按字节截断会产生）
	if !strings.HasPrefix(item.Summary, "中") {
		t.Fatal("不该破坏字符")
	}
}

// 时间戳的多种格式。
func TestMapSubagentRunRowTimeFormats(t *testing.T) {
	cases := []string{
		"2026-01-02T03:04:05Z",
		"2026-01-02T03:04:05+08:00",
		"2026-01-02 15:04:05",
		"2026-01-02T15:04:05",
	}

	for _, raw := range cases {
		row := map[string]any{"id": "r", "created_at": raw}
		item := MapSubagentRunRow(row)
		if item.CreatedAt == nil {
			t.Errorf("%q 应能解析", raw)
		}
	}

	// 非法格式 → nil
	row := map[string]any{"id": "r", "created_at": "not a time"}
	if item := MapSubagentRunRow(row); item.CreatedAt != nil {
		t.Fatal("非法格式应是 nil")
	}
}

// ---------- 字典 ----------

// **可选字段在缺失时省略**。
func TestSubagentRunItemDict(t *testing.T) {
	item := SubagentRunItem{
		RunID:  "run-1",
		Status: "completed",
		Steps:  5,
	}

	dict := item.Dict()

	// 必需字段
	if dict["run_id"] != "run-1" {
		t.Fatalf("run_id 不对：%v", dict)
	}
	// 嵌套的 usage
	usage := dict["usage"].(map[string]any)
	if usage["input_tokens"] != 0 {
		t.Fatalf("usage 不对：%v", usage)
	}
	// 可选字段不该出现
	for _, key := range []string{"parent_run_id", "error", "created_at", "finished_at"} {
		if _, exists := dict[key]; exists {
			t.Errorf("%q 不该出现：%v", key, dict)
		}
	}
}

// 有可选字段时要输出。
func TestSubagentRunItemDictWithOptional(t *testing.T) {
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	item := SubagentRunItem{
		RunID:       "run-1",
		ParentRunID: "run-0",
		Error:       "失败了",
		CreatedAt:   &created,
		FinishedAt:  &created,
	}

	dict := item.Dict()

	if dict["parent_run_id"] != "run-0" {
		t.Fatalf("父运行不对：%v", dict)
	}
	if dict["error"] != "失败了" {
		t.Fatalf("错误不对：%v", dict)
	}
	// RFC3339
	if dict["created_at"] != "2026-01-02T03:04:05Z" {
		t.Fatalf("时间格式不对：%v", dict["created_at"])
	}
}

// ---------- 列表结果 ----------

func TestBuildSubagentList(t *testing.T) {
	rows := []map[string]any{
		{"id": "run-1", "status": "completed", "summary": "第一"},
		{"id": "run-2", "status": "failed", "error": "出错了"},
	}

	result := BuildSubagentList(rows, "", 20)

	if result.Error != "" {
		t.Fatalf("不该有错误：%q", result.Error)
	}
	if result.Count != 2 {
		t.Fatalf("应有 2 条：%d", result.Count)
	}
	if result.Hint == "" {
		t.Fatal("应给出提示")
	}
}

// 未知状态过滤要报错。
func TestBuildSubagentListInvalidStatus(t *testing.T) {
	result := BuildSubagentList(nil, "bogus", 20)

	if result.Error == "" {
		t.Fatal("应报错")
	}
	if !strings.Contains(result.Error, "unknown status filter") {
		t.Fatalf("应说明：%q", result.Error)
	}
}

// 空列表。
func TestBuildSubagentListEmpty(t *testing.T) {
	result := BuildSubagentList(nil, "", 20)

	if result.Error != "" {
		t.Fatalf("不该有错误：%q", result.Error)
	}
	if result.Count != 0 {
		t.Fatalf("应是 0 条：%d", result.Count)
	}
	// 提示仍应有
	if result.Hint == "" {
		t.Fatal("空列表也该给提示")
	}
}

// ---------- 提示与错误文案 ----------

// **告诉模型下一步用什么工具**。
func TestSubagentListHint(t *testing.T) {
	hint := SubagentListHint

	if !strings.Contains(hint, "read_subagent_result") {
		t.Fatalf("应提到取详情：%q", hint)
	}
	if !strings.Contains(hint, "rerun_subagent") {
		t.Fatalf("应提到重跑：%q", hint)
	}
}

// 三种基础设施错误。
func TestSubagentListErrors(t *testing.T) {
	if ErrSubagentDBUnavailable != "database unavailable" {
		t.Fatalf("文案不对：%q", ErrSubagentDBUnavailable)
	}
	if ErrSubagentNoSession != "no active session context" {
		t.Fatalf("文案不对：%q", ErrSubagentNoSession)
	}
	// 表不可用应提到迁移
	if !strings.Contains(ErrSubagentStoreUnavailable, "migration") {
		t.Fatalf("应提到迁移：%q", ErrSubagentStoreUnavailable)
	}
}

// **错误详情截到 120 字符**。
func TestFormatDBUnavailable(t *testing.T) {
	// nil
	if got := FormatDBUnavailable(nil); got != ErrSubagentDBUnavailable {
		t.Fatalf("nil 应用基础文案：%q", got)
	}

	// 短错误
	got := FormatDBUnavailable(errors.New("连接超时"))
	if !strings.HasPrefix(got, ErrSubagentDBUnavailable) {
		t.Fatalf("应含基础文案：%q", got)
	}
	if !strings.Contains(got, "连接超时") {
		t.Fatalf("应含详情：%q", got)
	}

	// 长错误要截断
	long := strings.Repeat("x", 500)
	got = FormatDBUnavailable(errors.New(long))
	if len([]rune(got)) > len(ErrSubagentDBUnavailable)+130 {
		t.Fatalf("应截断：%d", len([]rune(got)))
	}
}

// 可见性规则。
func TestVisibilityRule(t *testing.T) {
	// **公开的运行也可见**：`user_id IS NULL`
	if !strings.Contains(VisibilityRule, "user_id IS NULL") {
		t.Fatalf("应含公开可见规则：%q", VisibilityRule)
	}
	if !strings.Contains(VisibilityRule, "tenant_id") {
		t.Fatalf("应含租户隔离：%q", VisibilityRule)
	}
	if !strings.Contains(VisibilityRule, "root_session_id") {
		t.Fatalf("应含会话范围：%q", VisibilityRule)
	}
}

func TestListSubagentRunsResultDict(t *testing.T) {
	// 成功
	result := ListSubagentRunsResult{
		Runs:  []SubagentRunItem{{RunID: "r1"}},
		Count: 1,
		Hint:  "提示",
	}
	dict := result.Dict()

	if dict["count"] != 1 {
		t.Fatalf("count 不对：%v", dict)
	}
	runs := dict["runs"].([]map[string]any)
	if len(runs) != 1 {
		t.Fatalf("runs 不对：%v", runs)
	}

	// 失败时只输出 error
	failed := ListSubagentRunsResult{Error: "出错了"}
	failedDict := failed.Dict()
	if failedDict["error"] != "出错了" {
		t.Fatalf("error 不对：%v", failedDict)
	}
	if _, exists := failedDict["runs"]; exists {
		t.Fatalf("失败时不该有 runs：%v", failedDict)
	}
}

// ---------- 端到端 ----------

// 从数据库行到最终字典的完整链路。
func TestSubagentListEndToEnd(t *testing.T) {
	created := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

	rows := []map[string]any{
		{
			"id":            "run-1",
			"parent_run_id": nil,
			"status":        "completed",
			"profile_name":  "reviewer",
			"summary":       "审查了 3 个文件，发现 2 处问题",
			"steps":         int64(8),
			"read_only":     true,
			"input_tokens":  int64(2000),
			"output_tokens": int64(800),
			"error":         nil,
			"created_at":    created,
			"finished_at":   created.Add(2 * time.Minute),
		},
		{
			"id":            "run-2",
			"parent_run_id": "run-1",
			"status":        "failed",
			"profile_name":  "coder",
			"summary":       nil,
			"steps":         int64(3),
			"read_only":     false,
			"input_tokens":  int64(500),
			"output_tokens": int64(0),
			"error":         "文件不可写",
			"created_at":    created,
			"finished_at":   created.Add(time.Minute),
		},
	}

	// 1. 校验过滤条件
	if _, errMsg := NormalizeStatusFilter("completed"); errMsg != "" {
		t.Fatalf("过滤条件应合法：%q", errMsg)
	}

	// 2. 构建列表
	result := BuildSubagentList(rows, "", 20)

	if result.Count != 2 {
		t.Fatalf("应有 2 条：%d", result.Count)
	}

	// 3. 转字典
	dict := result.Dict()

	runs := dict["runs"].([]map[string]any)
	if len(runs) != 2 {
		t.Fatalf("runs 不对：%d", len(runs))
	}

	// 第一条
	first := runs[0]
	if first["run_id"] != "run-1" {
		t.Fatalf("第一条不对：%v", first)
	}
	if first["read_only"] != true {
		t.Fatalf("read_only 不对：%v", first)
	}
	// 没有父运行 → 不输出该字段
	if _, exists := first["parent_run_id"]; exists {
		t.Fatalf("不该有 parent_run_id：%v", first)
	}

	// 第二条有错误
	second := runs[1]
	if second["error"] != "文件不可写" {
		t.Fatalf("错误不对：%v", second)
	}
	if second["parent_run_id"] != "run-1" {
		t.Fatalf("父运行不对：%v", second)
	}
}
