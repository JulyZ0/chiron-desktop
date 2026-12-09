package memory

import (
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// 冲突管理的常量。对应 conflict_manager.py:24-25 与 conflict_audit.py。
const (
	// PendingConfirmationTTL 是待确认冲突的存活时间（7 天）。
	//
	// 7 天：短了用户可能还没看到就过期了，长了会积一堆陈年冲突。
	PendingConfirmationTTL = 604800
	// AutoWriteThreshold 是派生值自动覆盖用户确认值所需的重复次数。
	//
	// 2 次：一次推断可能是模型理解错了，两次说明这个推断稳定，
	// 用户大概确实改了主意。
	AutoWriteThreshold = 2

	// EventDetected 是「发现冲突」的审计事件。
	EventDetected = "detected"
	// EventResolved 是「冲突已解决」的审计事件。
	EventResolved = "resolved"
	// EventDismissed 是「冲突被忽略」的审计事件。
	EventDismissed = "dismissed"
	// ConflictResourceType 是审计日志里的资源类型。
	ConflictResourceType = "memory_conflict"
)

// ConflictKeyPrefix 是冲突相关键的公共前缀。
const ConflictKeyPrefix = "memory:conflict:"

// PendingKey 返回单个冲突的键。
//
// 对应 _pending_key。
func PendingKey(conflictID string) string {
	return ConflictKeyPrefix + "pending:" + conflictID
}

// PendingListKey 返回用户待处理冲突列表的键。
//
// 对应 _pending_list_key。
func PendingListKey(tenantID int64, userID string) string {
	return fmt.Sprintf("%spending_list:%d:%s", ConflictKeyPrefix, tenantID, userID)
}

// DerivedCountKey 返回派生计数器的键。
//
// 对应 _derived_count_key。键里带 slot 与 item_key：
// 计数是按「哪个字段的哪个键」算的，不同字段之间不能累加。
func DerivedCountKey(tenantID int64, userID, slot, itemKey string) string {
	return fmt.Sprintf("%sderived_count:%d:%s:%s:%s", ConflictKeyPrefix, tenantID, userID, slot, itemKey)
}

// DerivedCounter 是派生计数的读写抽象。
//
// 注入而不是直接读写 Redis：判定逻辑（要不要拦、要不要自动放行）
// 与存储无关，注入之后这段逻辑能脱离 Redis 测试。
type DerivedCounter interface {
	// Increment 增加计数并返回新值。
	Increment(tenantID int64, userID, slot, itemKey string) (int, error)
}

// ConflictDecision 是冲突判定的结果。
type ConflictDecision struct {
	// Detected 表示发现了冲突且需要用户确认。
	Detected bool
	// AutoWritten 表示派生值的重复次数够了，自动放行。
	AutoWritten bool
	// Conflict 是发现冲突时构造的记录。
	Conflict *MemoryConflict
	// Reason 是可读的判定说明，便于排查与日志。
	Reason string
}

// DetectConflictInput 是冲突判定的输入。
type DetectConflictInput struct {
	TenantID     int64
	UserID       string
	Slot         string
	ItemKey      string
	NewValue     any
	NewSource    string
	ExistingItem *ProfileItem
	Project      string
	// RedisAvailable 为 false 时整个冲突机制失效，直接放行。
	RedisAvailable bool
	// Counter 用于累计派生值的重复次数。
	Counter DerivedCounter
}

// DetectConflict 判定一次写入是否构成冲突。
//
// 对应 detect_and_handle_conflict。判定链（顺序不能乱）：
//
//  1. 没有已有值 → 不是冲突（首次写入）
//  2. Redis 不可用 → 放行（没有存储就没法记录冲突，拦下等于让写入永久失败）
//  3. 已有值是**用户确认**的，而新值**不是**用户确认的 → 可能是冲突
//     a. 新值是派生的，且同类派生已达阈值 → **自动放行**
//     b. 否则 → 冲突，需要用户确认
//  4. 其余 → 放行
//
// 核心原则：**用户的明确选择不该被一次推断覆盖**。
// 但反复出现的推断说明用户可能确实改了主意，所以给了阈值这条出路。
func DetectConflict(input DetectConflictInput) ConflictDecision {
	if input.ExistingItem == nil {
		return ConflictDecision{Reason: "首次写入，无已有值"}
	}

	if !input.RedisAvailable {
		return ConflictDecision{Reason: "Redis 不可用，冲突机制禁用，放行写入"}
	}

	// 已有值必须是用户确认的
	if input.ExistingItem.Source != SourceUserConfirmed {
		return ConflictDecision{Reason: "已有值不是用户确认的，可直接覆盖"}
	}

	// 新值也是用户确认的 → 用户在主动改，不是冲突
	if input.NewSource == SourceUserConfirmed {
		return ConflictDecision{Reason: "用户主动修改，不是冲突"}
	}

	// 新值是派生的：看重复次数
	if input.NewSource == SourceDerived && input.Counter != nil {
		count, err := input.Counter.Increment(input.TenantID, input.UserID, input.Slot, input.ItemKey)
		if err != nil {
			// 计数失败按「还没到阈值」处理：宁可让用户确认一次，
			// 也不要因为 Redis 抖动就静默覆盖用户的明确选择。
			slog.Warn("派生计数失败，按未达阈值处理", "err", err)
		} else if count >= AutoWriteThreshold {
			return ConflictDecision{
				AutoWritten: true,
				Reason:      fmt.Sprintf("同类派生已达 %d 次，自动放行", count),
			}
		}
	}

	conflict := &MemoryConflict{
		ConflictID: "",
		Slot:       input.Slot,
		ItemKey:    input.ItemKey,
		OldValue:   input.ExistingItem.ItemValue,
		NewValue:   input.NewValue,
		Source:     input.NewSource,
		TenantID:   input.TenantID,
		UserID:     input.UserID,
		CreatedAt:  float64(time.Now().Unix()),
		Project:    input.Project,
	}
	id, err := NewConflictID()
	if err == nil {
		conflict.ConflictID = id
	}

	return ConflictDecision{
		Detected: true,
		Conflict: conflict,
		Reason:   "用户确认过的值将被非用户来源覆盖，需确认",
	}
}

// AuditRecord 是一条审计记录。
//
// 对应 _audit 里构造的 audit_record。**owner 与 actor 分开记**：
// owner 是这条记忆属于谁，actor 是谁做了这次操作。
// 管理员代操作时两者不同，合并就查不出「谁改了什么」。
type AuditRecord struct {
	// 冲突本身的字段
	ConflictID string
	Slot       string
	ItemKey    string
	OldValue   any
	NewValue   any
	Source     string
	Project    string

	// 归属与操作者
	TenantID      int64
	UserID        string
	ActorTenantID int64
	ActorUserID   string
	OwnerTenantID int64
	OwnerUserID   string
}

// BuildAuditRecord 构造审计记录。
//
// 对应 _audit 的字段填充。actor 为 nil 时等同于 owner——
// 「本人操作」时不必显式传 actor。
func BuildAuditRecord(conflict MemoryConflict, actorTenantID *int64, actorUserID *string) AuditRecord {
	ownerTenant := conflict.TenantID
	ownerUser := conflict.UserID

	effectiveTenant := ownerTenant
	if actorTenantID != nil {
		effectiveTenant = *actorTenantID
	}
	effectiveUser := ownerUser
	if actorUserID != nil {
		effectiveUser = *actorUserID
	}

	return AuditRecord{
		ConflictID:    conflict.ConflictID,
		Slot:          conflict.Slot,
		ItemKey:       conflict.ItemKey,
		OldValue:      conflict.OldValue,
		NewValue:      conflict.NewValue,
		Source:        conflict.Source,
		Project:       conflict.Project,
		TenantID:      effectiveTenant,
		UserID:        effectiveUser,
		ActorTenantID: effectiveTenant,
		ActorUserID:   effectiveUser,
		OwnerTenantID: ownerTenant,
		OwnerUserID:   ownerUser,
	}
}

// ConflictAuditor 记录冲突事件。
//
// 对应 ConflictAuditor Protocol。
type ConflictAuditor interface {
	Record(event string, record AuditRecord) error
}

// NullConflictAuditor 什么都不做。对应 NullConflictAuditor。
//
// 默认实现：审计是可选的，没有配置审计后端时不该让冲突流程失败。
type NullConflictAuditor struct{}

// Record 实现 ConflictAuditor。
func (NullConflictAuditor) Record(string, AuditRecord) error { return nil }

// AuditSafe 安全地记录一次审计。
//
// 对应 _audit 里的 try/except。**审计失败不该阻断业务**：
// 审计是旁路，让它把主流程搞挂是舍本逐末。
func AuditSafe(auditor ConflictAuditor, event string, record AuditRecord) {
	if auditor == nil {
		return
	}
	if err := auditor.Record(event, record); err != nil {
		slog.Warn("冲突审计失败", "event", event, "err", err)
	}
}

// MemoryCounter 是内存版的派生计数器。测试与单机部署用。
type MemoryCounter struct {
	mu     sync.Mutex
	counts map[string]int
}

// NewMemoryCounter 返回内存计数器。
func NewMemoryCounter() *MemoryCounter {
	return &MemoryCounter{counts: map[string]int{}}
}

// Increment 实现 DerivedCounter。
func (m *MemoryCounter) Increment(tenantID int64, userID, slot, itemKey string) (int, error) {
	key := DerivedCountKey(tenantID, userID, slot, itemKey)

	m.mu.Lock()
	defer m.mu.Unlock()
	m.counts[key]++
	return m.counts[key], nil
}

// Reset 清空计数。测试用。
func (m *MemoryCounter) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.counts = map[string]int{}
}
