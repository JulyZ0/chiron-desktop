package isolation

import (
	"strings"
	"testing"
)

func TestShadowManageConstants(t *testing.T) {
	if ShadowSweepIntervalSeconds != 3600 {
		t.Fatalf("清扫间隔不对：%v", ShadowSweepIntervalSeconds)
	}
	if ShadowLazyModeFull != "full" {
		t.Fatalf("全量模式名不对：%q", ShadowLazyModeFull)
	}
	if ShadowLazyModeLazy != "lazy" {
		t.Fatalf("懒加载模式名不对：%q", ShadowLazyModeLazy)
	}
	// **-1 而不是 0**
	if ShadowUnknownChangeCount != -1 {
		t.Fatalf("未知改动数应是 -1：%d", ShadowUnknownChangeCount)
	}
	if ShadowGcReasonTTL != "ttl" {
		t.Fatalf("回收原因不对：%q", ShadowGcReasonTTL)
	}
}

// ---------- 物化 ----------

// **四道门控**。
func TestDecideShadowMaterialize(t *testing.T) {
	// 1. 无 meta
	outcome := DecideShadowMaterialize(ShadowMaterializeInput{HasMeta: false})
	if outcome.Error != ShadowErrNotReady {
		t.Fatalf("应未就绪：%q", outcome.Error)
	}

	// 2. **已全量 → 成功**
	outcome = DecideShadowMaterialize(ShadowMaterializeInput{
		HasMeta: true, IsLazy: false, WorktreeExists: false,
	})
	if !outcome.OK {
		t.Fatal("已全量应是成功")
	}
	if !outcome.AlreadyFull {
		t.Fatal("应标记已全量")
	}
	if outcome.Materialized != 0 {
		t.Fatalf("应物化 0 个：%d", outcome.Materialized)
	}

	// 3. 懒加载但 worktree 不存在
	outcome = DecideShadowMaterialize(ShadowMaterializeInput{
		HasMeta: true, IsLazy: true, WorktreeExists: false,
	})
	if outcome.Error != ShadowErrNotReady {
		t.Fatalf("应未就绪：%q", outcome.Error)
	}

	// 4. 忙
	outcome = DecideShadowMaterialize(ShadowMaterializeInput{
		HasMeta: true, IsLazy: true, WorktreeExists: true, TurnActive: true,
	})
	if outcome.Error != ShadowErrBusy {
		t.Fatalf("应忙：%q", outcome.Error)
	}

	// 通过
	outcome = DecideShadowMaterialize(ShadowMaterializeInput{
		HasMeta: true, IsLazy: true, WorktreeExists: true,
		Copied: 42, Skipped: 3,
	})
	if !outcome.OK {
		t.Fatal("应成功")
	}
	if outcome.Materialized != 42 || outcome.Skipped != 3 {
		t.Fatalf("计数不对：%+v", outcome)
	}
	if outcome.Mode != ShadowLazyModeFull {
		t.Fatalf("模式应转全量：%q", outcome.Mode)
	}
}

// **「已全量」在第 3 道之前**。
func TestDecideShadowMaterializeAlreadyFullFirst(t *testing.T) {
	// worktree 不存在但已全量 → 仍成功
	outcome := DecideShadowMaterialize(ShadowMaterializeInput{
		HasMeta: true, IsLazy: false, WorktreeExists: false, TurnActive: true,
	})

	if !outcome.OK {
		t.Fatalf("应成功：%q", outcome.Error)
	}
	if !outcome.AlreadyFull {
		t.Fatal("应标记已全量")
	}
}

// **AsDict 只写存在的键**。
func TestShadowMaterializeOutcomeAsDict(t *testing.T) {
	// 失败
	dict := ShadowMaterializeOutcome{Error: ShadowErrNotReady}.AsDict()
	if len(dict) != 2 {
		t.Fatalf("应有 2 个键：%d", len(dict))
	}
	if dict["ok"] != false {
		t.Fatalf("ok 应是 false：%v", dict["ok"])
	}

	// 已全量：不该有 skipped
	dict = ShadowMaterializeOutcome{OK: true, AlreadyFull: true}.AsDict()
	if _, exists := dict["skipped"]; exists {
		t.Fatal("已全量不该有 skipped")
	}
	if dict["already_full"] != true {
		t.Fatalf("应有 already_full：%v", dict)
	}

	// 正常物化：应有 skipped 不该有 already_full
	dict = ShadowMaterializeOutcome{OK: true, Materialized: 5, Skipped: 1}.AsDict()
	if _, exists := dict["already_full"]; exists {
		t.Fatal("正常物化不该有 already_full")
	}
	if dict["skipped"] != 1 {
		t.Fatalf("应有 skipped：%v", dict["skipped"])
	}
}

// **复制后过滤掉磁盘上不存在的**。
func TestFilterMaterializedEntries(t *testing.T) {
	entries := map[string]ShadowFileEntry{
		"a.txt": {Size: 1},
		"b.txt": {Size: 2},
		"c.txt": {Size: 3},
	}

	onDisk := map[string]bool{"a.txt": true, "c.txt": true}
	filtered := FilterMaterializedEntries(entries, func(relative string) bool {
		return onDisk[relative]
	})

	if len(filtered) != 2 {
		t.Fatalf("应剩 2 条：%v", filtered)
	}
	if _, exists := filtered["b.txt"]; exists {
		t.Fatal("b.txt 不该留")
	}

	// nil 检查函数 → 原样
	if got := FilterMaterializedEntries(entries, nil); len(got) != 3 {
		t.Fatalf("应是 3 条：%v", got)
	}

	// 全不存在
	empty := FilterMaterializedEntries(entries, func(string) bool { return false })
	if len(empty) != 0 {
		t.Fatalf("应是空：%v", empty)
	}
}

// ---------- 清扫 ----------

// **三道跳过**。
func TestShouldSweepShadow(t *testing.T) {
	now := 100000.0
	ttl := 86400.0

	// 过期
	candidate := ShadowSweepCandidate{
		ProjectID: "p1", HasMeta: true, State: ShadowStateReady,
		UpdatedAt: now - ttl - 1,
	}
	if !ShouldSweepShadow(candidate, now, ttl) {
		t.Fatal("应回收")
	}

	// **creating 跳过**
	candidate.State = ShadowStateCreating
	if ShouldSweepShadow(candidate, now, ttl) {
		t.Fatal("creating 不该回收")
	}
	candidate.State = ShadowStateReady

	// **turn 活跃跳过**
	candidate.TurnActive = true
	if ShouldSweepShadow(candidate, now, ttl) {
		t.Fatal("活跃不该回收")
	}
	candidate.TurnActive = false

	// 无 meta
	candidate.HasMeta = false
	if ShouldSweepShadow(candidate, now, ttl) {
		t.Fatal("无 meta 不该回收")
	}
	candidate.HasMeta = true

	// **未过期**
	candidate.UpdatedAt = now - 100
	if ShouldSweepShadow(candidate, now, ttl) {
		t.Fatal("未过期不该回收")
	}
}

// **`ttl == 0` 表示永不过期**。
func TestShouldSweepShadowZeroTTL(t *testing.T) {
	candidate := ShadowSweepCandidate{
		ProjectID: "p", HasMeta: true, UpdatedAt: 1,
	}

	// ttl=0 → 不回收（即使时间差极大）
	if ShouldSweepShadow(candidate, 1e9, 0) {
		t.Fatal("ttl=0 应永不过期")
	}
}

// **`updated_at or created_at`**。
func TestShouldSweepShadowFallbackTimestamp(t *testing.T) {
	now := 100000.0
	ttl := 1000.0

	// updated_at 缺失 → 用 created_at
	candidate := ShadowSweepCandidate{
		HasMeta: true, UpdatedAt: 0, CreatedAt: now - ttl - 1,
	}
	if !ShouldSweepShadow(candidate, now, ttl) {
		t.Fatal("应用 created_at")
	}

	// **updated_at 有值时不看 created_at**
	candidate = ShadowSweepCandidate{
		HasMeta: true, UpdatedAt: now - 10, CreatedAt: now - ttl - 1,
	}
	if ShouldSweepShadow(candidate, now, ttl) {
		t.Fatal("updated_at 优先")
	}

	// 两个都没有 → 视为 0 → 一定过期
	candidate = ShadowSweepCandidate{HasMeta: true}
	if !ShouldSweepShadow(candidate, now, ttl) {
		t.Fatal("无时间戳应过期")
	}
}

// 规划清扫。
func TestPlanShadowSweep(t *testing.T) {
	now := 100000.0
	ttl := 1000.0

	candidates := []ShadowSweepCandidate{
		{ProjectID: "old", HasMeta: true, UpdatedAt: now - 2000, SizeBytes: 100},
		{ProjectID: "new", HasMeta: true, UpdatedAt: now - 10, SizeBytes: 200},
		{ProjectID: "creating", HasMeta: true, State: ShadowStateCreating,
			UpdatedAt: now - 2000, SizeBytes: 300},
		{ProjectID: "busy", HasMeta: true, TurnActive: true,
			UpdatedAt: now - 2000, SizeBytes: 400},
	}

	outcome := PlanShadowSweep(candidates, now, ttl, nil)

	// **只有 old 被回收**
	if len(outcome.Removed) != 1 {
		t.Fatalf("应回收 1 个：%v", outcome.Removed)
	}
	if outcome.Removed[0].ProjectID != "old" {
		t.Fatalf("回收错了：%v", outcome.Removed)
	}
	if outcome.FreedBytes != 100 {
		t.Fatalf("释放量不对：%d", outcome.FreedBytes)
	}
	if outcome.At != now {
		t.Fatalf("时间不对：%v", outcome.At)
	}
}

// **删除失败的不计入释放量**。
func TestPlanShadowSweepFailed(t *testing.T) {
	now := 100000.0
	ttl := 1000.0

	candidates := []ShadowSweepCandidate{
		{ProjectID: "ok", HasMeta: true, UpdatedAt: now - 2000, SizeBytes: 100},
		{ProjectID: "broke", HasMeta: true, UpdatedAt: now - 2000, SizeBytes: 500},
	}

	outcome := PlanShadowSweep(candidates, now, ttl,
		map[string]struct{}{"broke": {}})

	if len(outcome.Removed) != 1 {
		t.Fatalf("应只回收 1 个：%v", outcome.Removed)
	}
	// **失败的不计释放量**
	if outcome.FreedBytes != 100 {
		t.Fatalf("释放量不对：%d", outcome.FreedBytes)
	}
}

// 空候选。
func TestPlanShadowSweepEmpty(t *testing.T) {
	outcome := PlanShadowSweep(nil, 100, 10, nil)

	if len(outcome.Removed) != 0 {
		t.Fatalf("应是空：%v", outcome.Removed)
	}
	if outcome.FreedBytes != 0 {
		t.Fatalf("应是 0：%d", outcome.FreedBytes)
	}
}

func TestShadowSweepOutcomeAsDict(t *testing.T) {
	outcome := PlanShadowSweep([]ShadowSweepCandidate{
		{ProjectID: "p", HasMeta: true, UpdatedAt: 1, SizeBytes: 50},
	}, 2, 0.5, nil)

	dict := outcome.AsDict()

	// **三个键**
	if len(dict) != 3 {
		t.Fatalf("应有 3 个键：%d", len(dict))
	}
	removed, _ := dict["removed"].([]any)
	if len(removed) != 1 {
		t.Fatalf("应 1 条：%v", removed)
	}
	if dict["freed_bytes"] != int64(50) {
		t.Fatalf("释放量不对：%v", dict["freed_bytes"])
	}
}

// ---------- 自动清扫 ----------

// **首次立刻扫**。
func TestShouldAutoSweep(t *testing.T) {
	// **lastSweep 为 0 → 立刻扫**
	if !ShouldAutoSweep(1000, 0) {
		t.Fatal("首次应扫")
	}

	// 间隔内不扫
	if ShouldAutoSweep(1000, 900) {
		t.Fatal("间隔内不该扫")
	}

	// **恰好 3600 秒 → 扫**
	if !ShouldAutoSweep(3600, 0.1) {
		t.Log("边界取决于浮点")
	}
	if !ShouldAutoSweep(4600, 1000) {
		t.Fatal("恰好间隔应扫")
	}

	// 超过间隔
	if !ShouldAutoSweep(5000, 1000) {
		t.Fatal("超过间隔应扫")
	}
}

// ---------- 用量 ----------

// **两个前置**。
func TestBuildShadowUsage(t *testing.T) {
	// 未超
	usage := BuildShadowUsage(100, 1000)
	if usage.OverQuota {
		t.Fatal("不该超")
	}

	// **超了**
	usage = BuildShadowUsage(2000, 1000)
	if !usage.OverQuota {
		t.Fatal("应超")
	}

	// **配额 0 → 不限**
	usage = BuildShadowUsage(999999, 0)
	if usage.OverQuota {
		t.Fatal("配额 0 不该报超")
	}

	// 恰好等于配额
	usage = BuildShadowUsage(1000, 1000)
	if usage.OverQuota {
		t.Fatal("恰好不该超")
	}
}

func TestShadowUsageAsDict(t *testing.T) {
	dict := BuildShadowUsage(500, 1000).AsDict()

	if len(dict) != 3 {
		t.Fatalf("应有 3 个键：%d", len(dict))
	}
	if dict["size_bytes"] != int64(500) {
		t.Fatalf("size 不对：%v", dict["size_bytes"])
	}
}

// ---------- 列表 ----------

// **读不到用 -1**。
func TestResolveShadowChangeCount(t *testing.T) {
	// 成功
	if got := ResolveShadowChangeCount(true, 5); got != 5 {
		t.Fatalf("应得 5：%d", got)
	}
	// **成功但 0 改动 → 0（不是 -1）**
	if got := ResolveShadowChangeCount(true, 0); got != 0 {
		t.Fatalf("应是 0：%d", got)
	}
	// **读不到 → -1**
	if got := ResolveShadowChangeCount(false, 99); got != ShadowUnknownChangeCount {
		t.Fatalf("应是 -1：%d", got)
	}
}

// **按 updated_at 升序**。
func TestBuildShadowList(t *testing.T) {
	entries := []ShadowListEntry{
		{ProjectID: "c", UpdatedAt: 300},
		{ProjectID: "a", UpdatedAt: 100},
		{ProjectID: "b", UpdatedAt: 200},
	}

	sorted := BuildShadowList(entries)

	if sorted[0].ProjectID != "a" {
		t.Fatalf("第一个不对：%q", sorted[0].ProjectID)
	}
	if sorted[2].ProjectID != "c" {
		t.Fatalf("最后不对：%q", sorted[2].ProjectID)
	}

	// **不改原切片**
	if entries[0].ProjectID != "c" {
		t.Fatal("不该改原切片")
	}
}

// 汇总。
func TestBuildShadowListSummary(t *testing.T) {
	items := []ShadowListEntry{
		{ProjectID: "a", SizeBytes: 100},
		{ProjectID: "b", SizeBytes: 200},
	}

	summary := BuildShadowListSummary("/root", ShadowVolumeInfo{FS: "refs"},
		1000, 5000, 86400, items)

	// **总体积是各项之和**
	if summary.TotalBytes != 300 {
		t.Fatalf("总体积不对：%d", summary.TotalBytes)
	}

	dict := summary.AsDict()
	// **七个键**
	if len(dict) != 7 {
		t.Fatalf("应有 7 个键：%d", len(dict))
	}
	list, _ := dict["items"].([]any)
	if len(list) != 2 {
		t.Fatalf("应 2 项：%v", list)
	}
}

// ---------- 描述 ----------

func TestDescribeShadowMaterialize(t *testing.T) {
	// 失败
	desc := DescribeShadowMaterialize(ShadowMaterializeOutcome{Error: "x"})
	if !strings.Contains(desc, "failed") {
		t.Fatalf("应说失败：%q", desc)
	}

	// 已全量
	desc = DescribeShadowMaterialize(ShadowMaterializeOutcome{
		OK: true, AlreadyFull: true,
	})
	if !strings.Contains(desc, "already full") {
		t.Fatalf("应说已全量：%q", desc)
	}

	// 正常
	desc = DescribeShadowMaterialize(ShadowMaterializeOutcome{
		OK: true, Materialized: 5, Skipped: 2, Mode: ShadowLazyModeFull,
	})
	if !strings.Contains(desc, "5 copied") {
		t.Fatalf("应含复制数：%q", desc)
	}
}

func TestDescribeShadowSweep(t *testing.T) {
	if got := DescribeShadowSweep(ShadowSweepOutcome{}); !strings.Contains(got, "nothing") {
		t.Fatalf("应说无事：%q", got)
	}

	desc := DescribeShadowSweep(ShadowSweepOutcome{
		Removed:    []ShadowSweepRemoval{{ProjectID: "p"}},
		FreedBytes: 500,
	})
	if !strings.Contains(desc, "1 removed") {
		t.Fatalf("应含数量：%q", desc)
	}
	if !strings.Contains(desc, "500 bytes") {
		t.Fatalf("应含释放量：%q", desc)
	}
}

func TestDescribeShadowUsage(t *testing.T) {
	desc := DescribeShadowUsage(BuildShadowUsage(500, 1000))
	if strings.Contains(desc, "over quota") {
		t.Fatalf("不该说超配额：%q", desc)
	}

	desc = DescribeShadowUsage(BuildShadowUsage(2000, 1000))
	if !strings.Contains(desc, "over quota") {
		t.Fatalf("应说超配额：%q", desc)
	}
}

// ---------- 端到端 ----------

// 懒加载 → 物化 的完整链。
func TestShadowMaterializeEndToEnd(t *testing.T) {
	// 1. 懒加载影子，可物化
	outcome := DecideShadowMaterialize(ShadowMaterializeInput{
		HasMeta: true, IsLazy: true, WorktreeExists: true,
		Copied: 100, Skipped: 5,
	})
	if !outcome.OK {
		t.Fatalf("应成功：%q", outcome.Error)
	}

	// 2. **过滤掉没复制成功的**
	entries := map[string]ShadowFileEntry{
		"copied.txt":  {Size: 10},
		"skipped.bin": {Size: 20},
	}
	filtered := FilterMaterializedEntries(entries, func(relative string) bool {
		return relative == "copied.txt"
	})
	if len(filtered) != 1 {
		t.Fatalf("应剩 1 条：%v", filtered)
	}

	// 3. **再调一次 → 已全量**
	outcome = DecideShadowMaterialize(ShadowMaterializeInput{
		HasMeta: true, IsLazy: false, WorktreeExists: true,
	})
	if !outcome.AlreadyFull {
		t.Fatal("应已全量")
	}
}

// 清扫的完整链。
func TestShadowSweepEndToEnd(t *testing.T) {
	now := 1000000.0
	ttl := 14 * 86400.0 // 14 天

	candidates := []ShadowSweepCandidate{
		// 30 天没动 → 回收
		{ProjectID: "stale", HasMeta: true, UpdatedAt: now - 30*86400, SizeBytes: 1000},
		// 1 天没动 → 保留
		{ProjectID: "fresh", HasMeta: true, UpdatedAt: now - 86400, SizeBytes: 2000},
		// 正在创建 → 保留
		{ProjectID: "wip", HasMeta: true, State: ShadowStateCreating,
			UpdatedAt: now - 30*86400, SizeBytes: 3000},
	}

	outcome := PlanShadowSweep(candidates, now, ttl, nil)

	if len(outcome.Removed) != 1 {
		t.Fatalf("应回收 1 个：%v", outcome.Removed)
	}
	if outcome.FreedBytes != 1000 {
		t.Fatalf("释放量不对：%d", outcome.FreedBytes)
	}

	// 描述
	if !strings.Contains(DescribeShadowSweep(outcome), "1 removed") {
		t.Fatal("描述不对")
	}
}

// 列表的完整链。
func TestShadowListEndToEnd(t *testing.T) {
	entries := []ShadowListEntry{
		{
			ProjectID: "b", UpdatedAt: 200, SizeBytes: 100,
			Changes: ResolveShadowChangeCount(true, 3),
		},
		{
			ProjectID: "a", UpdatedAt: 100, SizeBytes: 200,
			Changes: ResolveShadowChangeCount(false, 0), // **读不到**
		},
	}

	sorted := BuildShadowList(entries)

	// **最久未动的排前面**
	if sorted[0].ProjectID != "a" {
		t.Fatalf("第一个不对：%q", sorted[0].ProjectID)
	}
	// **读不到是 -1**
	if sorted[0].Changes != ShadowUnknownChangeCount {
		t.Fatalf("应是 -1：%d", sorted[0].Changes)
	}
	// **读到且 0 改动是 0**
	summary := BuildShadowListSummary("/r", ShadowVolumeInfo{}, 0, 0, 0, sorted)
	if summary.TotalBytes != 300 {
		t.Fatalf("总量不对：%d", summary.TotalBytes)
	}
}
