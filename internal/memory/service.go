package memory

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"strings"
	"time"
)

// 检索相似度阈值。对应 service.py:47-49。
const (
	// SimilarityThreshold 是检索结果的最低相似度。
	//
	// 0.25 偏低，但对记忆检索是合适的：宁可多召回几条让人自己判断，
	// 也不要因为阈值太高而漏掉真正相关的那条。
	SimilarityThreshold = 0.25
	// NearDuplicateThreshold 是判定「几乎重复」的阈值。
	//
	// 0.95 非常高：合并两条记忆是不可逆的，只有几乎确定重复才该做。
	NearDuplicateThreshold = 0.95
)

// 记忆槽位。对应 SlotType。
const (
	SlotIdentity   = "identity"
	SlotPreference = "preference"
	SlotDecision   = "decision"
	SlotFact       = "fact"
)

// SlotLabels 是槽位的中文名。对应 SLOT_LABELS。
var SlotLabels = map[string]string{
	SlotIdentity:   "身份",
	SlotPreference: "偏好",
	SlotDecision:   "关键决策",
	SlotFact:       "长期事实",
}

// Slots 是全部槽位。对应 SLOTS。
var Slots = []string{SlotIdentity, SlotPreference, SlotDecision, SlotFact}

// 记忆来源。对应 SourceType。
const (
	SourceUserConfirmed = "user_confirmed"
	SourceDerived       = "derived"
	SourceToolWritten   = "tool_written"
)

// SourceLabels 是来源的中文名。对应 SOURCE_LABELS。
var SourceLabels = map[string]string{
	SourceUserConfirmed: "用户确认",
	SourceDerived:       "对话提炼",
	SourceToolWritten:   "工具写入",
}

// IsValidSlot 判断槽位是否合法。
func IsValidSlot(slot string) bool {
	for _, known := range Slots {
		if slot == known {
			return true
		}
	}
	return false
}

// IsValidSource 判断来源是否合法。
func IsValidSource(source string) bool {
	for _, known := range []string{SourceUserConfirmed, SourceDerived, SourceToolWritten} {
		if source == known {
			return true
		}
	}
	return false
}

// ISO 把时间值格式化成 ISO 8601 字符串。
//
// 对应 _iso。四种输入：
//   - nil → 空指针（不是空字符串：JSON 里 null 与 "" 不同）
//   - time.Time → 补 UTC 后格式化
//   - 数字 → 当作 Unix 时间戳
//   - 其他 → 直接字符串化
//
// 无时区的时间补 UTC 而不是本地时区：数据库里的时间戳通常是 UTC，
// 补成本地时区会让同一时刻在不同部署上显示成不同值。
func ISO(value any) *string {
	if value == nil {
		return nil
	}

	var formatted string
	switch typed := value.(type) {
	case time.Time:
		if typed.Location() == time.UTC || typed.Location().String() == "UTC" {
			formatted = typed.UTC().Format(time.RFC3339Nano)
		} else if _, offset := typed.Zone(); offset == 0 {
			formatted = typed.UTC().Format(time.RFC3339Nano)
		} else {
			formatted = typed.Format(time.RFC3339Nano)
		}
	case int:
		formatted = time.Unix(int64(typed), 0).UTC().Format(time.RFC3339Nano)
	case int64:
		formatted = time.Unix(typed, 0).UTC().Format(time.RFC3339Nano)
	case float64:
		seconds := int64(typed)
		nanos := int64((typed - float64(seconds)) * 1e9)
		formatted = time.Unix(seconds, nanos).UTC().Format(time.RFC3339Nano)
	case string:
		formatted = typed
	default:
		formatted = fmt.Sprint(value)
	}

	return &formatted
}

// ISOString 返回 ISO 字符串，nil 时返回空串。
//
// 给不需要区分 null 与 "" 的调用方用。
func ISOString(value any) string {
	if formatted := ISO(value); formatted != nil {
		return *formatted
	}
	return ""
}

// SlotValue 把槽位值转成字符串。
//
// 对应 _slot_value。它可能是一个枚举或已经是字符串。
func SlotValue(slot any) string {
	if slot == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(slot))
}

// SourceValue 把来源值转成字符串。
func SourceValue(source any) string {
	if source == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(source))
}

// EntryDict 把记忆条目转成前端用的字典。
//
// 对应 _entry_dict。三处派生字段：
//   - slot_label / source_label：中文名，查不到时退回原值
//   - has_embedding：前端据此显示「可语义检索」标记
//   - scope：有 project 是项目级，否则全局
func EntryDict(entry MemoryEntry) map[string]any {
	slot := SlotValue(entry.Slot)
	source := SourceValue(entry.Source)
	project := strings.TrimSpace(entry.Project)

	slotLabel, ok := SlotLabels[slot]
	if !ok {
		slotLabel = slot
	}
	sourceLabel, ok := SourceLabels[source]
	if !ok {
		sourceLabel = source
	}

	scope := "global"
	if project != "" {
		scope = "project"
	}

	return map[string]any{
		"id":               entry.ID,
		"slot":             slot,
		"slot_label":       slotLabel,
		"key":              entry.ItemKey,
		"value":            entry.ItemValue,
		"confidence":       entry.Confidence,
		"source":           source,
		"source_label":     sourceLabel,
		"has_embedding":    entry.Embedding != nil,
		"access_count":     entry.AccessCount,
		"last_accessed_at": ISO(entry.LastAccessedAt),
		"status":           entry.Status,
		"created_at":       ISO(entry.CreatedAt),
		"updated_at":       ISO(entry.UpdatedAt),
		"project":          project,
		"scope":            scope,
	}
}

// TurnRange 是对话轮次的范围（闭区间）。
type TurnRange struct {
	Start int
	End   int
}

// IsTurnRangeOverlap 判断两个轮次范围是否重叠。
//
// 对应 _is_turn_range_overlap。闭区间判断：
// `a.start <= b.end && b.start <= a.end`。
//
// 用 <= 而不是 <：恰好在一个轮次边界相接也算重叠——
// 那次对话的内容确实在两段范围里都被提到了。
func IsTurnRangeOverlap(a, b TurnRange) bool {
	return a.Start <= b.End && b.Start <= a.End
}

// 记忆冲突的常量。对应 _register_conflict。
const (
	// ConflictIDPrefix 是冲突 ID 的前缀。
	ConflictIDPrefix = "cfl_"
	// ConflictTokenBytes 是冲突 ID 的随机字节数。
	//
	// 32 字节 base64url 后是 43 个字符。冲突 ID 要进 URL 与日志，
	// 也需要低碰撞概率（多租户部署下会有很多）。
	ConflictTokenBytes = 32
	// ConflictStatusPending 是冲突的初始状态。
	ConflictStatusPending = "pending"
)

// NewConflictID 生成一个冲突 ID。
//
// 对应 `f"cfl_{secrets.token_urlsafe(32)}"`。
// token_urlsafe 用 base64url 且去掉填充。
func NewConflictID() (string, error) {
	buffer := make([]byte, ConflictTokenBytes)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("memory: 生成冲突 ID: %w", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(buffer)
	return ConflictIDPrefix + encoded, nil
}

// ConflictRecord 是一条记忆冲突。
type ConflictRecord struct {
	ConflictID string
	Slot       string
	Key        string
	OldValue   any
	NewValue   any
	Source     string
	Status     string
	TenantID   int64
	UserID     string
	Project    string
	CreatedAt  float64
	// Persisted 表示是否已写入外部存储。
	Persisted bool
}

// NewConflictRecord 构造一条冲突记录。
//
// 对应 _register_conflict 里构造 record 的那段。初始 Persisted 为 false，
// 外部持久化成功后才置 true——内存里的记录即使持久化失败也该保留，
// 否则这次冲突就丢了。
func NewConflictRecord(
	tenantID int64,
	userID, slot, key string,
	oldValue, newValue any,
	source, project string,
	conflictID string,
) (ConflictRecord, error) {
	if conflictID == "" {
		generated, err := NewConflictID()
		if err != nil {
			return ConflictRecord{}, err
		}
		conflictID = generated
	}

	return ConflictRecord{
		ConflictID: conflictID,
		Slot:       slot,
		Key:        key,
		OldValue:   oldValue,
		NewValue:   newValue,
		Source:     source,
		Status:     ConflictStatusPending,
		TenantID:   tenantID,
		UserID:     userID,
		Project:    project,
		CreatedAt:  float64(time.Now().Unix()),
		Persisted:  false,
	}, nil
}

// MatchesScope 判断冲突是否属于给定范围。
//
// 对应 _conflict_matches_scope。租户与用户必须精确匹配；
// 项目范围：查询指定项目时只看该项目，不指定时看全部。
func (c ConflictRecord) MatchesScope(tenantID int64, userID, project string) bool {
	if c.TenantID != tenantID || c.UserID != userID {
		return false
	}
	if project == "" {
		return true
	}
	return c.Project == project
}

// OrganizeResult 是一次整理的结果。对应 OrganizeResult。
type OrganizeResult struct {
	Backfilled int      `json:"backfilled"`
	Merged     int      `json:"merged"`
	Archived   int      `json:"archived"`
	Evicted    int      `json:"evicted"`
	Errors     []string `json:"errors"`
}

// HasErrors 判断整理过程是否有错误。
func (r OrganizeResult) HasErrors() bool { return len(r.Errors) > 0 }

// Summary 返回一行摘要，便于日志。
func (r OrganizeResult) Summary() string {
	return fmt.Sprintf("backfilled=%d merged=%d archived=%d evicted=%d errors=%d",
		r.Backfilled, r.Merged, r.Archived, r.Evicted, len(r.Errors))
}
