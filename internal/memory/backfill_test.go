package memory

import (
	"strings"
	"testing"
)

func TestBackfillConstants(t *testing.T) {
	// 与 backfill.py:14 一致
	if BackfillDefaultLimit != 200 {
		t.Fatalf("默认批量应为 200，实际 %d", BackfillDefaultLimit)
	}
	if maxBackfillErrorSamples != 3 {
		t.Fatalf("错误样本应保留 3 条，实际 %d", maxBackfillErrorSamples)
	}
}

// ---------- 结果记录 ----------

func TestBackfillResult(t *testing.T) {
	result := BackfillResult{DryRun: true}
	result.Considered = 10

	// 没有失败时不该有错误列表
	if len(result.Errors) != 0 {
		t.Fatalf("初始不该有错误：%v", result.Errors)
	}

	// 记录成功
	result.Filled = 8
	dict := result.Dict()
	if dict["considered"] != 10 || dict["filled"] != 8 {
		t.Fatalf("字段不对：%v", dict)
	}
	if dict["dry_run"] != true {
		t.Fatalf("dry_run 不对：%v", dict)
	}
}

// **只保留前 3 条错误样本**：失败的完整列表可能几百条。
func TestBackfillResultErrorSamples(t *testing.T) {
	result := BackfillResult{}

	for i := 0; i < 10; i++ {
		result.AddError("错误 " + string(rune('A'+i)))
	}

	if result.Failed != 10 {
		t.Fatalf("失败数应统计全部 10 条，实际 %d", result.Failed)
	}
	if len(result.Errors) != maxBackfillErrorSamples {
		t.Fatalf("错误样本应只保留 %d 条，实际 %d",
			maxBackfillErrorSamples, len(result.Errors))
	}
}

func TestBackfillResultDictNilErrors(t *testing.T) {
	result := BackfillResult{}
	dict := result.Dict()

	// nil 错误列表要转成空数组
	errors, ok := dict["errors"].([]string)
	if !ok || len(errors) != 0 {
		t.Fatalf("errors 应是空数组：%v", dict["errors"])
	}
}

func TestBackfillResultSummary(t *testing.T) {
	result := BackfillResult{Considered: 10, Filled: 8, Failed: 2, DryRun: false}
	summary := result.Summary()

	for _, want := range []string{"considered=10", "filled=8", "failed=2", "dry_run=false"} {
		if !strings.Contains(summary, want) {
			t.Errorf("摘要应含 %q：%q", want, summary)
		}
	}
}

// 没有失败时不打日志（不 panic 即可）。
func TestBackfillResultLogIfFailed(t *testing.T) {
	BackfillResult{Failed: 0}.LogIfFailed()

	result := BackfillResult{Failed: 2}
	result.Errors = []string{"e1", "e2"}
	result.LogIfFailed()
}

// ---------- topics 解析 ----------

func TestTopicsOf(t *testing.T) {
	// nil
	if got := TopicsOf(nil); len(got) != 0 {
		t.Fatalf("nil 应为空：%v", got)
	}

	// 字符串数组
	if got := TopicsOf([]string{"a", "b"}); len(got) != 2 {
		t.Fatalf("字符串数组应原样：%v", got)
	}

	// any 数组要转换
	if got := TopicsOf([]any{"c", 42}); len(got) != 2 || got[1] != "42" {
		t.Fatalf("any 数组应转换：%v", got)
	}

	// JSON 字符串
	if got := TopicsOf(`["d","e"]`); len(got) != 2 {
		t.Fatalf("JSON 应解析：%v", got)
	}

	// 损坏的数据返回空而不是报错：一条摘要的标签坏了不该让回填停下
	for _, raw := range []any{"not json", `{"k":1}`, "", 42} {
		if got := TopicsOf(raw); len(got) != 0 {
			t.Errorf("%v 应返回空：%v", raw, got)
		}
	}
}

// ---------- 行映射 ----------

func TestEntryFromBackfillRow(t *testing.T) {
	row := BackfillRow{
		ID:        "sms_1",
		TenantID:  1,
		UserID:    "u1",
		SessionID: "s1",
		Content:   "内容",
		TopicsRaw: `["a"]`,
	}

	entry := EntryFromBackfillRow(row)
	if entry.ID != "sms_1" || entry.TenantID != 1 {
		t.Fatalf("字段不对：%+v", entry)
	}
	if entry.Content != "内容" {
		t.Fatalf("内容不对：%q", entry.Content)
	}
	if len(entry.Topics) != 1 {
		t.Fatalf("主题应解析：%v", entry.Topics)
	}
}

// 回填与新增必须用同一个嵌入输入函数，否则同一个模型会产出
// 「口径相同但语义位置不同」的向量。
func TestEmbedInputConsistency(t *testing.T) {
	entry := SummaryEntry{
		Content: "讨论了数据库选型",
		Topics:  []string{"数据库", "选型"},
	}

	// 回填路径
	backfillInput := EmbedInput(entry)
	// 新增路径
	consolidateInput := entry.EmbedText()

	if backfillInput != consolidateInput {
		t.Fatalf("两条路径必须一致：%q vs %q", backfillInput, consolidateInput)
	}
	// 主题词在前
	if !strings.HasPrefix(backfillInput, "数据库 选型") {
		t.Fatalf("主题词应在前面：%q", backfillInput)
	}
}

// ---------- 向量校验 ----------

// **空向量必须拒绝**：写进去之后那条摘要在语义检索里永远排最后，
// 表现为「明明有这条记忆却搜不到」。
func TestValidateEmbedding(t *testing.T) {
	if reason := ValidateEmbedding(nil); reason == "" {
		t.Fatal("nil 应被拒绝")
	}
	if reason := ValidateEmbedding([]float64{}); reason == "" {
		t.Fatal("空切片应被拒绝")
	}
	if !strings.Contains(ValidateEmbedding(nil), "empty") {
		t.Fatalf("原因应说明：%q", ValidateEmbedding(nil))
	}

	// 正常向量
	if reason := ValidateEmbedding([]float64{0.1, 0.2}); reason != "" {
		t.Fatalf("正常向量应通过：%q", reason)
	}
}

func TestBuildBackfillUpdate(t *testing.T) {
	vector := []float64{0.1, 0.2, 0.3}
	update := BuildBackfillUpdate("sms_1", vector, "text-embedding-3")

	if update.ID != "sms_1" {
		t.Fatalf("ID 不对：%q", update.ID)
	}
	if update.Model != "text-embedding-3" {
		t.Fatalf("模型不对：%q", update.Model)
	}
	// **Dim 取向量长度而不是配置值**：以实际产出为准，配置写错时不污染数据
	if update.Dim != 3 {
		t.Fatalf("维度应取向量长度 3，实际 %d", update.Dim)
	}
}

// ---------- 并发跳过 ----------

// 回填可能跑很久，期间正常写入路径已经把某条记录填上了。
func TestShouldSkipRow(t *testing.T) {
	if !ShouldSkipRow(true) {
		t.Fatal("已填过的应跳过")
	}
	if ShouldSkipRow(false) {
		t.Fatal("未填过的不该跳过")
	}
}
