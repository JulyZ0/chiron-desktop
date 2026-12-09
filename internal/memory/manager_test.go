package memory

import (
	"errors"
	"strings"
	"testing"
)

// ---------- 键构造 ----------

func TestShortTermKey(t *testing.T) {
	got := ShortTermKey(1, "u1", "s1")
	if got != "memory:1:u1:s1" {
		t.Fatalf("键不对：%q", got)
	}
}

func TestShortTermPattern(t *testing.T) {
	got := ShortTermPattern(1, "u1")
	if got != "memory:1:u1:*" {
		t.Fatalf("模式不对：%q", got)
	}
}

// ---------- 短期记录 ----------

func TestBuildShortTermRecord(t *testing.T) {
	record := BuildShortTermRecord("mem_1", "内容", "1796916600", nil)

	if record.ID != "mem_1" || record.Content != "内容" {
		t.Fatalf("字段不对：%+v", record)
	}
	if record.CreatedAt != "1796916600" {
		t.Fatalf("时间不对：%q", record.CreatedAt)
	}
	// **nil metadata 写空对象而不是 null**：读取方统一按对象处理
	if record.Metadata == nil {
		t.Fatal("metadata 应是空对象而不是 nil")
	}

	// 有 metadata 时原样保留
	record = BuildShortTermRecord("mem_1", "内容", "0", map[string]any{"k": "v"})
	if record.Metadata["k"] != "v" {
		t.Fatalf("metadata 不对：%v", record.Metadata)
	}
}

func TestEncodeShortTermRecord(t *testing.T) {
	record := BuildShortTermRecord("mem_1", "内容", "123", nil)
	encoded, err := EncodeShortTermRecord(record)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !strings.Contains(encoded, "mem_1") {
		t.Fatalf("应含 ID：%q", encoded)
	}
	if !strings.HasPrefix(encoded, "{") {
		t.Fatalf("应是 JSON 对象：%q", encoded)
	}
}

// ---------- 短期解析 ----------

func TestParseShortTermRecords(t *testing.T) {
	raws := []string{
		`{"id":"mem_1","content":"第一条","created_at":"100","metadata":{}}`,
		`{"id":"mem_2","content":"第二条","created_at":"200","metadata":{"k":"v"}}`,
	}

	items := ParseShortTermRecords(raws)
	if len(items) != 2 {
		t.Fatalf("应解析出 2 条：%v", items)
	}
	if items[0].MemoryID != "mem_1" {
		t.Fatalf("第一条不对：%+v", items[0])
	}
	// **relevance 是固定的假分数**
	if items[0].Relevance != ShortTermRelevance {
		t.Fatalf("相关性应为 %v，实际 %v", ShortTermRelevance, items[0].Relevance)
	}
	if items[0].MemoryType != MemoryTypeShortTerm {
		t.Fatalf("类型不对：%q", items[0].MemoryType)
	}
	if items[1].Metadata["k"] != "v" {
		t.Fatalf("metadata 不对：%v", items[1].Metadata)
	}
}

// **单条解析失败只跳过那一条**：列表里混进一条坏数据
// 不该让整个查询返回空。
func TestParseShortTermRecordsSkipsCorrupt(t *testing.T) {
	raws := []string{
		`{"id":"mem_1","content":"好","created_at":"100"}`,
		`not json`,
		`{"id":"","content":"缺 ID"}`,
		`{"id":"mem_2","content":""}`,
		`{"id":"mem_3","content":"也好","created_at":"300"}`,
	}

	items := ParseShortTermRecords(raws)
	if len(items) != 2 {
		t.Fatalf("应只剩 2 条：%v", items)
	}
	if items[0].MemoryID != "mem_1" || items[1].MemoryID != "mem_3" {
		t.Fatalf("保留的不对：%v", items)
	}
}

func TestParseShortTermRecordsEmpty(t *testing.T) {
	if got := ParseShortTermRecords(nil); len(got) != 0 {
		t.Fatalf("空输入应返回空：%v", got)
	}
}

// metadata 缺失时补空对象。
func TestParseShortTermRecordsNilMetadata(t *testing.T) {
	raws := []string{`{"id":"mem_1","content":"内容"}`}
	items := ParseShortTermRecords(raws)

	if len(items) != 1 {
		t.Fatalf("应解析出 1 条：%v", items)
	}
	if items[0].Metadata == nil {
		t.Fatal("metadata 应是空对象")
	}
}

// ---------- 排序与截断 ----------

func TestMergeAndRank(t *testing.T) {
	items := []MemoryItem{
		{MemoryID: "a", Relevance: 0.3},
		{MemoryID: "b", Relevance: 0.9},
		{MemoryID: "c", Relevance: 0.6},
	}

	ranked := MergeAndRank(items, 10)

	// 降序
	if ranked[0].MemoryID != "b" || ranked[1].MemoryID != "c" || ranked[2].MemoryID != "a" {
		t.Fatalf("排序不对：%v", ranked)
	}
}

func TestMergeAndRankTruncates(t *testing.T) {
	items := make([]MemoryItem, 10)
	for i := range items {
		items[i] = MemoryItem{MemoryID: string(rune('a' + i)), Relevance: float64(i)}
	}

	ranked := MergeAndRank(items, 3)
	if len(ranked) != 3 {
		t.Fatalf("应截到 3 条，实际 %d", len(ranked))
	}
	// 最高的三个
	if ranked[0].Relevance != 9 {
		t.Fatalf("最高的应排第一：%v", ranked[0])
	}
}

// **排序要稳定**：相关性相同的两条，先入的排前面。
func TestMergeAndRankStable(t *testing.T) {
	items := []MemoryItem{
		{MemoryID: "first", Relevance: 0.5},
		{MemoryID: "second", Relevance: 0.5},
		{MemoryID: "third", Relevance: 0.5},
	}

	ranked := MergeAndRank(items, 10)

	// 顺序应保持原样
	if ranked[0].MemoryID != "first" || ranked[1].MemoryID != "second" || ranked[2].MemoryID != "third" {
		t.Fatalf("稳定排序被破坏：%v", ranked)
	}
}

func TestMergeAndRankDoesNotMutate(t *testing.T) {
	items := []MemoryItem{
		{MemoryID: "a", Relevance: 0.1},
		{MemoryID: "b", Relevance: 0.9},
	}

	_ = MergeAndRank(items, 10)
	// 原切片顺序不该变
	if items[0].MemoryID != "a" {
		t.Fatal("不该修改原切片")
	}
}

func TestMergeAndRankDefaultTopK(t *testing.T) {
	items := make([]MemoryItem, 10)
	for i := range items {
		items[i] = MemoryItem{Relevance: float64(i)}
	}

	// topK <= 0 用默认 5
	ranked := MergeAndRank(items, 0)
	if len(ranked) != 5 {
		t.Fatalf("应用默认 5，实际 %d", len(ranked))
	}
}

func TestMergeAndRankEmpty(t *testing.T) {
	if got := MergeAndRank(nil, 5); len(got) != 0 {
		t.Fatalf("空输入应返回空：%v", got)
	}
}

// ---------- 类型分派 ----------

// `all` 查两者；只指定一种时只查那一种。
func TestShouldQueryType(t *testing.T) {
	// all 全查
	if !ShouldQueryType(MemoryTypeAll, MemoryTypeShortTerm) {
		t.Fatal("all 应查短期")
	}
	if !ShouldQueryType(MemoryTypeAll, MemoryTypeLongTerm) {
		t.Fatal("all 应查长期")
	}

	// 指定类型
	if !ShouldQueryType(MemoryTypeShortTerm, MemoryTypeShortTerm) {
		t.Fatal("应查短期")
	}
	if ShouldQueryType(MemoryTypeShortTerm, MemoryTypeLongTerm) {
		t.Fatal("不该查长期")
	}
}

// **源实现的 else 会把任何未知类型都当长期处理**——
// 那会让一个拼错的类型名静默写进 Milvus。
func TestNormalizeMemoryType(t *testing.T) {
	// 合法值原样
	for _, known := range MemoryTypes {
		if got := NormalizeMemoryType(known); got != known {
			t.Errorf("%q 应原样返回，实际 %q", known, got)
		}
	}

	// 大小写与空白
	if got := NormalizeMemoryType("  SHORT_TERM  "); got != MemoryTypeShortTerm {
		t.Fatalf("应归一化：%q", got)
	}

	// 未知值退到短期（不是长期）
	if got := NormalizeMemoryType("bogus"); got != MemoryTypeShortTerm {
		t.Fatalf("未知类型应退到短期，实际 %q", got)
	}
	if got := NormalizeMemoryType(""); got != MemoryTypeShortTerm {
		t.Fatalf("空值应退到短期，实际 %q", got)
	}
}

// ---------- 保存结果 ----------

func TestSaveResult(t *testing.T) {
	// 成功
	saved := SavedResult("mem_1")
	dict := saved.Dict()

	if dict["memory_id"] != "mem_1" || dict["status"] != "saved" {
		t.Fatalf("字段不对：%v", dict)
	}
	// 成功时不该有 error 字段
	if _, ok := dict["error"]; ok {
		t.Fatalf("成功时不该有 error：%v", dict)
	}

	// 失败
	failed := FailedResult("mem_2", errors.New("Redis 挂了"))
	dict = failed.Dict()

	if dict["status"] != "failed" {
		t.Fatalf("状态不对：%v", dict)
	}
	if dict["error"] != "Redis 挂了" {
		t.Fatalf("错误应透出：%v", dict)
	}
}

// nil 错误时不该 panic。
func TestFailedResultNilError(t *testing.T) {
	result := FailedResult("mem_1", nil)
	if result.Status != "failed" {
		t.Fatalf("状态应是 failed：%q", result.Status)
	}
	if result.Error != "" {
		t.Fatalf("错误应为空：%q", result.Error)
	}
}

// ---------- 记忆项 ----------

func TestMemoryItemDict(t *testing.T) {
	item := MemoryItem{
		MemoryID:   "mem_1",
		Content:    "内容",
		Relevance:  0.8,
		CreatedAt:  "100",
		MemoryType: MemoryTypeShortTerm,
		Metadata:   map[string]any{"k": "v"},
	}

	dict := item.Dict()
	if dict["memory_id"] != "mem_1" {
		t.Fatalf("ID 不对：%v", dict)
	}
	if dict["relevance"] != 0.8 {
		t.Fatalf("相关性不对：%v", dict)
	}
}

// nil metadata 要变空对象。
func TestMemoryItemDictNilMetadata(t *testing.T) {
	item := MemoryItem{MemoryID: "mem_1"}
	dict := item.Dict()

	metadata, ok := dict["metadata"].(map[string]any)
	if !ok || len(metadata) != 0 {
		t.Fatalf("metadata 应是空对象：%v", dict["metadata"])
	}
}
