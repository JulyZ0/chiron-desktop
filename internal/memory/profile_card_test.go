package memory

import (
	"testing"
	"time"
)

func TestProfileCardConstants(t *testing.T) {
	// 与 profile_card.py:19-21 一致
	if ProfileCacheTTL != 60 {
		t.Fatalf("缓存 TTL 应为 60，实际 %d", ProfileCacheTTL)
	}
	if ArchiveThresholdDays != 180 {
		t.Fatalf("归档阈值应为 180 天，实际 %d", ArchiveThresholdDays)
	}
	if MaxProfileItems != 200 {
		t.Fatalf("条目上限应为 200，实际 %d", MaxProfileItems)
	}
}

func TestProfileCacheKey(t *testing.T) {
	got := ProfileCacheKey(1, "u1")
	if got != "memory:profile:1:u1" {
		t.Fatalf("键不对：%q", got)
	}
}

// ---------- 字典化 ----------

func TestItemToDict(t *testing.T) {
	confirmed := 1796916600.0
	item := ProfileItem{
		Slot:        SlotPreference,
		ItemKey:     "theme",
		ItemValue:   "dark",
		Confidence:  80,
		Source:      SourceUserConfirmed,
		Version:     2,
		ConfirmedAt: &confirmed,
		CreatedAt:   1796916600,
	}

	dict := ItemToDict(item)
	if dict["slot"] != SlotPreference || dict["item_key"] != "theme" {
		t.Fatalf("字段不对：%v", dict)
	}
	if dict["confidence"] != 80 || dict["version"] != 2 {
		t.Fatalf("数值不对：%v", dict)
	}
	// 不含 id：档案项的唯一性由 (slot, item_key) 决定
	if _, ok := dict["id"]; ok {
		t.Fatal("不该含 id")
	}
}

func TestItemsToDicts(t *testing.T) {
	items := []ProfileItem{
		{Slot: SlotFact, ItemKey: "a"},
		{Slot: SlotFact, ItemKey: "b"},
	}
	dicts := ItemsToDicts(items)
	if len(dicts) != 2 {
		t.Fatalf("应有 2 个：%v", dicts)
	}
	if ItemsToDicts(nil) == nil {
		t.Fatal("nil 应返回非 nil 的空切片")
	}
}

// ---------- 归档判定 ----------

// **用户亲手确认的东西不该因为「很久没提及」就被删掉**。
func TestShouldArchiveUserConfirmed(t *testing.T) {
	now := time.Now()
	item := ProfileItem{
		Source:           SourceUserConfirmed,
		Confidence:       10,  // 低置信
		LastReferencedAt: nil, // 从未引用
	}

	if ShouldArchive(item, now) {
		t.Fatal("用户确认的永不归档")
	}
}

func TestShouldArchiveConditions(t *testing.T) {
	now := time.Now()
	oldEnough := float64(now.Add(-181 * 24 * time.Hour).Unix())
	recent := float64(now.Add(-10 * 24 * time.Hour).Unix())

	cases := []struct {
		name string
		item ProfileItem
		want bool
	}{
		{
			"从未引用 + 低置信 + 派生",
			ProfileItem{Source: SourceDerived, Confidence: 30, LastReferencedAt: nil},
			true,
		},
		{
			"很久没引用 + 低置信 + 派生",
			ProfileItem{Source: SourceDerived, Confidence: 30, LastReferencedAt: &oldEnough},
			true,
		},
		{
			"最近引用过",
			ProfileItem{Source: SourceDerived, Confidence: 30, LastReferencedAt: &recent},
			false,
		},
		{
			"置信度够高",
			ProfileItem{Source: SourceDerived, Confidence: 80, LastReferencedAt: nil},
			false,
		},
		{
			"置信度刚好在阈值",
			ProfileItem{Source: SourceDerived, Confidence: ArchiveConfidenceThreshold, LastReferencedAt: nil},
			false,
		},
		{
			"工具写入也算非用户确认",
			ProfileItem{Source: SourceToolWritten, Confidence: 10, LastReferencedAt: nil},
			true,
		},
	}

	for _, c := range cases {
		if got := ShouldArchive(c.item, now); got != c.want {
			t.Errorf("%s：应为 %v，实际 %v", c.name, c.want, got)
		}
	}
}

func TestArchiveCutoff(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	cutoff := ArchiveCutoff(now)

	// 应比 now 早 180 天
	expected := float64(now.Add(-180 * 24 * time.Hour).Unix())
	if cutoff != expected {
		t.Fatalf("应为 %v，实际 %v", expected, cutoff)
	}
}

// ---------- 淘汰排序 ----------

// 分数是**乘积**：从未引用过与置信度为 0 都得到 0，都最优先删除。
func TestEvictionScore(t *testing.T) {
	referenced := 1796916600.0

	// 从未引用 → 0
	if got := EvictionScore(ProfileItem{Confidence: 80, LastReferencedAt: nil}); got != 0 {
		t.Fatalf("从未引用应为 0，实际 %v", got)
	}

	// 置信度 0 → 0
	if got := EvictionScore(ProfileItem{Confidence: 0, LastReferencedAt: &referenced}); got != 0 {
		t.Fatalf("置信度 0 应为 0，实际 %v", got)
	}

	// 正常情况是乘积
	got := EvictionScore(ProfileItem{Confidence: 50, LastReferencedAt: &referenced})
	expected := 50 * referenced
	if got != expected {
		t.Fatalf("应为 %v，实际 %v", expected, got)
	}
}

func TestSortForEviction(t *testing.T) {
	now := time.Now()
	recent := float64(now.Unix())
	older := float64(now.Add(-100 * 24 * time.Hour).Unix())

	items := []ProfileItem{
		{ItemKey: "high", Confidence: 90, Source: SourceDerived, LastReferencedAt: &recent},
		{ItemKey: "never", Confidence: 50, Source: SourceDerived, LastReferencedAt: nil},
		{ItemKey: "old", Confidence: 50, Source: SourceDerived, LastReferencedAt: &older},
		{ItemKey: "confirmed", Confidence: 10, Source: SourceUserConfirmed, LastReferencedAt: nil},
	}

	sorted := SortForEviction(items)

	// 用户确认的排除在外
	for _, item := range sorted {
		if item.Source == SourceUserConfirmed {
			t.Fatal("用户确认的不该参与淘汰")
		}
	}
	if len(sorted) != 3 {
		t.Fatalf("应剩 3 条，实际 %d", len(sorted))
	}
	// 从未引用的排最前（分数 0）
	if sorted[0].ItemKey != "never" {
		t.Fatalf("从未引用的应排最前，实际 %q", sorted[0].ItemKey)
	}
	// 高置信最近的排最后
	if sorted[len(sorted)-1].ItemKey != "high" {
		t.Fatalf("高置信应排最后，实际 %q", sorted[len(sorted)-1].ItemKey)
	}
}

// ---------- 淘汰计划 ----------

func TestPlanEvictionUnderLimit(t *testing.T) {
	items := make([]ProfileItem, 5)
	for i := range items {
		items[i] = ProfileItem{ItemKey: "k", Source: SourceDerived}
	}

	plan := PlanEviction(items, 10)
	if plan.Excess != 0 || len(plan.Victims) != 0 {
		t.Fatalf("未超限不该有淘汰：%+v", plan)
	}
}

func TestPlanEvictionOverLimit(t *testing.T) {
	items := make([]ProfileItem, 10)
	for i := range items {
		items[i] = ProfileItem{
			ItemKey:    string(rune('a' + i)),
			Confidence: i,
			Source:     SourceDerived,
		}
	}

	plan := PlanEviction(items, 7)
	if plan.Excess != 3 {
		t.Fatalf("应超出 3 条，实际 %d", plan.Excess)
	}
	if len(plan.Victims) != 3 {
		t.Fatalf("应淘汰 3 条，实际 %d", len(plan.Victims))
	}
}

// **用户确认的再多也不该触发淘汰**：那是用户自己攒下的东西。
func TestPlanEvictionIgnoresConfirmed(t *testing.T) {
	items := make([]ProfileItem, 250)
	for i := range items {
		items[i] = ProfileItem{
			ItemKey: string(rune('a' + i%26)),
			Source:  SourceUserConfirmed, // 全是用户确认
		}
	}

	plan := PlanEviction(items, 200)
	if plan.Excess != 0 {
		t.Fatalf("用户确认的不该触发淘汰：%+v", plan)
	}
}

// 混合场景：只有非确认条目参与计数。
func TestPlanEvictionMixed(t *testing.T) {
	var items []ProfileItem
	// 100 条用户确认
	for i := 0; i < 100; i++ {
		items = append(items, ProfileItem{Source: SourceUserConfirmed, Confidence: 10})
	}
	// 150 条派生
	for i := 0; i < 150; i++ {
		items = append(items, ProfileItem{Source: SourceDerived, Confidence: i % 100})
	}

	plan := PlanEviction(items, 100)

	// 派生 150 条，上限 100，应淘汰 50
	if plan.Excess != 50 {
		t.Fatalf("应淘汰 50 条，实际 %d", plan.Excess)
	}
}

func TestPlanEvictionDefaultLimit(t *testing.T) {
	items := make([]ProfileItem, 5)
	for i := range items {
		items[i] = ProfileItem{Source: SourceDerived}
	}

	// limit <= 0 用默认上限
	plan := PlanEviction(items, 0)
	if plan.Excess != 0 {
		t.Fatalf("5 条不该超默认上限：%+v", plan)
	}
}

// ---------- 缓存还原 ----------

func TestEntryFromCache(t *testing.T) {
	confirmed := 1796916600.0
	entry := ProfileCacheEntry{
		Slot:        SlotPreference,
		ItemKey:     "theme",
		ItemValue:   "dark",
		Confidence:  80,
		Source:      SourceUserConfirmed,
		Version:     1,
		ConfirmedAt: &confirmed,
		CreatedAt:   1796916600,
	}

	item := EntryFromCache(entry)
	if item.Slot != SlotPreference || item.ItemKey != "theme" {
		t.Fatalf("字段不对：%+v", item)
	}
	if item.Confidence != 80 {
		t.Fatalf("置信度不对：%d", item.Confidence)
	}
	if item.ConfirmedAt == nil || *item.ConfirmedAt != confirmed {
		t.Fatalf("时间不对：%v", item.ConfirmedAt)
	}
}

func TestEntriesFromCache(t *testing.T) {
	entries := []ProfileCacheEntry{
		{Slot: SlotFact, ItemKey: "a"},
		{Slot: SlotFact, ItemKey: "b"},
	}
	items := EntriesFromCache(entries)
	if len(items) != 2 {
		t.Fatalf("应有 2 条：%v", items)
	}

	// 空输入
	if got := EntriesFromCache(nil); len(got) != 0 {
		t.Fatalf("nil 应为空：%v", got)
	}
}

// ---------- 排序 ----------

// 稳定顺序让缓存与数据库的结果顺序相同，前端渲染不会抖动。
func TestSortProfileItems(t *testing.T) {
	items := []ProfileItem{
		{Slot: SlotPreference, ItemKey: "z"},
		{Slot: SlotFact, ItemKey: "a"},
		{Slot: SlotPreference, ItemKey: "a"},
		{Slot: SlotDecision, ItemKey: "m"},
	}

	sorted := SortProfileItems(items)

	// 按 slot 再按 item_key
	expected := []struct{ slot, key string }{
		{SlotDecision, "m"},
		{SlotFact, "a"},
		{SlotPreference, "a"},
		{SlotPreference, "z"},
	}
	for i, want := range expected {
		if sorted[i].Slot != want.slot || sorted[i].ItemKey != want.key {
			t.Errorf("第 %d 项应为 %s/%s，实际 %s/%s",
				i, want.slot, want.key, sorted[i].Slot, sorted[i].ItemKey)
		}
	}

	// 原切片不该被修改
	if items[0].ItemKey != "z" {
		t.Fatal("不该修改原切片")
	}
}
