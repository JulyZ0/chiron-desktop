package subagent

import (
	"strings"
	"testing"
)

func TestSubagentStoreConstants(t *testing.T) {
	if SubagentStepMaxChars != 32*1024 {
		t.Fatalf("步骤上限应为 32KB，实际 %d", SubagentStepMaxChars)
	}
	if SubagentStepFlushSize != 20 {
		t.Fatalf("批量大小应为 20，实际 %d", SubagentStepFlushSize)
	}
	if SubagentSummaryMaxChars != 4000 {
		t.Fatalf("摘要上限应为 4000，实际 %d", SubagentSummaryMaxChars)
	}
}

// ---------- 状态标签 ----------

// **五个终态原样返回，其余归 other**。
func TestSubagentStatusLabel(t *testing.T) {
	// 终态
	for _, status := range []string{"completed", "failed", "cancelled", "lost", "partial"} {
		if got := SubagentStatusLabel(status); got != status {
			t.Errorf("%q 应原样返回：%q", status, got)
		}
	}

	// **非终态归 other**
	for _, status := range []string{"running", "queued", "starting", ""} {
		if got := SubagentStatusLabel(status); got != "other" {
			t.Errorf("%q 应归 other：%q", status, got)
		}
	}
}

// 归一：去空白、小写。
func TestSubagentStatusLabelNormalize(t *testing.T) {
	if got := SubagentStatusLabel("  COMPLETED  "); got != "completed" {
		t.Fatalf("应归一：%q", got)
	}
	if got := SubagentStatusLabel("Failed"); got != "failed" {
		t.Fatalf("应小写：%q", got)
	}
}

// 终态集合是五个。
func TestTerminalRunStatuses(t *testing.T) {
	if len(TerminalRunStatuses) != 5 {
		t.Fatalf("应有 5 个终态：%d", len(TerminalRunStatuses))
	}
	// **partial 也算终态**
	if _, ok := TerminalRunStatuses["partial"]; !ok {
		t.Fatal("partial 应是终态")
	}
}

// ---------- SQL 幂等性 ----------

// **两个 INSERT 都要 DO NOTHING**。
func TestSubagentInsertSQLIdempotent(t *testing.T) {
	if !strings.Contains(SubagentStepInsertSQL, "ON CONFLICT") {
		t.Fatal("步骤插入应幂等")
	}
	if !strings.Contains(SubagentStepInsertSQL, "DO NOTHING") {
		t.Fatal("应 DO NOTHING")
	}

	if !strings.Contains(SubagentRunInsertSQL, "ON CONFLICT") {
		t.Fatal("运行插入应幂等")
	}
	if !strings.Contains(SubagentRunInsertSQL, "DO NOTHING") {
		t.Fatal("应 DO NOTHING")
	}
}

// **血缘认领只能一次**。
func TestSubagentLineageSQLClaimsOnce(t *testing.T) {
	if !strings.Contains(SubagentLineageSQL, "root_run_id IS NULL") {
		t.Fatalf("必须限制只认领一次：%q", SubagentLineageSQL)
	}
}

// 根解析的 SQL 结构。
func TestSubagentRootResolveSQL(t *testing.T) {
	sql := SubagentRootResolveSQL

	// **四级 COALESCE**
	if !strings.Contains(sql, "COALESCE(resumed_root, resumed_row, parent_root, parent_row, $1)") {
		t.Fatalf("COALESCE 链不对：%q", sql)
	}

	// claim_source 的条件
	if !strings.Contains(sql, "resumed_row IS NOT NULL AND resumed_root IS NULL") {
		t.Fatalf("认领条件不对：%q", sql)
	}
	if !strings.Contains(sql, "THEN $2 ELSE NULL") {
		t.Fatalf("认领返回值不对：%q", sql)
	}
}

// 用量查询必须带租户。
func TestSubagentUsageSQLTenant(t *testing.T) {
	if !strings.Contains(SubagentLineageUsageSQL, "tenant_id = $2") {
		t.Fatalf("血缘用量应带租户：%q", SubagentLineageUsageSQL)
	}
	if !strings.Contains(SubagentSessionUsageSQL, "u.tenant_id = $2") {
		t.Fatalf("会话用量应带租户：%q", SubagentSessionUsageSQL)
	}
	// 会话用量走 turns 表
	if !strings.Contains(SubagentSessionUsageSQL, "FROM turns") {
		t.Fatalf("会话用量应走 turns：%q", SubagentSessionUsageSQL)
	}
}

// 生命周期用 COALESCE 让字段可选。
func TestSubagentLifecycleSQL(t *testing.T) {
	sql := SubagentLifecycleSQL

	// 六个字段都应是 COALESCE
	for _, field := range []string{
		"retryable", "output_bytes", "validator_mode",
		"validator_outcome", "validator_attempt", "error_code",
	} {
		expected := field + " = COALESCE($"
		if !strings.Contains(sql, expected) {
			t.Errorf("%q 应是 COALESCE 形式", field)
		}
	}
}

// **回收用最后步骤时间而不是开始时间**。
func TestSubagentReapStaleSQL(t *testing.T) {
	sql := SubagentReapStaleSQL

	// 三级回退
	if !strings.Contains(sql, "(SELECT max(s.created_at) FROM subagent_run_steps s WHERE s.run_id = r.id)") {
		t.Fatalf("应用最后步骤时间：%q", sql)
	}
	if !strings.Contains(sql, "r.started_at") || !strings.Contains(sql, "r.created_at") {
		t.Fatalf("应有三重回退：%q", sql)
	}

	// 只处理 running
	if !strings.Contains(sql, "r.status = 'running'") {
		t.Fatalf("应只处理 running：%q", sql)
	}

	// 标记为 lost
	if !strings.Contains(sql, "SET status = 'lost'") {
		t.Fatalf("应标记 lost：%q", sql)
	}

	// **steps 只增不减**
	if !strings.Contains(sql, "CASE WHEN d.step_rows > COALESCE(r.steps, 0)") {
		t.Fatalf("steps 应只增不减：%q", sql)
	}
}

// **回填只补零值**。
func TestSubagentBackfillSQL(t *testing.T) {
	sql := SubagentBackfillLostUsageSQL

	// 只处理用量为零的
	if !strings.Contains(sql, "COALESCE(r.input_tokens, 0) + COALESCE(r.output_tokens, 0) = 0") {
		t.Fatalf("应只处理零用量：%q", sql)
	}
	// 只处理 lost
	if !strings.Contains(sql, "r.status = 'lost'") {
		t.Fatalf("应只处理 lost：%q", sql)
	}
	// 要求补出来的总量大于 0
	if !strings.Contains(sql, "f.in_tokens + f.out_tokens > 0") {
		t.Fatalf("应要求补出正量：%q", sql)
	}
}

// 结束运行写全十二个字段。
func TestSubagentRunFinishSQL(t *testing.T) {
	sql := SubagentRunFinishSQL

	for _, fragment := range []string{
		"status = $2", "summary = $3", "summary_format = $4",
		"artifacts = $5::jsonb", "input_tokens = $6", "output_tokens = $7",
		"steps = $8", "cost_cents = $9", "redacted_count = $10",
		"error = $11", "finished_at = now()",
	} {
		if !strings.Contains(sql, fragment) {
			t.Errorf("缺少 %q", fragment)
		}
	}
}

// 所有 SQL 都非空且以 UPDATE/INSERT/WITH 开头。
func TestSubagentSQLWellFormed(t *testing.T) {
	cases := map[string]string{
		"step insert":  SubagentStepInsertSQL,
		"run insert":   SubagentRunInsertSQL,
		"rerun of":     SubagentRerunOfSQL,
		"inherited":    SubagentInheritedMessagesSQL,
		"resumed":      SubagentResumedFromSQL,
		"lineage":      SubagentLineageSQL,
		"root resolve": SubagentRootResolveSQL,
		"lineage use":  SubagentLineageUsageSQL,
		"session use":  SubagentSessionUsageSQL,
		"lifecycle":    SubagentLifecycleSQL,
		"reap":         SubagentReapStaleSQL,
		"backfill":     SubagentBackfillLostUsageSQL,
		"finish":       SubagentRunFinishSQL,
	}

	for name, sql := range cases {
		trimmed := strings.TrimSpace(sql)
		if trimmed == "" {
			t.Errorf("%s 不该为空", name)
			continue
		}
		upper := strings.ToUpper(trimmed)
		if !strings.HasPrefix(upper, "INSERT") && !strings.HasPrefix(upper, "UPDATE") &&
			!strings.HasPrefix(upper, "WITH") && !strings.HasPrefix(upper, "SELECT") {
			t.Errorf("%s 开头不对：%q", name, trimmed[:20])
		}
	}
}

// ---------- 更新计数 ----------

func TestParseUpdateCount(t *testing.T) {
	// 常见形态
	if got := ParseUpdateCount("UPDATE 5"); got != 5 {
		t.Fatalf("应是 5：%d", got)
	}
	if got := ParseUpdateCount("UPDATE 0"); got != 0 {
		t.Fatalf("应是 0：%d", got)
	}
	// 前缀变化
	if got := ParseUpdateCount("INSERT 0 1"); got != 1 {
		t.Fatalf("应是 1：%d", got)
	}
	// 纯数字
	if got := ParseUpdateCount("42"); got != 42 {
		t.Fatalf("应是 42：%d", got)
	}
	// 大数
	if got := ParseUpdateCount("UPDATE 12345"); got != 12345 {
		t.Fatalf("应是 12345：%d", got)
	}
}

// **解析失败返回 0 而不是报错**。
func TestParseUpdateCountInvalid(t *testing.T) {
	for _, input := range []any{
		nil,
		"",
		"   ",
		"UPDATE",
		"UPDATE abc",
		"UPDATE 1x",
		"ok",
	} {
		if got := ParseUpdateCount(input); got != 0 {
			t.Errorf("%v 应返回 0：%d", input, got)
		}
	}
}

// 非字符串输入。
func TestParseUpdateCountNonString(t *testing.T) {
	if got := ParseUpdateCount(7); got != 7 {
		t.Fatalf("数字应可用：%d", got)
	}
}

func TestDescribeSubagentStoreLimits(t *testing.T) {
	desc := DescribeSubagentStoreLimits()

	if !strings.Contains(desc, "32768") {
		t.Fatalf("应含步骤上限：%q", desc)
	}
	if !strings.Contains(desc, "4000") {
		t.Fatalf("应含摘要上限：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次子代理运行的存储链路。
func TestSubagentStoreEndToEnd(t *testing.T) {
	// 1. 插入运行（幂等）
	if !strings.Contains(SubagentRunInsertSQL, "DO NOTHING") {
		t.Fatal("运行插入应幂等")
	}

	// 2. 解析根：自己是新根
	//    SQL 里 COALESCE 最后回退到 $1
	if !strings.Contains(SubagentRootResolveSQL, ", $1) AS root") {
		t.Fatal("应回退到自身")
	}

	// 3. 认领血缘（只有一次）
	if !strings.Contains(SubagentLineageSQL, "IS NULL") {
		t.Fatal("血缘只能认领一次")
	}

	// 4. 插入步骤（幂等）
	if !strings.Contains(SubagentStepInsertSQL, "DO NOTHING") {
		t.Fatal("步骤插入应幂等")
	}

	// 5. 结束运行
	if !strings.Contains(SubagentRunFinishSQL, "finished_at = now()") {
		t.Fatal("结束应写 finished_at")
	}

	// 6. 状态标签用于指标
	if got := SubagentStatusLabel("completed"); got != "completed" {
		t.Fatalf("标签不对：%q", got)
	}

	// 7. 更新计数
	if got := ParseUpdateCount("UPDATE 1"); got != 1 {
		t.Fatalf("计数不对：%d", got)
	}
}

// 僵死回收的完整链路。
func TestSubagentReapEndToEnd(t *testing.T) {
	// 1. 判定僵死：用最后步骤时间
	if !strings.Contains(SubagentReapStaleSQL, "max(s.created_at)") {
		t.Fatal("应用最后步骤时间")
	}

	// 2. 标记 lost 并回填用量
	if !strings.Contains(SubagentReapStaleSQL, "SET status = 'lost'") {
		t.Fatal("应标记 lost")
	}
	if !strings.Contains(SubagentReapStaleSQL, "input_tokens = d.in_tokens") {
		t.Fatal("应回填输入用量")
	}

	// 3. steps 只增不减
	if !strings.Contains(SubagentReapStaleSQL, "CASE WHEN d.step_rows > COALESCE(r.steps, 0)") {
		t.Fatal("steps 应只增不减")
	}

	// 4. 二次回填只补仍为零的
	if !strings.Contains(SubagentBackfillLostUsageSQL, "= 0") {
		t.Fatal("应只处理零用量")
	}
}
