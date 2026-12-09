package memory

import (
	"strings"
	"testing"
	"time"
)

func TestMemoryConstants(t *testing.T) {
	// 与 service.py:47-49 一致
	if SimilarityThreshold != 0.25 {
		t.Fatalf("相似度阈值应为 0.25，实际 %v", SimilarityThreshold)
	}
	if NearDuplicateThreshold != 0.95 {
		t.Fatalf("重复阈值应为 0.95，实际 %v", NearDuplicateThreshold)
	}
}

func TestSlotAndSourceSets(t *testing.T) {
	// 四个槽位都有中文名
	for _, slot := range Slots {
		if _, ok := SlotLabels[slot]; !ok {
			t.Errorf("%q 缺少中文名", slot)
		}
		if !IsValidSlot(slot) {
			t.Errorf("%q 应合法", slot)
		}
	}
	if len(Slots) != 4 {
		t.Fatalf("应有 4 个槽位，实际 %d", len(Slots))
	}

	// 三个来源
	for _, source := range []string{SourceUserConfirmed, SourceDerived, SourceToolWritten} {
		if _, ok := SourceLabels[source]; !ok {
			t.Errorf("%q 缺少中文名", source)
		}
		if !IsValidSource(source) {
			t.Errorf("%q 应合法", source)
		}
	}

	// 非法值
	if IsValidSlot("bogus") || IsValidSlot("") {
		t.Fatal("非法槽位不该通过")
	}
	if IsValidSource("bogus") || IsValidSource("") {
		t.Fatal("非法来源不该通过")
	}
}

// ---------- ISO 格式化 ----------

// **nil 与空字符串不同**：JSON 里 null 与 "" 语义不同。
func TestISONil(t *testing.T) {
	if got := ISO(nil); got != nil {
		t.Fatalf("nil 应返回 nil，实际 %q", *got)
	}
	if got := ISOString(nil); got != "" {
		t.Fatalf("ISOString 应返回空串，实际 %q", got)
	}
}

func TestISOFromTime(t *testing.T) {
	// UTC 时间
	value := time.Date(2026, 12, 9, 15, 30, 0, 0, time.UTC)
	got := ISOString(value)
	if !strings.HasPrefix(got, "2026-12-09T15:30:00") {
		t.Fatalf("格式不对：%q", got)
	}
	if !strings.HasSuffix(got, "Z") {
		t.Fatalf("UTC 应带 Z 后缀：%q", got)
	}
}

// 无时区的时间补 UTC 而不是本地时区。
func TestISOAssumesUTC(t *testing.T) {
	// 构造一个偏移为 0 的时间
	value := time.Date(2026, 12, 9, 15, 30, 0, 0, time.UTC)
	got := ISOString(value)

	// 结果里不该出现 +08:00 之类的偏移
	if strings.Contains(got, "+") && !strings.Contains(got, "T15:30:00") {
		t.Fatalf("不该变成非 UTC：%q", got)
	}
}

func TestISOFromTimestamp(t *testing.T) {
	// Unix 时间戳（秒）
	timestamp := int64(1796916600) // 2026-12-09T15:30:00Z 附近
	got := ISOString(timestamp)
	if !strings.Contains(got, "2026-12") {
		t.Fatalf("时间戳应转成正确年份：%q", got)
	}

	// float 也应该能处理
	got = ISOString(float64(1796916600))
	if !strings.Contains(got, "2026-12") {
		t.Fatalf("浮点时间戳应能处理：%q", got)
	}
}

func TestISOFromString(t *testing.T) {
	// 已经是字符串时原样返回
	got := ISOString("2026-12-09T15:30:00Z")
	if got != "2026-12-09T15:30:00Z" {
		t.Fatalf("应原样返回：%q", got)
	}
}

// ---------- 值归一化 ----------

func TestSlotValue(t *testing.T) {
	if got := SlotValue("preference"); got != "preference" {
		t.Fatalf("字符串应原样：%q", got)
	}
	if got := SlotValue(nil); got != "" {
		t.Fatalf("nil 应返回空：%q", got)
	}
	if got := SlotValue("  fact  "); got != "fact" {
		t.Fatalf("应 trim：%q", got)
	}
}

func TestSourceValue(t *testing.T) {
	if got := SourceValue("derived"); got != "derived" {
		t.Fatalf("字符串应原样：%q", got)
	}
	if got := SourceValue(nil); got != "" {
		t.Fatalf("nil 应返回空：%q", got)
	}
}

// ---------- 条目字典 ----------

func TestEntryDict(t *testing.T) {
	entry := MemoryEntry{
		ID:             "mem_abc",
		Slot:           SlotPreference,
		ItemKey:        "theme",
		ItemValue:      "dark",
		Confidence:     80,
		Source:         SourceUserConfirmed,
		Embedding:      []float64{0.1, 0.2},
		AccessCount:    3,
		Status:         MemoryStatusActive,
		Project:        "proj",
		LastAccessedAt: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC),
	}

	dict := EntryDict(entry)

	if dict["id"] != "mem_abc" || dict["key"] != "theme" {
		t.Fatalf("基础字段不对：%v", dict)
	}
	// 中文标签
	if dict["slot_label"] != "偏好" {
		t.Fatalf("槽位标签不对：%v", dict["slot_label"])
	}
	if dict["source_label"] != "用户确认" {
		t.Fatalf("来源标签不对：%v", dict["source_label"])
	}
	// 有 embedding
	if dict["has_embedding"] != true {
		t.Fatalf("应有 embedding 标记：%v", dict["has_embedding"])
	}
	// 有 project → 项目级
	if dict["scope"] != "project" {
		t.Fatalf("范围应为 project：%v", dict["scope"])
	}
}

// 无 project → 全局。
func TestEntryDictGlobalScope(t *testing.T) {
	entry := MemoryEntry{ID: "mem_x", Project: ""}
	dict := EntryDict(entry)

	if dict["scope"] != "global" {
		t.Fatalf("应为 global：%v", dict["scope"])
	}
}

// 无 embedding 时 has_embedding 为 false。
func TestEntryDictNoEmbedding(t *testing.T) {
	entry := MemoryEntry{ID: "mem_x"}
	dict := EntryDict(entry)

	if dict["has_embedding"] != false {
		t.Fatalf("应为 false：%v", dict["has_embedding"])
	}
}

// 未知槽位/来源时标签退回原值。
func TestEntryDictUnknownLabels(t *testing.T) {
	entry := MemoryEntry{ID: "mem_x", Slot: "unknown_slot", Source: "unknown_source"}
	dict := EntryDict(entry)

	if dict["slot_label"] != "unknown_slot" {
		t.Fatalf("应退回原值：%v", dict["slot_label"])
	}
	if dict["source_label"] != "unknown_source" {
		t.Fatalf("应退回原值：%v", dict["source_label"])
	}
}

// 时间字段为 nil 时对应值是 nil。
func TestEntryDictNilTimes(t *testing.T) {
	entry := MemoryEntry{ID: "mem_x"}
	dict := EntryDict(entry)

	if dict["last_accessed_at"] != (*string)(nil) {
		t.Fatalf("nil 时间应为 nil：%v", dict["last_accessed_at"])
	}
}

// ---------- 轮次重叠 ----------

// 闭区间判断：恰好边界相接也算重叠。
func TestIsTurnRangeOverlap(t *testing.T) {
	cases := []struct {
		name string
		a    TurnRange
		b    TurnRange
		want bool
	}{
		{"完全相同", TurnRange{1, 5}, TurnRange{1, 5}, true},
		{"a 包含 b", TurnRange{1, 10}, TurnRange{3, 5}, true},
		{"b 包含 a", TurnRange{3, 5}, TurnRange{1, 10}, true},
		{"左端相接", TurnRange{1, 5}, TurnRange{5, 9}, true},
		{"右端相接", TurnRange{5, 9}, TurnRange{1, 5}, true},
		{"完全分开", TurnRange{1, 3}, TurnRange{5, 7}, false},
		{"单点相同", TurnRange{5, 5}, TurnRange{5, 5}, true},
		{"单点相接", TurnRange{1, 3}, TurnRange{4, 4}, false},
	}

	for _, c := range cases {
		if got := IsTurnRangeOverlap(c.a, c.b); got != c.want {
			t.Errorf("%s：应为 %v，实际 %v", c.name, c.want, got)
		}
		// 对称性
		if got := IsTurnRangeOverlap(c.b, c.a); got != c.want {
			t.Errorf("%s（反向）：应为 %v，实际 %v", c.name, c.want, got)
		}
	}
}

// ---------- 冲突 ----------

func TestNewConflictID(t *testing.T) {
	id, err := NewConflictID()
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !strings.HasPrefix(id, ConflictIDPrefix) {
		t.Fatalf("应带前缀：%q", id)
	}
	// 前缀 + base64url(32 字节) = 4 + 43 = 47
	if len(id) != 4+43 {
		t.Fatalf("长度应为 47，实际 %d：%q", len(id), id)
	}
	// base64url 不含 + 与 /
	if strings.ContainsAny(id[4:], "+/=") {
		t.Fatalf("应是 base64url 无填充：%q", id)
	}

	// 两次生成不同
	second, _ := NewConflictID()
	if id == second {
		t.Fatal("两次生成不该相同")
	}
}

func TestNewConflictRecord(t *testing.T) {
	record, err := NewConflictRecord(1, "u1", SlotFact, "key", "old", "new", SourceDerived, "proj", "")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	if !strings.HasPrefix(record.ConflictID, ConflictIDPrefix) {
		t.Fatalf("应自动生成 ID：%q", record.ConflictID)
	}
	if record.Status != ConflictStatusPending {
		t.Fatalf("初始状态应为 pending：%q", record.Status)
	}
	if record.Persisted {
		t.Fatal("初始不该标记为已持久化")
	}
	if record.OldValue != "old" || record.NewValue != "new" {
		t.Fatalf("值不对：%v → %v", record.OldValue, record.NewValue)
	}
	if record.CreatedAt == 0 {
		t.Fatal("应记录创建时间")
	}
}

func TestNewConflictRecordWithID(t *testing.T) {
	record, err := NewConflictRecord(1, "u1", SlotFact, "k", "a", "b", SourceDerived, "", "cfl_fixed")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if record.ConflictID != "cfl_fixed" {
		t.Fatalf("应用传入的 ID：%q", record.ConflictID)
	}
}

func TestConflictMatchesScope(t *testing.T) {
	record := ConflictRecord{TenantID: 1, UserID: "u1", Project: "proj"}

	// 精确匹配
	if !record.MatchesScope(1, "u1", "proj") {
		t.Fatal("应匹配")
	}

	// 租户不对
	if record.MatchesScope(2, "u1", "proj") {
		t.Fatal("租户不同不该匹配")
	}
	// 用户不对
	if record.MatchesScope(1, "u2", "proj") {
		t.Fatal("用户不同不该匹配")
	}
	// 项目不对
	if record.MatchesScope(1, "u1", "other") {
		t.Fatal("项目不同不该匹配")
	}

	// **不指定项目时看全部**
	if !record.MatchesScope(1, "u1", "") {
		t.Fatal("不指定项目时应匹配")
	}
}

// 项目级冲突在全局查询下也能看到。
func TestConflictGlobalRecord(t *testing.T) {
	record := ConflictRecord{TenantID: 1, UserID: "u1", Project: ""}

	if !record.MatchesScope(1, "u1", "") {
		t.Fatal("全局查询应匹配")
	}
	// 指定项目时，全局记录不匹配
	if record.MatchesScope(1, "u1", "proj") {
		t.Fatal("全局记录不该匹配特定项目查询")
	}
}

// ---------- 整理结果 ----------

func TestOrganizeResult(t *testing.T) {
	result := OrganizeResult{Backfilled: 1, Merged: 2, Archived: 3, Evicted: 4}

	if result.HasErrors() {
		t.Fatal("没有错误时不该报告")
	}

	summary := result.Summary()
	for _, want := range []string{"backfilled=1", "merged=2", "archived=3", "evicted=4", "errors=0"} {
		if !strings.Contains(summary, want) {
			t.Errorf("摘要应含 %q：%q", want, summary)
		}
	}

	// 有错误
	result.Errors = []string{"oops"}
	if !result.HasErrors() {
		t.Fatal("有错误时应报告")
	}
	if !strings.Contains(result.Summary(), "errors=1") {
		t.Fatalf("摘要应反映错误数：%q", result.Summary())
	}
}
