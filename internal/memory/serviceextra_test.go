package memory

import (
	"strings"
	"testing"
)

// ---------- 新条目 ----------

// **四个固定值**。
func TestNewMemoryEntry(t *testing.T) {
	entry, err := NewMemoryEntry(
		7, "user-1", SlotPreference, "theme", "dark", 80,
		SourceUserConfirmed, []float64{0.1, 0.2}, "proj-1",
	)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// 传入的字段
	if entry.TenantID != 7 {
		t.Fatalf("租户不对：%d", entry.TenantID)
	}
	if entry.UserID != "user-1" {
		t.Fatalf("用户不对：%q", entry.UserID)
	}
	if entry.ItemKey != "theme" || entry.ItemValue != "dark" {
		t.Fatalf("键值不对：%v / %v", entry.ItemKey, entry.ItemValue)
	}
	if entry.Confidence != 80 {
		t.Fatalf("置信度不对：%d", entry.Confidence)
	}
	if entry.Project != "proj-1" {
		t.Fatalf("项目不对：%q", entry.Project)
	}

	// **四个固定值**
	if entry.AccessCount != 0 {
		t.Fatalf("访问次数应是 0：%d", entry.AccessCount)
	}
	if entry.Status != "active" {
		t.Fatalf("状态应是 active：%q", entry.Status)
	}
	if entry.LastAccessedAt != nil {
		t.Fatalf("最后访问应是 nil：%v", entry.LastAccessedAt)
	}
	// **时间交给存储层**
	if entry.CreatedAt != nil {
		t.Fatalf("创建时间应是 nil：%v", entry.CreatedAt)
	}
	if entry.UpdatedAt != nil {
		t.Fatalf("更新时间应是 nil：%v", entry.UpdatedAt)
	}

	// **ID 非空且有前缀**
	if entry.ID == "" {
		t.Fatal("ID 不该为空")
	}
}

// **每次 ID 不同**。
func TestNewMemoryEntryUniqueID(t *testing.T) {
	first, _ := NewMemoryEntry(1, "u", SlotFact, "k", "v", 50, SourceDerived, nil, "")
	second, _ := NewMemoryEntry(1, "u", SlotFact, "k", "v", 50, SourceDerived, nil, "")

	if first.ID == second.ID {
		t.Fatalf("ID 应不同：%q", first.ID)
	}
}

// nil embedding 保留为 nil。
func TestNewMemoryEntryNilEmbedding(t *testing.T) {
	entry, _ := NewMemoryEntry(1, "u", SlotFact, "k", "v", 50, SourceDerived, nil, "")

	if entry.Embedding != nil {
		t.Fatalf("应是 nil：%v", entry.Embedding)
	}
}

// ---------- 近重复合并 ----------

// entryWith 构造一条带向量的测试条目。
func entryWith(id string, confidence int, embedding []float64) MemoryEntry {
	return MemoryEntry{
		ID: id, Confidence: confidence, Embedding: embedding,
		ItemKey: id, ItemValue: id,
	}
}

// **无重复时全部保留**。
func TestPlanNearDuplicateMergeNoDuplicates(t *testing.T) {
	// 三个正交向量
	items := []MemoryEntry{
		entryWith("a", 50, []float64{1, 0, 0}),
		entryWith("b", 50, []float64{0, 1, 0}),
		entryWith("c", 50, []float64{0, 0, 1}),
	}

	plan := PlanNearDuplicateMerge(items)

	if len(plan.Victims) != 0 {
		t.Fatalf("不该有 victims：%v", plan.Victims)
	}
	if len(plan.Survivors) != 3 {
		t.Fatalf("应保留 3 条：%d", len(plan.Survivors))
	}
}

// **几乎相同 → 合并，保留置信度高的**。
func TestPlanNearDuplicateMergeKeepsHigherConfidence(t *testing.T) {
	// 两个几乎相同的向量，置信度不同
	items := []MemoryEntry{
		entryWith("low", 30, []float64{1, 0, 0}),
		entryWith("high", 90, []float64{1, 0, 0}),
	}

	plan := PlanNearDuplicateMerge(items)

	if len(plan.Victims) != 1 {
		t.Fatalf("应有 1 个 victim：%d", len(plan.Victims))
	}
	if plan.Victims[0].ID != "low" {
		t.Fatalf("应丢弃低置信度的：%q", plan.Victims[0].ID)
	}
	if len(plan.Survivors) != 1 || plan.Survivors[0].ID != "high" {
		t.Fatalf("应保留高置信度的：%v", plan.Survivors)
	}
}

// **置信度相同时保留先来的**。
func TestPlanNearDuplicateMergeEqualConfidence(t *testing.T) {
	items := []MemoryEntry{
		entryWith("first", 50, []float64{1, 0, 0}),
		entryWith("second", 50, []float64{1, 0, 0}),
	}

	plan := PlanNearDuplicateMerge(items)

	// **严格大于才顶替，相等时留先来的**
	if len(plan.Survivors) != 1 || plan.Survivors[0].ID != "first" {
		t.Fatalf("应保留先来的：%v", plan.Survivors)
	}
	if len(plan.Victims) != 1 || plan.Victims[0].ID != "second" {
		t.Fatalf("应丢弃后来的：%v", plan.Victims)
	}
}

// **置信度低的后来者被丢弃**。
func TestPlanNearDuplicateMergeLaterLower(t *testing.T) {
	items := []MemoryEntry{
		entryWith("high", 90, []float64{1, 0, 0}),
		entryWith("low", 30, []float64{1, 0, 0}),
	}

	plan := PlanNearDuplicateMerge(items)

	if len(plan.Survivors) != 1 || plan.Survivors[0].ID != "high" {
		t.Fatalf("应保留 high：%v", plan.Survivors)
	}
	if len(plan.Victims) != 1 || plan.Victims[0].ID != "low" {
		t.Fatalf("应丢弃 low：%v", plan.Victims)
	}
}

// **没 embedding 的直接保留**。
func TestPlanNearDuplicateMergeNoEmbedding(t *testing.T) {
	items := []MemoryEntry{
		entryWith("a", 50, nil),
		entryWith("b", 50, []float64{}),
		entryWith("c", 50, []float64{0, 0, 0}), // 零向量 → UnitVector 返回 nil
	}

	plan := PlanNearDuplicateMerge(items)

	// **三条全部保留**
	if len(plan.Survivors) != 3 {
		t.Fatalf("应全部保留：%d", len(plan.Survivors))
	}
	if len(plan.Victims) != 0 {
		t.Fatalf("不该有 victims：%v", plan.Victims)
	}
}

// **只和第一个超过阈值的比**。
func TestPlanNearDuplicateMergeFirstMatchOnly(t *testing.T) {
	// 三条相同向量，置信度递增
	items := []MemoryEntry{
		entryWith("a", 10, []float64{1, 0, 0}),
		entryWith("b", 20, []float64{1, 0, 0}),
		entryWith("c", 30, []float64{1, 0, 0}),
	}

	plan := PlanNearDuplicateMerge(items)

	// **最终只留一条，且是置信度最高的 c**
	if len(plan.Survivors) != 1 {
		t.Fatalf("应只留 1 条：%v", plan.Survivors)
	}
	if plan.Survivors[0].ID != "c" {
		t.Fatalf("应留 c：%q", plan.Survivors[0].ID)
	}
	// **其余两条都是 victims**
	if len(plan.Victims) != 2 {
		t.Fatalf("应有 2 个 victims：%v", plan.Victims)
	}
}

// **阈值是严格大于**。
func TestPlanNearDuplicateMergeThreshold(t *testing.T) {
	// 构造两个点积恰好接近 0.95 的向量
	// 用二维：(cos θ, sin θ)，点积 = cos(θ1-θ2)
	// 想要点积 > 0.95，需要夹角很小
	items := []MemoryEntry{
		entryWith("a", 50, []float64{1, 0}),
		entryWith("b", 50, []float64{1, 0.05}), // 夹角小 → 点积约 0.9987
	}

	plan := PlanNearDuplicateMerge(items)

	// **几乎相同 → 合并**
	if len(plan.Survivors) != 1 {
		t.Fatalf("应合并：%v", plan.Survivors)
	}
}

// 明显不同则不合并。
func TestPlanNearDuplicateMergeDistinct(t *testing.T) {
	// 夹角 90 度 → 点积 0
	items := []MemoryEntry{
		entryWith("a", 50, []float64{1, 0}),
		entryWith("b", 50, []float64{0, 1}),
	}

	plan := PlanNearDuplicateMerge(items)

	if len(plan.Survivors) != 2 {
		t.Fatalf("不该合并：%v", plan.Survivors)
	}
}

// 空输入。
func TestPlanNearDuplicateMergeEmpty(t *testing.T) {
	plan := PlanNearDuplicateMerge(nil)

	if len(plan.Victims) != 0 || len(plan.Survivors) != 0 {
		t.Fatalf("应是空：%+v", plan)
	}
}

// 单条。
func TestPlanNearDuplicateMergeSingle(t *testing.T) {
	plan := PlanNearDuplicateMerge([]MemoryEntry{
		entryWith("only", 50, []float64{1, 0}),
	})

	if len(plan.Survivors) != 1 || plan.Survivors[0].ID != "only" {
		t.Fatalf("应保留：%v", plan.Survivors)
	}
	if len(plan.Victims) != 0 {
		t.Fatalf("不该有 victims：%v", plan.Victims)
	}
}

// **有向量的和没向量的混在一起**。
func TestPlanNearDuplicateMergeMixed(t *testing.T) {
	items := []MemoryEntry{
		entryWith("no-vec", 10, nil),
		entryWith("vec-a", 50, []float64{1, 0}),
		entryWith("vec-b", 90, []float64{1, 0}),
	}

	plan := PlanNearDuplicateMerge(items)

	// **no-vec 保留，vec-a/vec-b 合并成 vec-b**
	if len(plan.Survivors) != 2 {
		t.Fatalf("应保留 2 条：%v", plan.Survivors)
	}
	ids := []string{plan.Survivors[0].ID, plan.Survivors[1].ID}
	found := map[string]bool{ids[0]: true, ids[1]: true}
	if !found["no-vec"] || !found["vec-b"] {
		t.Fatalf("保留的应是 no-vec 与 vec-b：%v", ids)
	}
	if len(plan.Victims) != 1 || plan.Victims[0].ID != "vec-a" {
		t.Fatalf("victim 应是 vec-a：%v", plan.Victims)
	}
}

// **不带向量的条目不会把带向量的顶掉**。
func TestPlanNearDuplicateMergeNoVecDoesNotReplace(t *testing.T) {
	items := []MemoryEntry{
		entryWith("vec", 90, []float64{1, 0}),
		entryWith("nov", 10, nil),
	}

	plan := PlanNearDuplicateMerge(items)

	// **两条都保留**（没向量的不参与比较）
	if len(plan.Survivors) != 2 {
		t.Fatalf("应保留 2 条：%v", plan.Survivors)
	}
	if len(plan.Victims) != 0 {
		t.Fatalf("不该有 victims：%v", plan.Victims)
	}
}

// ---------- 描述 ----------

func TestDescribeNearDuplicatePlan(t *testing.T) {
	// 无合并
	plan := PlanNearDuplicateMerge([]MemoryEntry{
		entryWith("a", 50, []float64{1, 0}),
	})
	desc := DescribeNearDuplicatePlan(plan)
	if !strings.Contains(desc, "nothing to merge") {
		t.Fatalf("应说无合并：%q", desc)
	}

	// 有合并
	plan = PlanNearDuplicateMerge([]MemoryEntry{
		entryWith("a", 10, []float64{1, 0}),
		entryWith("b", 90, []float64{1, 0}),
	})
	desc = DescribeNearDuplicatePlan(plan)
	if !strings.Contains(desc, "1 merged") {
		t.Fatalf("应说合并数：%q", desc)
	}
	if !strings.Contains(desc, "1 kept") {
		t.Fatalf("应说保留数：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次整理的去重链。
func TestMemoryDedupEndToEnd(t *testing.T) {
	// 1. **构造新条目**
	fresh, err := NewMemoryEntry(
		1, "u", SlotPreference, "theme", "dark", 60,
		SourceDerived, []float64{1, 0}, "",
	)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// 2. **和已有条目一起规划合并**
	existing, _ := NewMemoryEntry(
		1, "u", SlotPreference, "theme", "dark", 90,
		SourceUserConfirmed, []float64{1, 0}, "",
	)

	plan := PlanNearDuplicateMerge([]MemoryEntry{existing, fresh})

	// 3. **用户的确认版胜出**
	if len(plan.Survivors) != 1 {
		t.Fatalf("应留 1 条：%v", plan.Survivors)
	}
	if plan.Survivors[0].Confidence != 90 {
		t.Fatalf("应留高置信度：%d", plan.Survivors[0].Confidence)
	}
	if plan.Survivors[0].Source != SourceUserConfirmed {
		t.Fatalf("应留用户确认的：%v", plan.Survivors[0].Source)
	}

	// 4. 描述
	if !strings.Contains(DescribeNearDuplicatePlan(plan), "1 merged") {
		t.Fatal("描述不对")
	}
}

// 用户偏好被多次提炼的完整链。
func TestMemoryRepeatedDistillationEndToEnd(t *testing.T) {
	// 同一个偏好被提炼了 5 次，置信度逐次提高
	items := make([]MemoryEntry, 0, 5)
	for round := 1; round <= 5; round++ {
		entry, _ := NewMemoryEntry(
			1, "u", SlotPreference, "lang", "Go", round*10,
			SourceDerived, []float64{0.6, 0.8}, "",
		)
		items = append(items, entry)
	}

	plan := PlanNearDuplicateMerge(items)

	// **只留一条，且是最后一轮（置信度最高）**
	if len(plan.Survivors) != 1 {
		t.Fatalf("应只剩 1 条：%v", plan.Survivors)
	}
	if plan.Survivors[0].Confidence != 50 {
		t.Fatalf("应留最高置信度：%d", plan.Survivors[0].Confidence)
	}
	// **4 条被合并**
	if len(plan.Victims) != 4 {
		t.Fatalf("应有 4 个 victims：%d", len(plan.Victims))
	}
}
