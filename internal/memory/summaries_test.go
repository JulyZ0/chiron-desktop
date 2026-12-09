package memory

import (
	"strings"
	"testing"
)

func TestSummaryColumns(t *testing.T) {
	// 14 列
	columns := strings.Split(SummaryColumns, ",")
	if len(columns) != 14 {
		t.Fatalf("应有 14 列，实际 %d：%v", len(columns), columns)
	}
	for _, want := range []string{"id", "content", "topics", "content_hash"} {
		if !strings.Contains(SummaryColumns, want) {
			t.Errorf("应含 %q", want)
		}
	}

	// 带向量的版本多三列
	if !strings.Contains(SummaryColumnsWithVector, "embedding") {
		t.Fatal("应含 embedding")
	}
	if !strings.Contains(SummaryColumnsWithVector, "embedding_model") {
		t.Fatal("应含 embedding_model")
	}
	if !strings.Contains(SummaryColumnsWithVector, "embedding_dim") {
		t.Fatal("应含 embedding_dim")
	}

	if MilvusCollection != "memory_store" {
		t.Fatalf("集合名不对：%q", MilvusCollection)
	}
}

// ---------- ID ----------

func TestNewSummaryID(t *testing.T) {
	id, err := NewSummaryID()
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !strings.HasPrefix(id, "sms_") {
		t.Fatalf("应带前缀：%q", id)
	}
	// 前缀 4 + 20 位 hex = 24
	if len(id) != 24 {
		t.Fatalf("长度应为 24，实际 %d：%q", len(id), id)
	}
	if !IsValidSummaryID(id) {
		t.Fatalf("生成的 ID 应合法：%q", id)
	}

	// 两次不同
	second, _ := NewSummaryID()
	if id == second {
		t.Fatal("两次生成不该相同")
	}
}

func TestIsValidSummaryID(t *testing.T) {
	valid := "sms_" + strings.Repeat("a", 20)
	if !IsValidSummaryID(valid) {
		t.Fatal("合法 ID 应通过")
	}

	invalid := []string{
		"sms_" + strings.Repeat("a", 19), // 太短
		"sms_" + strings.Repeat("a", 21), // 太长
		"xxx_" + strings.Repeat("a", 20), // 前缀不对
		"sms_" + strings.Repeat("A", 20), // 大写
		"sms_" + strings.Repeat("z", 20), // 非十六进制
		"",
	}
	for _, id := range invalid {
		if IsValidSummaryID(id) {
			t.Errorf("%q 不该合法", id)
		}
	}
}

// ---------- 内容哈希 ----------

// 租户与用户参与哈希：不同用户写下的相同内容不该被当成重复。
func TestComputeHash(t *testing.T) {
	first := ComputeHash(1, "u1", "内容")

	if !strings.HasPrefix(first, "sha256:") {
		t.Fatalf("应带算法前缀：%q", first)
	}
	// "sha256:" 7 + 40 = 47
	if len(first) != 47 {
		t.Fatalf("长度应为 47，实际 %d：%q", len(first), first)
	}

	// 确定性
	if ComputeHash(1, "u1", "内容") != first {
		t.Fatal("同一输入应得同一哈希")
	}

	// 租户不同 → 哈希不同
	if ComputeHash(2, "u1", "内容") == first {
		t.Fatal("租户不同该得不同哈希")
	}
	// 用户不同 → 哈希不同
	if ComputeHash(1, "u2", "内容") == first {
		t.Fatal("用户不同该得不同哈希")
	}
	// 内容不同 → 哈希不同
	if ComputeHash(1, "u1", "别的内容") == first {
		t.Fatal("内容不同该得不同哈希")
	}
}

// ---------- 行映射 ----------

func baseSummaryRow() map[string]any {
	return map[string]any{
		"id":               "sms_abc",
		"tenant_id":        int64(1),
		"user_id":          "u1",
		"session_id":       "s1",
		"content":          "摘要内容",
		"topics":           `["数据库","选型"]`,
		"entities":         `{"数据库":["PG","MySQL"]}`,
		"turn_start":       int64(1),
		"turn_end":         int64(5),
		"content_hash":     "sha256:abc",
		"access_count":     int64(3),
		"last_accessed_at": nil,
		"status":           "active",
		"created_at":       float64(1796916600),
	}
}

func TestRowToSummaryEntry(t *testing.T) {
	entry, err := RowToSummaryEntry(baseSummaryRow())
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	if entry.ID != "sms_abc" || entry.TenantID != 1 {
		t.Fatalf("基础字段不对：%+v", entry)
	}
	if entry.Content != "摘要内容" {
		t.Fatalf("内容不对：%q", entry.Content)
	}
	if len(entry.Topics) != 2 || entry.Topics[0] != "数据库" {
		t.Fatalf("topics 应解析：%v", entry.Topics)
	}
	if len(entry.Entities["数据库"]) != 2 {
		t.Fatalf("entities 应解析：%v", entry.Entities)
	}
	if entry.TurnStart != 1 || entry.TurnEnd != 5 {
		t.Fatalf("轮次不对：%d-%d", entry.TurnStart, entry.TurnEnd)
	}
}

func TestRowToSummaryEntryMissingID(t *testing.T) {
	row := baseSummaryRow()
	delete(row, "id")
	if _, err := RowToSummaryEntry(row); err == nil {
		t.Fatal("缺 id 应报错")
	}
}

// topics / entities 在 jsonb 列里可能是字符串也可能是已解析的对象。
func TestRowToSummaryEntryBothForms(t *testing.T) {
	// 已是数组/对象
	row := baseSummaryRow()
	row["topics"] = []string{"a", "b"}
	row["entities"] = map[string][]string{"k": {"v"}}

	entry, err := RowToSummaryEntry(row)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(entry.Topics) != 2 || entry.Topics[0] != "a" {
		t.Fatalf("数组形式应能处理：%v", entry.Topics)
	}
	if len(entry.Entities["k"]) != 1 {
		t.Fatalf("对象形式应能处理：%v", entry.Entities)
	}
}

// 损坏的 JSON 返回空集合而不是报错。
func TestRowToSummaryEntryCorruptJSON(t *testing.T) {
	row := baseSummaryRow()
	row["topics"] = "not json"
	row["entities"] = "{{{"

	entry, err := RowToSummaryEntry(row)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(entry.Topics) != 0 {
		t.Fatalf("损坏的 topics 应为空：%v", entry.Topics)
	}
	if len(entry.Entities) != 0 {
		t.Fatalf("损坏的 entities 应为空：%v", entry.Entities)
	}
}

// 空 status 要补默认值。
func TestRowToSummaryEntryDefaultStatus(t *testing.T) {
	row := baseSummaryRow()
	row["status"] = ""

	entry, _ := RowToSummaryEntry(row)
	if entry.Status != MemoryStatusActive {
		t.Fatalf("应补默认状态，实际 %q", entry.Status)
	}
}

// last_accessed_at 为 nil 时指针也是 nil。
func TestRowToSummaryEntryNilLastAccessed(t *testing.T) {
	entry, _ := RowToSummaryEntry(baseSummaryRow())
	if entry.LastAccessedAt != nil {
		t.Fatalf("nil 应保持 nil：%v", entry.LastAccessedAt)
	}

	// 有值时转成指针
	row := baseSummaryRow()
	row["last_accessed_at"] = float64(1796916600)
	entry, _ = RowToSummaryEntry(row)
	if entry.LastAccessedAt == nil || *entry.LastAccessedAt == 0 {
		t.Fatal("应解析出时间戳")
	}
}

// 向量列要解析，空向量为 nil。
func TestRowToSummaryEntryVector(t *testing.T) {
	row := baseSummaryRow()
	row["embedding"] = `[0.1,0.2]`
	row["embedding_model"] = "text-embedding-3"
	row["embedding_dim"] = int64(2)

	entry, _ := RowToSummaryEntry(row)
	if len(entry.Embedding) != 2 {
		t.Fatalf("向量应解析：%v", entry.Embedding)
	}
	if entry.EmbeddingModel != "text-embedding-3" {
		t.Fatalf("模型不对：%q", entry.EmbeddingModel)
	}
	if entry.EmbeddingDim != 2 {
		t.Fatalf("维度不对：%d", entry.EmbeddingDim)
	}

	// 空向量
	row = baseSummaryRow()
	row["embedding"] = "[]"
	entry, _ = RowToSummaryEntry(row)
	if entry.Embedding != nil {
		t.Fatalf("空向量应为 nil：%v", entry.Embedding)
	}
}

// ---------- 数值类型覆盖 ----------

// 漏一个数值类型就让整列静默变成 0。
func TestRowToSummaryEntryNumericTypes(t *testing.T) {
	cases := []struct {
		value any
		want  int64
	}{
		{int(5), 5},
		{int32(5), 5},
		{int64(5), 5},
		{float64(5), 5},
		{"not a number", 0},
		{nil, 0},
	}

	for _, c := range cases {
		row := baseSummaryRow()
		row["tenant_id"] = c.value
		entry, err := RowToSummaryEntry(row)
		if err != nil {
			t.Errorf("%v 不该报错：%v", c.value, err)
			continue
		}
		if entry.TenantID != c.want {
			t.Errorf("tenant_id=%v 应转成 %d，实际 %d", c.value, c.want, entry.TenantID)
		}
	}
}

// ---------- 辅助 ----------

func TestParseStringList(t *testing.T) {
	if got := parseStringList(nil); len(got) != 0 {
		t.Fatalf("nil 应为空：%v", got)
	}
	if got := parseStringList(`["a"]`); len(got) != 1 || got[0] != "a" {
		t.Fatalf("JSON 字符串应解析：%v", got)
	}
	if got := parseStringList([]string{"b"}); len(got) != 1 {
		t.Fatalf("切片应原样：%v", got)
	}
	// []any 要转换
	if got := parseStringList([]any{"c", 42}); len(got) != 2 || got[1] != "42" {
		t.Fatalf("[]any 应转换：%v", got)
	}
	if got := parseStringList(""); len(got) != 0 {
		t.Fatalf("空串应为空：%v", got)
	}
}

func TestParseStringMap(t *testing.T) {
	if got := parseStringMap(nil); len(got) != 0 {
		t.Fatalf("nil 应为空：%v", got)
	}
	if got := parseStringMap(`{"k":["v"]}`); len(got["k"]) != 1 {
		t.Fatalf("JSON 应解析：%v", got)
	}
	if got := parseStringMap(map[string][]string{"a": {"b"}}); len(got["a"]) != 1 {
		t.Fatalf("map 应原样：%v", got)
	}
	// map[string]any 要转换
	if got := parseStringMap(map[string]any{"x": []any{"y"}}); len(got["x"]) != 1 {
		t.Fatalf("map[string]any 应转换：%v", got)
	}
}
