package agent

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// 接管调度的常量。对应 takeover.py:6-22。
const (
	// EstimatedRunTokens 是一次无人值守运行的预估 token 消耗。
	//
	// 30000：用于在启动前估算「今天还够不够跑一次」。
	EstimatedRunTokens = 30000
	// MaxOnceHorizonSeconds 是一次性调度的最大提前量（24 小时）。
	//
	// 一天：再远的调度说明用户已经忘了这件事，到点跑反而惊到人。
	MaxOnceHorizonSeconds = 24 * 3600
	// MinIntervalSeconds 是循环调度的最小间隔（15 分钟）。
	//
	// 15 分钟：比这更频繁的话，每次运行的 token 成本会失控，
	// 而且大部分时间没有新内容可做。
	MinIntervalSeconds = 15 * 60
	// MaxTakeoverSessions 是可同时启用的接管会话数。
	MaxTakeoverSessions = 5
	// MeltAfterFailures 是连续失败多少次后熔断。
	//
	// 3：一次可能是偶发，两次可能是环境问题，三次说明这条路走不通。
	MeltAfterFailures = 3
)

// 两种调度类型。对应 KIND_*。
const (
	// TakeoverKindOnce 表示一次性调度。
	TakeoverKindOnce = "once"
	// TakeoverKindInterval 表示循环调度。
	TakeoverKindInterval = "interval"
)

// ValidTakeoverKinds 是合法的调度类型。
var ValidTakeoverKinds = []string{TakeoverKindOnce, TakeoverKindInterval}

// 工具模式的三种取值。对应 UNATTENDED_*。
const (
	// UnattendedUnsafeMode 是「完全不用确认」的模式。
	//
	// **无人值守时这个模式会被降级**：没人看着的时候不该
	// 允许任何操作直接执行。
	UnattendedUnsafeMode = "yolo"
	// UnattendedFallbackMode 是无人值守时的安全回落模式。
	UnattendedFallbackMode = "auto"
	// ToolsModeAsk 是每次都要确认。
	ToolsModeAsk = "ask"
	// ToolsModeAuto 是自动执行可放行的操作。
	ToolsModeAuto = "auto"
)

// 两种熔断原因。对应 MELT_*。
const (
	// MeltBudget 表示今日预算耗尽。
	MeltBudget = "budget"
	// MeltErrors 表示连续失败过多。
	MeltErrors = "errors"
)

// 八种跳过原因。对应 SkipReason。
const (
	// SkipDisabled 表示用户或会话层面关闭了接管。
	SkipDisabled = "disabled"
	// SkipNotDue 表示还没到时间。
	SkipNotDue = "not_due"
	// SkipCooldown 表示用户取消后的冷却期。
	SkipCooldown = "cooldown"
	// SkipMelted 表示已熔断，需人工重置。
	SkipMelted = "melted"
	// SkipBudget 表示预算不足或未配置。
	SkipBudget = "budget"
	// SkipBusy 表示另一个运行持有会话锁。
	SkipBusy = "busy"
	// SkipUserActive 表示用户在线。
	SkipUserActive = "user_active"
	// SkipIdle 表示没有待办工作。
	SkipIdle = "idle"
)

// BenignSkips 是「正常跳过」的原因集合。
//
// 对应 BENIGN_SKIPS。**除 MELTED 外都算正常**：熔断是异常状态，
// 需要人工介入；其余都是「现在不该跑」的正常情况。
var BenignSkips = map[string]struct{}{
	SkipDisabled:   {},
	SkipNotDue:     {},
	SkipCooldown:   {},
	SkipBudget:     {},
	SkipBusy:       {},
	SkipUserActive: {},
	SkipIdle:       {},
}

// TakeoverSignal 是决策所需的全部输入。对应 Signal。
//
// **17 个字段一次性传入**：决策是纯函数，没有隐藏状态。
// 这让它可以被完整地单元测试。
type TakeoverSignal struct {
	Now float64

	UserEnabled    bool
	SessionEnabled bool

	ScheduleKind    string
	OnceAt          *float64
	IntervalSeconds int
	LastRunAt       *float64

	CooldownUntil *float64

	MeltState           string
	ConsecutiveFailures int

	TokensUsedToday  int
	DailyTokenBudget int

	HasActiveRun  bool
	PresenceAt    *float64
	LastMessageAt *float64
	IdleMinutes   int

	HasPendingWork bool
}

// TakeoverDecision 是一次决策。对应 Decision。
type TakeoverDecision struct {
	Run    bool
	Reason string
	DueAt  *float64
	Detail string
}

// Benign 判断是否正常跳过。
func (d TakeoverDecision) Benign() bool {
	if d.Reason == "" {
		return true
	}
	_, ok := BenignSkips[d.Reason]
	return ok
}

// Dict 转成对外字典。
func (d TakeoverDecision) Dict() map[string]any {
	out := map[string]any{
		"run":    d.Run,
		"benign": d.Benign(),
	}
	if d.Reason != "" {
		out["reason"] = d.Reason
	}
	if d.DueAt != nil {
		out["due_at"] = *d.DueAt
	}
	if d.Detail != "" {
		out["detail"] = d.Detail
	}
	return out
}

// IdleSeconds 计算用户空闲时长。
//
// 对应 idle_seconds。**取三个时间戳的最大值**：
// 只要有一个是「刚刚」，用户就是活跃的。
//
// 没有任何时间戳时返回 `+Inf`——表示「永远空闲」，
// 这在无人值守场景下是正确的（从没见过这个用户）。
func IdleSeconds(signal TakeoverSignal) float64 {
	stamps := make([]float64, 0, 3)
	if signal.PresenceAt != nil {
		stamps = append(stamps, *signal.PresenceAt)
	}
	if signal.LastMessageAt != nil {
		stamps = append(stamps, *signal.LastMessageAt)
	}
	if signal.HasActiveRun {
		stamps = append(stamps, signal.Now)
	}

	if len(stamps) == 0 {
		return math.Inf(1)
	}

	latest := stamps[0]
	for _, stamp := range stamps[1:] {
		if stamp > latest {
			latest = stamp
		}
	}
	idle := signal.Now - latest
	if idle < 0 {
		return 0
	}
	return idle
}

// IsUserActive 判断用户是否活跃。
//
// 对应 is_user_active。**有活动运行直接算活跃**：
// 那种情况下的接管会与用户抢会话锁。
func IsUserActive(signal TakeoverSignal) bool {
	if signal.HasActiveRun {
		return true
	}

	idleMinutes := signal.IdleMinutes
	if idleMinutes < 1 {
		idleMinutes = 1
	}
	window := float64(idleMinutes * 60)
	return IdleSeconds(signal) < window
}

// NextDueAt 计算下次应运行的时间点。
//
// 对应 next_due_at。返回 nil 表示调度已耗尽或无效。
//
// 一次性调度：已经跑过且那次时间点已过 → nil（不会再跑）
// 循环调度：间隔不足 15 分钟 → nil（配置无效，不跑）
func NextDueAt(signal TakeoverSignal) *float64 {
	switch signal.ScheduleKind {
	case TakeoverKindOnce:
		if signal.OnceAt == nil {
			return nil
		}
		if signal.LastRunAt != nil && *signal.LastRunAt >= *signal.OnceAt {
			return nil
		}
		return signal.OnceAt

	case TakeoverKindInterval:
		interval := signal.IntervalSeconds
		if interval < MinIntervalSeconds {
			return nil
		}
		if signal.LastRunAt == nil {
			now := signal.Now
			return &now
		}
		due := *signal.LastRunAt + float64(interval)
		return &due
	}
	return nil
}

// DecideTakeover 决定是否该运行。
//
// 对应 decide。**11 道检查，顺序不可换**：
//
//  1. 用户关闭 → disabled
//  2. 会话关闭 → disabled
//  3. 已熔断 → melted（需人工重置）
//  4. 连续失败 ≥3 → melted
//  5. 冷却期 → cooldown
//  6. 调度耗尽/未到点 → not_due
//  7. **预算未配置 → budget**（fail-closed）
//  8. 预算耗尽 → budget
//  9. 有活动运行 → busy
//  10. 用户活跃 → user_active
//  11. 无待办 → idle
//  12. 全部通过 → run
//
// 顺序的理由：熔断检查在调度之前（熔断的会话不看时间），
// 预算检查在锁之前（没钱就不用抢锁）。
//
// 第 7 条是 fail-closed：没配置预算就当成没有预算，
// 而不是当成无限预算。
func DecideTakeover(signal TakeoverSignal) TakeoverDecision {
	// 1-2：开关
	if !signal.UserEnabled {
		return TakeoverDecision{Reason: SkipDisabled, Detail: "user-level takeover disabled"}
	}
	if !signal.SessionEnabled {
		return TakeoverDecision{Reason: SkipDisabled, Detail: "session-level takeover disabled"}
	}

	// 3-4：熔断
	if signal.MeltState != "" {
		return TakeoverDecision{
			Reason: SkipMelted,
			Detail: fmt.Sprintf("melted (%s); manual reset required", signal.MeltState),
		}
	}
	if signal.ConsecutiveFailures >= MeltAfterFailures {
		return TakeoverDecision{
			Reason: SkipMelted,
			Detail: fmt.Sprintf("%d consecutive failures", signal.ConsecutiveFailures),
		}
	}

	// 5：冷却
	if signal.CooldownUntil != nil && signal.Now < *signal.CooldownUntil {
		cooldown := *signal.CooldownUntil
		return TakeoverDecision{
			Reason: SkipCooldown,
			DueAt:  &cooldown,
			Detail: "cancelled by user; waiting for cooldown",
		}
	}

	// 6：调度
	dueAt := NextDueAt(signal)
	if dueAt == nil {
		return TakeoverDecision{
			Reason: SkipNotDue,
			Detail: "schedule exhausted or invalid",
		}
	}
	if signal.Now < *dueAt {
		return TakeoverDecision{
			Reason: SkipNotDue,
			DueAt:  dueAt,
			Detail: "not due yet",
		}
	}

	// 7-8：预算
	budget := signal.DailyTokenBudget
	if budget <= 0 {
		return TakeoverDecision{
			Reason: SkipBudget,
			DueAt:  dueAt,
			Detail: "budget not configured",
		}
	}
	if signal.TokensUsedToday >= budget {
		return TakeoverDecision{
			Reason: SkipBudget,
			DueAt:  dueAt,
			Detail: fmt.Sprintf("daily budget exhausted (%d/%d)",
				signal.TokensUsedToday, budget),
		}
	}

	// 9：锁
	if signal.HasActiveRun {
		now := signal.Now
		return TakeoverDecision{
			Reason: SkipBusy,
			DueAt:  &now,
			Detail: "another run holds the session lock",
		}
	}

	// 10：用户活跃
	if IsUserActive(signal) {
		now := signal.Now
		detail := fmt.Sprintf("user active (idle %ds < %dm)",
			int(IdleSeconds(signal)), signal.IdleMinutes)
		// 空闲时长可能是 +Inf，格式化后是巨大数字，不影响判断
		return TakeoverDecision{
			Reason: SkipUserActive,
			DueAt:  &now,
			Detail: detail,
		}
	}

	// 11：待办
	if !signal.HasPendingWork {
		return TakeoverDecision{Reason: SkipIdle, DueAt: dueAt, Detail: "no pending work"}
	}

	// 12：放行
	now := signal.Now
	return TakeoverDecision{Run: true, DueAt: &now, Detail: "proceed"}
}

// ShouldMelt 判断是否该熔断。
//
// 对应 should_melt。**先看错误再看预算**：错误是「这条路走不通」，
// 预算是「暂时没钱」，前者更根本。
func ShouldMelt(consecutiveFailures, tokensUsedToday, dailyTokenBudget int) string {
	if consecutiveFailures >= MeltAfterFailures {
		return MeltErrors
	}
	if dailyTokenBudget > 0 && tokensUsedToday >= dailyTokenBudget {
		return MeltBudget
	}
	return ""
}

// SafeToolsMode 把工具模式归一成无人值守下的安全取值。
//
// 对应 safe_tools_mode。**`yolo` 被降级为 `auto`**：
// yolo 意味着任何操作都不需要确认，那在有人的时候是便利，
// 在无人值守时是灾难——没人能拦住错误。
//
// 这是整个文件里最重要的一条安全规则。
func SafeToolsMode(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return UnattendedFallbackMode
	}
	if trimmed == UnattendedUnsafeMode {
		return UnattendedFallbackMode
	}
	if trimmed == ToolsModeAsk || trimmed == ToolsModeAuto {
		return trimmed
	}
	return UnattendedFallbackMode
}

// ApplyInterrupt 计算用户中断后的下次运行时间。
//
// 对应 apply_interrupt。**一次性调度返回 +Inf**：
// 用户取消了一次性任务，它就不该再跑——这是用户的明确意图。
//
// 循环调度返回「取消时刻 + 间隔」：冷却一个周期再试。
func ApplyInterrupt(signal TakeoverSignal, cancelledAt float64) float64 {
	if signal.ScheduleKind == TakeoverKindOnce {
		return math.Inf(1)
	}
	interval := signal.IntervalSeconds
	if interval < MinIntervalSeconds {
		return math.Inf(1)
	}
	return cancelledAt + float64(interval)
}

// ValidateSchedule 校验调度配置。
//
// 对应 validate_schedule。四种错误：
//   - kind 不在合法集合里
//   - once 缺 once_at
//   - once_at 不在未来
//   - once_at 超过 24 小时
//   - interval 不足 15 分钟
func ValidateSchedule(scheduleKind string, onceAt *float64, intervalSeconds any, now float64) []string {
	errors := make([]string, 0)

	kind := scheduleKind
	valid := false
	for _, known := range ValidTakeoverKinds {
		if kind == known {
			valid = true
			break
		}
	}
	if !valid {
		sortedKinds := make([]string, len(ValidTakeoverKinds))
		copy(sortedKinds, ValidTakeoverKinds)
		sort.Strings(sortedKinds)
		errors = append(errors,
			fmt.Sprintf("schedule_kind must be one of %v", sortedKinds))
	}

	switch kind {
	case TakeoverKindOnce:
		if onceAt == nil {
			errors = append(errors, "once_at is required for once schedule")
		} else if *onceAt <= now {
			errors = append(errors, "once_at must be in the future")
		} else if *onceAt-now > MaxOnceHorizonSeconds {
			errors = append(errors, "once_at must be within 24 hours")
		}

	case TakeoverKindInterval:
		// 用 toInt64Value 而不是 toIntOrZero：后者不处理字符串，
		// 而配置值从 JSON/环境变量来时常常是字符串。
		interval := int(toInt64Value(intervalSeconds))
		if interval < MinIntervalSeconds {
			errors = append(errors,
				fmt.Sprintf("interval_seconds must be >= %d", MinIntervalSeconds))
		}
	}

	return errors
}

// DefaultSignal 返回一个「全部关闭」的信号（安全默认）。
//
// 用于初始化：所有开关为 false，决策结果一定是 disabled。
func DefaultSignal(now float64) TakeoverSignal {
	return TakeoverSignal{
		Now:            now,
		ScheduleKind:   TakeoverKindInterval,
		IdleMinutes:    10,
		HasPendingWork: true,
	}
}
