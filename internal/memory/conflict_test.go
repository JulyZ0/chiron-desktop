package memory

import (
	"errors"
	"strings"
	"testing"
)

func TestConflictConstants(t *testing.T) {
	// 与 conflict_manager.py:24-25 一致
	if PendingConfirmationTTL != 604800 {
		t.Fatalf("TTL 应为 7 天，实际 %d", PendingConfirmationTTL)
	}
	if AutoWriteThreshold != 2 {
		t.Fatalf("自动写入阈值应为 2，实际 %d", AutoWriteThreshold)
	}

	// 三个事件
	if EventDetected != "detected" || EventResolved != "resolved" || EventDismissed != "dismissed" {
		t.Fatal("事件名不对")
	}
	if ConflictResourceType != "memory_conflict" {
		t.Fatalf("资源类型不对：%q", ConflictResourceType)
	}
}

// ---------- 键构造 ----------

func TestConflictKeys(t *testing.T) {
	if got := PendingKey("cfl_x"); got != "memory:conflict:pending:cfl_x" {
		t.Fatalf("pending 键不对：%q", got)
	}

	if got := PendingListKey(1, "u1"); got != "memory:conflict:pending_list:1:u1" {
		t.Fatalf("pending_list 键不对：%q", got)
	}

	got := DerivedCountKey(1, "u1", SlotPreference, "theme")
	want := "memory:conflict:derived_count:1:u1:preference:theme"
	if got != want {
		t.Fatalf("derived_count 键不对：%q", got)
	}
}

// 计数键要带 slot 与 item_key：不同字段之间不能累加。
func TestDerivedCountKeyIsScoped(t *testing.T) {
	first := DerivedCountKey(1, "u1", SlotPreference, "theme")
	second := DerivedCountKey(1, "u1", SlotFact, "theme")
	third := DerivedCountKey(1, "u1", SlotPreference, "language")

	if first == second {
		t.Fatal("不同槽位该有不同键")
	}
	if first == third {
		t.Fatal("不同 item_key 该有不同键")
	}
}

// ---------- 冲突判定 ----------

func TestDetectConflictNoExisting(t *testing.T) {
	decision := DetectConflict(DetectConflictInput{
		ExistingItem:   nil,
		RedisAvailable: true,
	})

	if decision.Detected || decision.AutoWritten {
		t.Fatalf("首次写入不该有冲突：%+v", decision)
	}
	if !strings.Contains(decision.Reason, "首次") {
		t.Fatalf("原因应说明：%q", decision.Reason)
	}
}

// Redis 不可用时放行：没有存储就没法记录冲突，拦下等于让写入永久失败。
func TestDetectConflictRedisUnavailable(t *testing.T) {
	decision := DetectConflict(DetectConflictInput{
		ExistingItem: &ProfileItem{
			Source:    SourceUserConfirmed,
			ItemValue: "old",
		},
		NewSource:      SourceDerived,
		RedisAvailable: false,
	})

	if decision.Detected {
		t.Fatal("Redis 不可用时不该拦")
	}
	if !strings.Contains(decision.Reason, "Redis") {
		t.Fatalf("原因应说明：%q", decision.Reason)
	}
}

// 已有值不是用户确认的 → 可直接覆盖。
func TestDetectConflictExistingNotConfirmed(t *testing.T) {
	decision := DetectConflict(DetectConflictInput{
		ExistingItem: &ProfileItem{
			Source:    SourceDerived,
			ItemValue: "old",
		},
		NewSource:      SourceDerived,
		RedisAvailable: true,
	})

	if decision.Detected {
		t.Fatal("已有值不是用户确认时不该拦")
	}
}

// 用户主动修改不是冲突。
func TestDetectConflictUserOverride(t *testing.T) {
	decision := DetectConflict(DetectConflictInput{
		ExistingItem: &ProfileItem{
			Source:    SourceUserConfirmed,
			ItemValue: "old",
		},
		NewSource:      SourceUserConfirmed,
		RedisAvailable: true,
	})

	if decision.Detected {
		t.Fatal("用户自己改不该拦")
	}
	if !strings.Contains(decision.Reason, "主动修改") {
		t.Fatalf("原因应说明：%q", decision.Reason)
	}
}

// **核心场景**：用户确认的值 vs 派生值 → 冲突。
func TestDetectConflictDetected(t *testing.T) {
	counter := NewMemoryCounter()
	decision := DetectConflict(DetectConflictInput{
		TenantID:  1,
		UserID:    "u1",
		Slot:      SlotPreference,
		ItemKey:   "theme",
		NewValue:  "light",
		NewSource: SourceDerived,
		ExistingItem: &ProfileItem{
			Source:    SourceUserConfirmed,
			ItemValue: "dark",
		},
		RedisAvailable: true,
		Counter:        counter,
	})

	if !decision.Detected {
		t.Fatalf("应发现冲突：%+v", decision)
	}
	if decision.Conflict == nil {
		t.Fatal("应构造冲突记录")
	}
	// 冲突记录要带新旧值
	if decision.Conflict.OldValue != "dark" || decision.Conflict.NewValue != "light" {
		t.Fatalf("新旧值不对：%v → %v",
			decision.Conflict.OldValue, decision.Conflict.NewValue)
	}
	// 要有 ID
	if !strings.HasPrefix(decision.Conflict.ConflictID, ConflictIDPrefix) {
		t.Fatalf("应生成冲突 ID：%q", decision.Conflict.ConflictID)
	}
}

// **阈值这条路**：同一派生值重复出现 2 次就自动放行。
func TestDetectConflictAutoWrite(t *testing.T) {
	counter := NewMemoryCounter()
	input := DetectConflictInput{
		TenantID:  1,
		UserID:    "u1",
		Slot:      SlotPreference,
		ItemKey:   "theme",
		NewValue:  "light",
		NewSource: SourceDerived,
		ExistingItem: &ProfileItem{
			Source:    SourceUserConfirmed,
			ItemValue: "dark",
		},
		RedisAvailable: true,
		Counter:        counter,
	}

	// 第一次：计数 1，不到阈值 → 冲突
	first := DetectConflict(input)
	if !first.Detected {
		t.Fatalf("第一次应报冲突：%+v", first)
	}

	// 第二次：计数 2，达到阈值 → 自动放行
	second := DetectConflict(input)
	if second.Detected {
		t.Fatalf("第二次不该报冲突：%+v", second)
	}
	if !second.AutoWritten {
		t.Fatalf("应标记为自动写入：%+v", second)
	}
	if !strings.Contains(second.Reason, "2") {
		t.Fatalf("原因应含次数：%q", second.Reason)
	}

	// 第三次：仍然放行
	third := DetectConflict(input)
	if !third.AutoWritten {
		t.Fatalf("第三次仍应自动放行：%+v", third)
	}
}

// 不同 item_key 的计数互不影响。
func TestDetectConflictCounterIsScoped(t *testing.T) {
	counter := NewMemoryCounter()

	input := DetectConflictInput{
		TenantID:       1,
		UserID:         "u1",
		Slot:           SlotPreference,
		NewSource:      SourceDerived,
		ExistingItem:   &ProfileItem{Source: SourceUserConfirmed, ItemValue: "old"},
		RedisAvailable: true,
		Counter:        counter,
	}

	// theme 计两次 → 放行
	input.ItemKey = "theme"
	_ = DetectConflict(input)
	autoTheme := DetectConflict(input)
	if !autoTheme.AutoWritten {
		t.Fatal("theme 应自动放行")
	}

	// 换一个 key，计数从 1 开始
	input.ItemKey = "language"
	other := DetectConflict(input)
	if other.AutoWritten {
		t.Fatal("不同 key 的计数应独立")
	}
	if !other.Detected {
		t.Fatal("新 key 的第一次应报冲突")
	}
}

// 计数失败按「未达阈值」处理：宁可让用户确认一次，
// 也不要因为 Redis 抖动就静默覆盖用户的明确选择。
func TestDetectConflictCounterError(t *testing.T) {
	decision := DetectConflict(DetectConflictInput{
		TenantID:       1,
		UserID:         "u1",
		Slot:           SlotPreference,
		ItemKey:        "theme",
		NewSource:      SourceDerived,
		ExistingItem:   &ProfileItem{Source: SourceUserConfirmed, ItemValue: "old"},
		RedisAvailable: true,
		Counter:        failingCounter{},
	})

	if !decision.Detected {
		t.Fatalf("计数失败时应报冲突：%+v", decision)
	}
	if decision.AutoWritten {
		t.Fatal("计数失败时不该自动放行")
	}
}

type failingCounter struct{}

func (failingCounter) Increment(int64, string, string, string) (int, error) {
	return 0, errors.New("redis down")
}

// 没有计数器时按冲突处理（不能自动放行）。
func TestDetectConflictNoCounter(t *testing.T) {
	decision := DetectConflict(DetectConflictInput{
		TenantID:       1,
		UserID:         "u1",
		Slot:           SlotPreference,
		ItemKey:        "theme",
		NewSource:      SourceDerived,
		ExistingItem:   &ProfileItem{Source: SourceUserConfirmed, ItemValue: "old"},
		RedisAvailable: true,
		Counter:        nil,
	})

	if !decision.Detected {
		t.Fatal("没有计数器时应报冲突")
	}
}

// 非「用户确认 vs 派生」的组合都放行。
func TestDetectConflictOtherCombinations(t *testing.T) {
	cases := []struct {
		name      string
		existing  string
		newSource string
	}{
		{"派生的已有值 vs 派生的新值", SourceDerived, SourceDerived},
		{"工具写入的已有值 vs 派生的新值", SourceToolWritten, SourceDerived},
		{"派生的已有值 vs 用户确认的新值", SourceDerived, SourceUserConfirmed},
	}

	for _, c := range cases {
		decision := DetectConflict(DetectConflictInput{
			TenantID:       1,
			UserID:         "u1",
			Slot:           SlotPreference,
			ItemKey:        "theme",
			NewSource:      c.newSource,
			ExistingItem:   &ProfileItem{Source: c.existing, ItemValue: "old"},
			RedisAvailable: true,
			Counter:        NewMemoryCounter(),
		})
		if decision.Detected {
			t.Errorf("%s 不该报冲突", c.name)
		}
	}
}

// ---------- 审计记录 ----------

// **owner 与 actor 分开记**：管理员代操作时两者不同。
func TestBuildAuditRecord(t *testing.T) {
	conflict := MemoryConflict{
		ConflictID: "cfl_x",
		Slot:       SlotPreference,
		ItemKey:    "theme",
		OldValue:   "dark",
		NewValue:   "light",
		Source:     SourceDerived,
		TenantID:   1,
		UserID:     "owner",
		Project:    "proj",
	}

	// 本人操作：actor 为 nil
	record := BuildAuditRecord(conflict, nil, nil)
	if record.TenantID != 1 || record.UserID != "owner" {
		t.Fatalf("本人操作时应等于 owner：%+v", record)
	}
	if record.ActorUserID != "owner" || record.OwnerUserID != "owner" {
		t.Fatalf("两者应相同：%+v", record)
	}

	// 管理员代操作
	adminTenant := int64(99)
	adminUser := "admin"
	record = BuildAuditRecord(conflict, &adminTenant, &adminUser)

	if record.TenantID != 99 || record.UserID != "admin" {
		t.Fatalf("应使用 actor：%+v", record)
	}
	if record.ActorUserID != "admin" {
		t.Fatalf("actor 应是 admin：%q", record.ActorUserID)
	}
	if record.OwnerUserID != "owner" {
		t.Fatalf("owner 应仍是 owner：%q", record.OwnerUserID)
	}
	if record.OwnerTenantID != 1 {
		t.Fatalf("owner 租户应仍是 1：%d", record.OwnerTenantID)
	}
}

func TestNullConflictAuditor(t *testing.T) {
	var auditor ConflictAuditor = NullConflictAuditor{}
	if err := auditor.Record(EventDetected, AuditRecord{}); err != nil {
		t.Fatalf("空审计不该报错：%v", err)
	}
}

// **审计失败不该阻断业务**：审计是旁路。
func TestAuditSafeSwallowsErrors(t *testing.T) {
	// 不该 panic
	AuditSafe(failingAuditor{}, EventDetected, AuditRecord{})

	// nil 审计器也不该 panic
	AuditSafe(nil, EventDetected, AuditRecord{})
}

type failingAuditor struct{}

func (failingAuditor) Record(string, AuditRecord) error {
	return errors.New("审计后端挂了")
}

// ---------- 内存计数器 ----------

func TestMemoryCounter(t *testing.T) {
	counter := NewMemoryCounter()

	first, err := counter.Increment(1, "u1", SlotPreference, "theme")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if first != 1 {
		t.Fatalf("第一次应为 1，实际 %d", first)
	}

	second, _ := counter.Increment(1, "u1", SlotPreference, "theme")
	if second != 2 {
		t.Fatalf("第二次应为 2，实际 %d", second)
	}

	// 不同作用域独立
	other, _ := counter.Increment(1, "u1", SlotFact, "theme")
	if other != 1 {
		t.Fatalf("不同槽位应从 1 开始，实际 %d", other)
	}

	// Reset
	counter.Reset()
	afterReset, _ := counter.Increment(1, "u1", SlotPreference, "theme")
	if afterReset != 1 {
		t.Fatalf("Reset 后应从 1 开始，实际 %d", afterReset)
	}
}
