package memory

import (
	"encoding/json"
	"testing"
)

// ---------- 后端选择 ----------

func TestResolveBackend(t *testing.T) {
	ResetWarnings()

	// Milvus
	if got := ResolveBackend("milvus"); got != BackendMilvus {
		t.Fatalf("应为 milvus，实际 %q", got)
	}
	if got := ResolveBackend("  MILVUS  "); got != BackendMilvus {
		t.Fatalf("应大小写与空白不敏感，实际 %q", got)
	}

	// PG 的各种别名
	for _, alias := range []string{"pg", "pgvector", "postgres", "postgresql", "PG", ""} {
		if got := ResolveBackend(alias); got != BackendPG {
			t.Errorf("%q 应解析为 pg，实际 %q", alias, got)
		}
	}
}

// 未知后端退回 PG：PG 是唯一恒在的存储，报错会让整个记忆功能不可用。
func TestResolveBackendUnknownFallsBack(t *testing.T) {
	ResetWarnings()

	if got := ResolveBackend("unknown-backend"); got != BackendPG {
		t.Fatalf("未知后端应退回 pg，实际 %q", got)
	}
}

// ---------- 向量解析 ----------

func TestParseVector(t *testing.T) {
	// nil
	if got := ParseVector(nil); got != nil {
		t.Fatalf("nil 应返回 nil：%v", got)
	}

	// JSON 字符串（pgvector 读出来的形式）
	got := ParseVector("[0.1,0.2,0.3]")
	if len(got) != 3 {
		t.Fatalf("应解析出 3 个分量：%v", got)
	}

	// []any
	got = ParseVector([]any{1.0, 2.0})
	if len(got) != 2 || got[0] != 1 {
		t.Fatalf("数组应能转换：%v", got)
	}

	// []float64
	got = ParseVector([]float64{3, 4})
	if len(got) != 2 || got[0] != 3 {
		t.Fatalf("浮点切片应原样返回：%v", got)
	}
}

// **空向量返回 nil**：长度为 0 的向量算相似度会除零。
func TestParseVectorEmpty(t *testing.T) {
	if got := ParseVector("[]"); got != nil {
		t.Fatalf("空数组应返回 nil：%v", got)
	}
	if got := ParseVector([]any{}); got != nil {
		t.Fatalf("空 []any 应返回 nil：%v", got)
	}
	if got := ParseVector([]float64{}); got != nil {
		t.Fatalf("空 []float64 应返回 nil：%v", got)
	}
	if got := ParseVector(""); got != nil {
		t.Fatalf("空串应返回 nil：%v", got)
	}
	if got := ParseVector("null"); got != nil {
		t.Fatalf("null 应返回 nil：%v", got)
	}
}

// 损坏的向量返回 nil，不让整条记录失败。
func TestParseVectorCorrupt(t *testing.T) {
	cases := []any{
		"not json",
		`["a","b"]`, // 非数值
		`{"k":1}`,   // 不是数组
		42,          // 不是数组
		true,
	}
	for _, raw := range cases {
		if got := ParseVector(raw); got != nil {
			t.Errorf("%v 应返回 nil：%v", raw, got)
		}
	}
}

func TestParseVectorNumericTypes(t *testing.T) {
	// JSON 解析出来都是 float64，但直接构造的可能是别的类型
	got := ParseVector([]any{json.Number("1.5"), 2, int64(3)})
	if len(got) != 3 {
		t.Fatalf("应支持多种数值类型：%v", got)
	}
	if got[0] != 1.5 || got[1] != 2 || got[2] != 3 {
		t.Fatalf("值不对：%v", got)
	}
}

// ---------- 故障日志抑制 ----------

// 首次失败打 error，之后降到 debug；恢复后重新 arm。
func TestFailureLog(t *testing.T) {
	logger := NewFailureLog("milvus")

	if !logger.IsArmed() {
		t.Fatal("初始应是 armed")
	}

	logger.Failure("连不上")
	if logger.IsArmed() {
		t.Fatal("失败后应 disarm")
	}

	// 再失败也不重新 arm
	logger.Failure("还是连不上")
	if logger.IsArmed() {
		t.Fatal("仍应是 disarm")
	}

	// 恢复后重新 arm
	logger.Success()
	if !logger.IsArmed() {
		t.Fatal("成功后应重新 armed")
	}

	// 再次失败又会打 error
	logger.Failure("又挂了")
	if logger.IsArmed() {
		t.Fatal("应再次 disarm")
	}
}

// ---------- 嵌入模型 ----------

// **本地模型优先**：配了本地说明用户想用本地的，全局只是兜底。
func TestActiveEmbeddingModel(t *testing.T) {
	cases := []struct {
		local  string
		global string
		want   string
	}{
		{"local-model", "global-model", "local-model"},
		{"", "global-model", "global-model"},
		{"   ", "global-model", "global-model"},
		{"local", "", "local"},
		{"", "", ""},
		{"  local  ", "global", "local"},
	}
	for _, c := range cases {
		if got := ActiveEmbeddingModel(c.local, c.global); got != c.want {
			t.Errorf("local=%q global=%q 应得 %q，实际 %q",
				c.local, c.global, c.want, got)
		}
	}
}

// ---------- 向量空间 ----------

// **nil 视为「未知」，不参与比较**：老数据没有记录模型与维度，
// 判成不匹配会让历史数据全部失效。
func TestSameVectorSpace(t *testing.T) {
	// 完全匹配
	if !SameVectorSpace("model-a", 768, "model-a", 768) {
		t.Fatal("应匹配")
	}

	// 模型不同
	if SameVectorSpace("model-a", 768, "model-b", 768) {
		t.Fatal("模型不同不该匹配")
	}

	// 维度不同
	if SameVectorSpace("model-a", 768, "model-a", 1024) {
		t.Fatal("维度不同不该匹配")
	}

	// **nil 不参与比较**
	if !SameVectorSpace(nil, nil, "anything", 768) {
		t.Fatal("nil 应视为未知，不参与比较")
	}
	if !SameVectorSpace(nil, 768, "model-a", 768) {
		t.Fatal("模型为 nil 时只比维度")
	}
	if !SameVectorSpace("model-a", nil, "model-a", 1024) {
		t.Fatal("维度为 nil 时只比模型")
	}

	// nil 但另一个字段不匹配
	if SameVectorSpace(nil, 512, "model-a", 768) {
		t.Fatal("维度不匹配应返回 false")
	}
}

func TestSpaceKey(t *testing.T) {
	// 都有值
	if got := spaceKey("model-a", 768); got != "model-a/768" {
		t.Fatalf("应拼成 model-a/768，实际 %q", got)
	}

	// 缺失用占位符而不是空串
	if got := spaceKey(nil, nil); got != "口径未知/?" {
		t.Fatalf("缺失应用占位符，实际 %q", got)
	}
	if got := spaceKey("", 768); got != "口径未知/768" {
		t.Fatalf("空模型应用占位符，实际 %q", got)
	}
	if got := spaceKey("model-a", nil); got != "model-a/?" {
		t.Fatalf("缺失维度应用问号，实际 %q", got)
	}
}

func TestReportSpaceMismatch(t *testing.T) {
	ResetWarnings()

	// 空列表返回 0
	if got := ReportSpaceMismatch(nil, "m", 768); got != 0 {
		t.Fatalf("空列表应返回 0，实际 %d", got)
	}

	skipped := []SkippedVector{
		{Model: "old-model", Dim: 512},
		{Model: "old-model", Dim: 512}, // 重复
		{Model: "another", Dim: 384},
	}
	// 返回跳过的**条数**（不是去重后的种类数）
	if got := ReportSpaceMismatch(skipped, "new-model", 768); got != 3 {
		t.Fatalf("应返回 3 条，实际 %d", got)
	}

	// 再次调用不会重复警告，但仍返回条数
	if got := ReportSpaceMismatch(skipped, "new-model", 768); got != 3 {
		t.Fatalf("应仍返回 3 条，实际 %d", got)
	}
}

// 一次查询可能跳过几百条，去重后只按空间组合警告。
func TestReportSpaceMismatchDeduplicates(t *testing.T) {
	ResetWarnings()

	// 100 条同样的不匹配，只算一个空间组合
	skipped := make([]SkippedVector, 100)
	for i := range skipped {
		skipped[i] = SkippedVector{Model: "old", Dim: 512}
	}

	count := ReportSpaceMismatch(skipped, "new", 768)
	if count != 100 {
		t.Fatalf("返回值应保留原始条数，实际 %d", count)
	}
}
