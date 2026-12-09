package memory

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestColumns(t *testing.T) {
	// 15 列，与 _COLUMNS 一致
	columns := strings.Split(MemoryColumns, ",")
	if len(columns) != 15 {
		t.Fatalf("应有 15 列，实际 %d：%v", len(columns), columns)
	}
	for _, want := range []string{"id", "tenant_id", "item_value", "embedding", "project"} {
		if !strings.Contains(MemoryColumns, want) {
			t.Errorf("列清单应含 %q", want)
		}
	}

	// 淘汰查询只取 4 列
	eviction := strings.Split(EvictionColumns, ",")
	if len(eviction) != 4 {
		t.Fatalf("淘汰列应有 4 个，实际 %d", len(eviction))
	}
}

// ---------- JSONB ----------

func TestToJSONB(t *testing.T) {
	// nil 保持 nil，不写成 "null" 字符串
	got, err := ToJSONB(nil)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if got != nil {
		t.Fatalf("nil 应保持 nil，实际 %v", got)
	}

	// 普通值序列化
	got, err = ToJSONB(map[string]any{"a": 1})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	text, ok := got.(string)
	if !ok {
		t.Fatalf("应返回字符串：%T", got)
	}
	if text != `{"a":1}` {
		t.Fatalf("序列化不对：%q", text)
	}
}

func TestFromJSONB(t *testing.T) {
	// 合法 JSON
	got := FromJSONB(`{"a":1}`)
	object, ok := got.(map[string]any)
	if !ok || object["a"] != float64(1) {
		t.Fatalf("应解析成对象：%v", got)
	}

	// 非法 JSON 返回原字符串：把整行读崩比返回原始文本更难排查
	got = FromJSONB("not json")
	if got != "not json" {
		t.Fatalf("非法 JSON 应原样返回：%v", got)
	}

	// 非字符串原样返回
	got = FromJSONB(42)
	if got != 42 {
		t.Fatalf("非字符串应原样返回：%v", got)
	}
	got = FromJSONB(nil)
	if got != nil {
		t.Fatalf("nil 应原样返回：%v", got)
	}
}

// ---------- 行映射 ----------

func baseRow() map[string]any {
	return map[string]any{
		"id":               "mem_abc",
		"tenant_id":        int64(1),
		"user_id":          "u1",
		"slot":             `"preference"`,
		"item_key":         "theme",
		"item_value":       `{"value":"dark"}`,
		"confidence":       int64(80),
		"source":           `"user"`,
		"embedding":        nil,
		"access_count":     int64(3),
		"last_accessed_at": nil,
		"status":           "active",
		"created_at":       nil,
		"updated_at":       nil,
		"project":          "proj",
	}
}

func TestRowToEntry(t *testing.T) {
	entry, err := RowToEntry(baseRow())
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	if entry.ID != "mem_abc" || entry.TenantID != 1 || entry.UserID != "u1" {
		t.Fatalf("基础字段不对：%+v", entry)
	}
	if entry.Confidence != 80 || entry.AccessCount != 3 {
		t.Fatalf("数值字段不对：%+v", entry)
	}
	if entry.Project != "proj" {
		t.Fatalf("project 不对：%q", entry.Project)
	}
	// JSONB 字段要解码
	if entry.Slot != "preference" {
		t.Fatalf("slot 应解码：%v", entry.Slot)
	}
	value, ok := entry.ItemValue.(map[string]any)
	if !ok || value["value"] != "dark" {
		t.Fatalf("item_value 应解码：%v", entry.ItemValue)
	}
}

func TestRowToEntryMissingID(t *testing.T) {
	row := baseRow()
	delete(row, "id")
	if _, err := RowToEntry(row); err == nil {
		t.Fatal("缺 id 应报错")
	}

	row["id"] = ""
	if _, err := RowToEntry(row); err == nil {
		t.Fatal("空 id 应报错")
	}
}

// project 的 NULL 要变成空串，否则下游拼字符串会变成 "<nil>"。
func TestRowToEntryNilProject(t *testing.T) {
	row := baseRow()
	row["project"] = nil

	entry, err := RowToEntry(row)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if entry.Project != "" {
		t.Fatalf("nil project 应为空串，实际 %q", entry.Project)
	}
}

// 空 status 要补默认值。
func TestRowToEntryDefaultStatus(t *testing.T) {
	row := baseRow()
	row["status"] = ""

	entry, _ := RowToEntry(row)
	if entry.Status != MemoryStatusActive {
		t.Fatalf("应补默认状态，实际 %q", entry.Status)
	}
}

// ---------- embedding 解析 ----------

func TestRowToEntryEmbeddingForms(t *testing.T) {
	// 形式 1：JSON 字符串
	row := baseRow()
	row["embedding"] = `[0.1,0.2,0.3]`
	entry, err := RowToEntry(row)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(entry.Embedding) != 3 {
		t.Fatalf("应解析出 3 个分量：%v", entry.Embedding)
	}
	if math.Abs(entry.Embedding[0]-0.1) > 1e-9 {
		t.Fatalf("分量不对：%v", entry.Embedding)
	}

	// 形式 2：已经是数组
	row["embedding"] = []any{float64(1), float64(2)}
	entry, _ = RowToEntry(row)
	if len(entry.Embedding) != 2 {
		t.Fatalf("数组形式应解析：%v", entry.Embedding)
	}

	// 形式 3：NULL
	row["embedding"] = nil
	entry, _ = RowToEntry(row)
	if entry.Embedding != nil {
		t.Fatalf("NULL 应为 nil：%v", entry.Embedding)
	}
}

// 空数组返回 nil：长度为 0 的向量会让相似度计算除零。
func TestRowToEntryEmptyEmbedding(t *testing.T) {
	row := baseRow()
	row["embedding"] = `[]`

	entry, _ := RowToEntry(row)
	if entry.Embedding != nil {
		t.Fatalf("空数组应为 nil：%v", entry.Embedding)
	}
}

// 损坏的向量返回 nil，不让整行读崩。
func TestRowToEntryCorruptEmbedding(t *testing.T) {
	for _, raw := range []any{
		"not json",
		`["a","b"]`, // 非数值
		`{"k":1}`,   // 不是数组
		42,          // 不是数组也不是字符串
	} {
		row := baseRow()
		row["embedding"] = raw
		entry, err := RowToEntry(row)
		if err != nil {
			t.Errorf("%v 不该让整行失败：%v", raw, err)
			continue
		}
		if entry.Embedding != nil {
			t.Errorf("%v 应解析为 nil：%v", raw, entry.Embedding)
		}
	}
}

// ---------- 数值类型覆盖 ----------

// 漏一个数值类型就让整列静默变成 0。
func TestRowToEntryNumericTypes(t *testing.T) {
	cases := []struct {
		value any
		want  int64
	}{
		{int(5), 5},
		{int32(5), 5},
		{int64(5), 5},
		{float64(5), 5},
		{float32(5), 5},
		{json.Number("5"), 5},
		{"not a number", 0},
		{nil, 0},
	}

	for _, c := range cases {
		row := baseRow()
		row["tenant_id"] = c.value
		entry, err := RowToEntry(row)
		if err != nil {
			t.Errorf("%v 不该报错：%v", c.value, err)
			continue
		}
		if entry.TenantID != c.want {
			t.Errorf("tenant_id=%v 应转成 %d，实际 %d", c.value, c.want, entry.TenantID)
		}
	}
}

// ---------- ID 生成 ----------

func TestNewEntryID(t *testing.T) {
	id, err := NewEntryID()
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !strings.HasPrefix(id, "mem_") {
		t.Fatalf("应以前缀开头：%q", id)
	}
	if len(id) != 4+24 {
		t.Fatalf("总长应为 28，实际 %d：%q", len(id), id)
	}
	if !IsValidEntryID(id) {
		t.Fatalf("生成的 ID 应合法：%q", id)
	}

	// 两次生成不该相同
	second, _ := NewEntryID()
	if id == second {
		t.Fatal("两次生成不该相同")
	}
}

func TestIsValidEntryID(t *testing.T) {
	valid := "mem_" + strings.Repeat("a", 24)
	if !IsValidEntryID(valid) {
		t.Fatal("合法 ID 应通过")
	}

	invalid := []string{
		"mem_" + strings.Repeat("a", 23), // 太短
		"mem_" + strings.Repeat("a", 25), // 太长
		"xxx_" + strings.Repeat("a", 24), // 前缀不对
		"mem_" + strings.Repeat("A", 24), // 大写
		"mem_" + strings.Repeat("z", 24), // 非十六进制
		"",
	}
	for _, id := range invalid {
		if IsValidEntryID(id) {
			t.Errorf("%q 不该合法", id)
		}
	}
}

// ---------- 向量计算 ----------

func TestCosineSimilarity(t *testing.T) {
	// 相同向量
	if got := CosineSimilarity([]float64{1, 0, 0}, []float64{1, 0, 0}); math.Abs(got-1) > 1e-9 {
		t.Fatalf("相同向量应为 1，实际 %v", got)
	}

	// 正交向量
	if got := CosineSimilarity([]float64{1, 0}, []float64{0, 1}); math.Abs(got) > 1e-9 {
		t.Fatalf("正交向量应为 0，实际 %v", got)
	}

	// 相反向量
	if got := CosineSimilarity([]float64{1, 0}, []float64{-1, 0}); math.Abs(got+1) > 1e-9 {
		t.Fatalf("相反向量应为 -1，实际 %v", got)
	}
}

// 长度不一致时返回 0：不同模型产生的向量混在一起，
// 返回 0 让这条自然排最后，比让整个查询失败好。
func TestCosineSimilarityMismatch(t *testing.T) {
	if got := CosineSimilarity([]float64{1, 2}, []float64{1, 2, 3}); got != 0 {
		t.Fatalf("长度不一致应返回 0，实际 %v", got)
	}
	if got := CosineSimilarity(nil, []float64{1}); got != 0 {
		t.Fatalf("空向量应返回 0，实际 %v", got)
	}
	// 零向量
	if got := CosineSimilarity([]float64{0, 0}, []float64{1, 1}); got != 0 {
		t.Fatalf("零向量应返回 0，实际 %v", got)
	}
}

func TestNormalizeEmbedding(t *testing.T) {
	normalized := NormalizeEmbedding([]float64{3, 4})
	// 3-4-5 直角三角形：归一化后是 0.6, 0.8
	if math.Abs(normalized[0]-0.6) > 1e-9 || math.Abs(normalized[1]-0.8) > 1e-9 {
		t.Fatalf("归一化不对：%v", normalized)
	}

	// 归一化之后与自己算余弦应得 1
	self := CosineSimilarity(normalized, normalized)
	if math.Abs(self-1) > 1e-9 {
		t.Fatalf("自相似应为 1，实际 %v", self)
	}

	// 零向量原样返回（不能除以 0）
	zero := NormalizeEmbedding([]float64{0, 0})
	if zero[0] != 0 || zero[1] != 0 {
		t.Fatalf("零向量应原样返回：%v", zero)
	}
}

// ---------- 结构 ----------

func TestEvictionRow(t *testing.T) {
	row := EvictionRow{ID: "mem_x", Confidence: 50, Source: "user"}
	if row.ID != "mem_x" || row.Confidence != 50 {
		t.Fatalf("字段不对：%+v", row)
	}
}

func TestUpsertResult(t *testing.T) {
	result := UpsertResult{Inserted: true, Protected: false}
	if !result.Inserted || result.Protected {
		t.Fatalf("字段不对：%+v", result)
	}
}
