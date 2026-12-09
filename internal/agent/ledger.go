package agent

import (
	"encoding/json"
	"fmt"
	"strings"
)

// 副作用账本的常量。对应 side_effect_ledger.py:10-19。
const (
	// MaxSideEffects 是每个会话保留的记录数。
	//
	// 200：够回顾一轮里的全部操作，又不会让 Redis 膨胀。
	MaxSideEffects = 200
	// SideEffectTTLSeconds 是记录的存活时间（24 小时）。
	SideEffectTTLSeconds = 24 * 60 * 60
)

// 三种副作用类型。对应 KIND_*。
const (
	// EffectFileWrite 表示文件写入。
	EffectFileWrite = "file_write"
	// EffectDelete 表示删除。
	EffectDelete = "delete"
	// EffectExternal 表示外部调用。
	EffectExternal = "external_call"
)

// 两种回滚能力。对应 ROLLBACK_*。
const (
	// RollbackAuto 表示可以自动回滚（有快照）。
	RollbackAuto = "auto"
	// RollbackNone 表示不能回滚。
	RollbackNone = "none"
)

// SnapshotTools 是有快照能力的工具。对应 _SNAPSHOT_TOOLS。
//
// 只有这三个能自动回滚：撤销栈保存了它们的写入前内容。
// `delete_file` 不在其中——删除的内容没有快照可恢复。
var SnapshotTools = map[string]struct{}{
	"write_file":       {},
	"edit_file":        {},
	"replace_in_files": {},
}

// SideEffectTargetKeys 是可能承载副作用的参数名。对应 _TARGET_KEYS。
var SideEffectTargetKeys = []string{"path", "url", "command", "cmd", "file", "target", "query"}

// SideEffect 是一条副作用记录。对应 SideEffect。
type SideEffect struct {
	Kind     string
	Tool     string
	Target   string
	Rollback string
	At       float64
	Detail   string
}

// Dict 转成对外字典。
func (e SideEffect) Dict() map[string]any {
	return map[string]any{
		"kind":     e.Kind,
		"tool":     e.Tool,
		"target":   e.Target,
		"rollback": e.Rollback,
		"at":       e.At,
		"detail":   e.Detail,
	}
}

// Describe 返回一行描述。
//
// 对应 describe。**「可撤销」与「不可撤销」必须显式标出**：
// 用户在做决定时最需要知道的就是这个。
func (e SideEffect) Describe() string {
	flag := "不可撤销"
	if e.Rollback == RollbackAuto {
		flag = "可撤销"
	}
	return fmt.Sprintf("%s → %s（%s）", e.Tool, e.Target, flag)
}

// KindForLevel 把工具等级映射成副作用类型。
//
// 对应 kind_for。只读等级不产生副作用，返回空串。
func KindForLevel(level, tool string) string {
	switch level {
	case LevelExternal:
		return EffectExternal
	case LevelDelete:
		return EffectDelete
	case LevelWrite:
		return EffectFileWrite
	default:
		return ""
	}
}

// RollbackCapability 判断工具是否可自动回滚。
//
// 对应 rollback_capability。**只看工具名不看等级**：
// `delete_file` 是写操作但不可撤销（没有快照）。
func RollbackCapability(tool string) string {
	if _, ok := SnapshotTools[tool]; ok {
		return RollbackAuto
	}
	return RollbackNone
}

// TargetOf 从参数里提取副作用的目标。
//
// 对应 target_of。四处：
//   - 七个键依次查找
//   - **空白折叠**：命令里的换行会让日志难读
//   - 截到 200 字符
//   - **找不到就用工具名**：至少能看出「什么工具做了什么类的事」
func TargetOf(args map[string]any, tool string) string {
	if args == nil {
		return tool
	}

	for _, key := range SideEffectTargetKeys {
		value, ok := args[key].(string)
		if !ok || strings.TrimSpace(value) == "" {
			continue
		}
		// 空白折叠
		text := strings.Join(strings.Fields(value), " ")
		runes := []rune(text)
		if len(runes) > 200 {
			text = string(runes[:200])
		}
		return text
	}
	return tool
}

// NewSideEffect 构造一条副作用记录。
func NewSideEffect(level, tool string, args map[string]any, at float64) SideEffect {
	return SideEffect{
		Kind:     KindForLevel(level, tool),
		Tool:     tool,
		Target:   TargetOf(args, tool),
		Rollback: RollbackCapability(tool),
		At:       at,
	}
}

// Fingerprint 计算副作用记录的去重指纹。
//
// 对应 _fingerprint。用 `\x1f` 作分隔符：
// 路径与命令里出现普通分隔符的概率不低。
func (e SideEffect) Fingerprint() string {
	return strings.Join([]string{
		e.Kind,
		e.Tool,
		e.Target,
		fmt.Sprintf("%.6f", e.At),
		e.Detail,
	}, "\x1f")
}

// SideEffectKey 返回账本的键。
func SideEffectKey(sessionID string) string {
	if sessionID == "" {
		sessionID = "nosession"
	}
	return "side_effects:" + sessionID
}

// SideEffectLineage 返回需要写入的会话列表（自己 + 全部祖先）。
//
// 对应 record 里的 `[session_id, *_lineage(session_id)]`。
// **祖先也要写**：撤销时不论从哪一层发起都要能看到。
func SideEffectLineage(sessionID string) []string {
	out := []string{sessionID}
	out = append(out, LineageSessions(sessionID)...)
	return out
}

// DecodeSideEffect 解析一条记录。
//
// 对应 _decode。**损坏的条目返回失败**：
// 一条坏记录不该让整个账本读不出来。
func DecodeSideEffect(raw string) (SideEffect, bool) {
	if raw == "" {
		return SideEffect{}, false
	}

	var data map[string]any
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return SideEffect{}, false
	}
	if data == nil {
		return SideEffect{}, false
	}

	// **必须有 tool**：没有工具名的记录无法判断是什么操作
	tool := stringValue(data["tool"])
	if tool == "" {
		return SideEffect{}, false
	}

	rollback := stringValue(data["rollback"])
	if rollback == "" {
		rollback = RollbackNone
	}

	// at 用 lenient 转换（可能是 float64 或 int）
	at := 0.0
	switch typed := data["at"].(type) {
	case float64:
		at = typed
	case int:
		at = float64(typed)
	case int64:
		at = float64(typed)
	}

	return SideEffect{
		Kind:     stringValue(data["kind"]),
		Tool:     tool,
		Target:   stringValue(data["target"]),
		Rollback: rollback,
		At:       at,
		Detail:   stringValue(data["detail"]),
	}, true
}

// EncodeSideEffect 序列化一条记录。
func EncodeSideEffect(effect SideEffect) (string, error) {
	return marshalNoEscape(effect.Dict())
}

// ConfirmationWarning 返回不可撤销操作的警告。
//
// 对应 confirmation_warning。**只在「有副作用且不可撤销」时返回**：
// 只读操作不可撤销是正常的，不需要警告。
func ConfirmationWarning(level, tool string) string {
	if RollbackCapability(tool) == RollbackNone && KindForLevel(level, tool) != "" {
		return "，此操作不可撤销"
	}
	return ""
}

// SideEffectSummary 汇总一组副作用。
type SideEffectSummary struct {
	// Total 是总条数。
	Total int
	// ByKind 按类型统计。
	ByKind map[string]int
	// Irreversible 是不可撤销的条数。
	//
	// **这是调用方最关心的数字**：可撤销的操作出错了还能救，
	// 不可撤销的只能靠提前确认。
	Irreversible int
}

// SummarizeSideEffects 汇总副作用列表。
func SummarizeSideEffects(effects []SideEffect) SideEffectSummary {
	summary := SideEffectSummary{
		Total:  len(effects),
		ByKind: map[string]int{},
	}
	for _, effect := range effects {
		summary.ByKind[effect.Kind]++
		if effect.Rollback != RollbackAuto {
			summary.Irreversible++
		}
	}
	return summary
}

// Dict 转成对外字典。
func (s SideEffectSummary) Dict() map[string]any {
	byKind := s.ByKind
	if byKind == nil {
		byKind = map[string]int{}
	}
	return map[string]any{
		"total":        s.Total,
		"by_kind":      byKind,
		"irreversible": s.Irreversible,
	}
}
