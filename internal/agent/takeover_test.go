package agent

import (
	"math"
	"strings"
	"testing"
)

func TestTakeoverConstants(t *testing.T) {
	// 与 takeover.py:6-22 一致
	if EstimatedRunTokens != 30000 {
		t.Fatalf("预估 token 应为 30000，实际 %d", EstimatedRunTokens)
	}
	if MaxOnceHorizonSeconds != 86400 {
		t.Fatalf("一次性上限应为 86400，实际 %d", MaxOnceHorizonSeconds)
	}
	if MinIntervalSeconds != 900 {
		t.Fatalf("最小间隔应为 900，实际 %d", MinIntervalSeconds)
	}
	if MaxTakeoverSessions != 5 {
		t.Fatalf("会话上限应为 5，实际 %d", MaxTakeoverSessions)
	}
	if MeltAfterFailures != 3 {
		t.Fatalf("熔断阈值应为 3，实际 %d", MeltAfterFailures)
	}

	// 八种跳过原因
	reasons := []string{
		SkipDisabled, SkipNotDue, SkipCooldown, SkipMelted,
		SkipBudget, SkipBusy, SkipUserActive, SkipIdle,
	}
	if len(reasons) != 8 {
		t.Fatalf("应有 8 种原因：%d", len(reasons))
	}

	// **七种是正常跳过，MELTED 不是**
	if len(BenignSkips) != 7 {
		t.Fatalf("应有 7 种正常跳过，实际 %d", len(BenignSkips))
	}
	if _, ok := BenignSkips[SkipMelted]; ok {
		t.Fatal("melted 不该算正常跳过")
	}
}

// ---------- 空闲计算 ----------

// **取三个时间戳的最大值**。
func TestIdleSeconds(t *testing.T) {
	now := 1000.0
	presence := 900.0
	message := 950.0

	signal := TakeoverSignal{
		Now:           now,
		PresenceAt:    &presence,
		LastMessageAt: &message,
	}

	// 最大时间戳是 950，空闲 50 秒
	if got := IdleSeconds(signal); got != 50 {
		t.Fatalf("空闲应为 50，实际 %v", got)
	}
}

// **没有任何时间戳返回 +Inf**。
func TestIdleSecondsNoStamps(t *testing.T) {
	signal := TakeoverSignal{Now: 1000}

	idle := IdleSeconds(signal)
	if !math.IsInf(idle, 1) {
		t.Fatalf("应是正无穷，实际 %v", idle)
	}
}

// 有活动运行时，now 在时间戳里，空闲是 0。
func TestIdleSecondsActiveRun(t *testing.T) {
	signal := TakeoverSignal{Now: 1000, HasActiveRun: true}

	if got := IdleSeconds(signal); got != 0 {
		t.Fatalf("有活动运行时空闲应为 0，实际 %v", got)
	}
}

// 时间戳在未来时夹到 0。
func TestIdleSecondsFutureStamp(t *testing.T) {
	future := 2000.0
	signal := TakeoverSignal{Now: 1000, PresenceAt: &future}

	if got := IdleSeconds(signal); got != 0 {
		t.Fatalf("未来时间戳应夹到 0，实际 %v", got)
	}
}

func TestIsUserActive(t *testing.T) {
	now := 1000.0

	// **有活动运行直接算活跃**
	signal := TakeoverSignal{Now: now, HasActiveRun: true, IdleMinutes: 10}
	if !IsUserActive(signal) {
		t.Fatal("有活动运行应算活跃")
	}

	// 空闲 5 分钟 < 10 分钟窗口 → 活跃
	fiveMinutesAgo := now - 300
	signal = TakeoverSignal{Now: now, PresenceAt: &fiveMinutesAgo, IdleMinutes: 10}
	if !IsUserActive(signal) {
		t.Fatal("空闲 5 分钟应算活跃")
	}

	// 空闲 20 分钟 > 10 分钟窗口 → 不活跃
	twentyMinutesAgo := now - 1200
	signal = TakeoverSignal{Now: now, PresenceAt: &twentyMinutesAgo, IdleMinutes: 10}
	if IsUserActive(signal) {
		t.Fatal("空闲 20 分钟不该算活跃")
	}

	// 无时间戳 → 永远空闲 → 不活跃
	signal = TakeoverSignal{Now: now, IdleMinutes: 10}
	if IsUserActive(signal) {
		t.Fatal("无时间戳不该算活跃")
	}
}

// idle_minutes 小于 1 时按 1 处理。
func TestIsUserActiveMinWindow(t *testing.T) {
	now := 1000.0
	thirtySecondsAgo := now - 30

	signal := TakeoverSignal{
		Now: now, PresenceAt: &thirtySecondsAgo,
		IdleMinutes: 0, // 会被夹到 1 分钟
	}

	// 30 秒 < 60 秒 → 活跃
	if !IsUserActive(signal) {
		t.Fatal("30 秒内应算活跃")
	}
}

// ---------- 下次时间 ----------

func TestNextDueAtOnce(t *testing.T) {
	now := 1000.0
	onceAt := 2000.0

	// 还没跑过
	signal := TakeoverSignal{
		Now: now, ScheduleKind: TakeoverKindOnce, OnceAt: &onceAt,
	}
	due := NextDueAt(signal)
	if due == nil || *due != 2000 {
		t.Fatalf("应返回 2000：%v", due)
	}

	// 跑过了：**lastRun >= onceAt** 才算跑过这个时间点
	lastRun := 2000.0
	signal = TakeoverSignal{
		Now: now, ScheduleKind: TakeoverKindOnce,
		OnceAt: &onceAt, LastRunAt: &lastRun,
	}
	if due := NextDueAt(signal); due != nil {
		t.Fatalf("跑过后应返回 nil：%v", *due)
	}

	// 缺 once_at
	signal = TakeoverSignal{Now: now, ScheduleKind: TakeoverKindOnce}
	if due := NextDueAt(signal); due != nil {
		t.Fatalf("缺 once_at 应返回 nil：%v", *due)
	}
}

func TestNextDueAtInterval(t *testing.T) {
	now := 1000.0

	// 从没跑过 → 现在就到期
	signal := TakeoverSignal{
		Now: now, ScheduleKind: TakeoverKindInterval, IntervalSeconds: 3600,
	}
	due := NextDueAt(signal)
	if due == nil || *due != now {
		t.Fatalf("从没跑过应返回 now：%v", due)
	}

	// 跑过 → lastRun + interval
	lastRun := 500.0
	signal = TakeoverSignal{
		Now: now, ScheduleKind: TakeoverKindInterval,
		IntervalSeconds: 3600, LastRunAt: &lastRun,
	}
	due = NextDueAt(signal)
	if due == nil || *due != 4100 {
		t.Fatalf("应返回 4100：%v", due)
	}

	// **间隔不足 15 分钟 → nil**
	signal = TakeoverSignal{
		Now: now, ScheduleKind: TakeoverKindInterval, IntervalSeconds: 600,
	}
	if due := NextDueAt(signal); due != nil {
		t.Fatalf("间隔不足应返回 nil：%v", *due)
	}
}

func TestNextDueAtUnknownKind(t *testing.T) {
	signal := TakeoverSignal{Now: 1000, ScheduleKind: "weekly"}

	if due := NextDueAt(signal); due != nil {
		t.Fatalf("未知类型应返回 nil：%v", *due)
	}
}

// ---------- 决策 ----------

// makeRunnableSignal 构造一个「应该运行」的信号。
func makeRunnableSignal() TakeoverSignal {
	// now 要大于 lastRun + interval（= 4100），否则调度未到期。
	now := 10000.0
	lastRun := 500.0

	return TakeoverSignal{
		Now:              now,
		UserEnabled:      true,
		SessionEnabled:   true,
		ScheduleKind:     TakeoverKindInterval,
		IntervalSeconds:  3600, // 上次 500，下次 4100，now 1000 已过期
		LastRunAt:        &lastRun,
		DailyTokenBudget: 100000,
		TokensUsedToday:  1000,
		IdleMinutes:      10,
		HasPendingWork:   true,
	}
}

func TestDecideTakeoverRun(t *testing.T) {
	signal := makeRunnableSignal()

	decision := DecideTakeover(signal)

	if !decision.Run {
		t.Fatalf("应运行：%+v", decision)
	}
	if decision.Detail != "proceed" {
		t.Fatalf("详情不对：%q", decision.Detail)
	}
}

// **11 道检查，顺序不可换**。
func TestDecideTakeoverDisabled(t *testing.T) {
	signal := makeRunnableSignal()

	// 用户层面关闭
	signal.UserEnabled = false
	decision := DecideTakeover(signal)
	if decision.Reason != SkipDisabled {
		t.Fatalf("应是 disabled：%q", decision.Reason)
	}
	if !strings.Contains(decision.Detail, "user-level") {
		t.Fatalf("应说明层面：%q", decision.Detail)
	}

	// 会话层面关闭
	signal = makeRunnableSignal()
	signal.SessionEnabled = false
	decision = DecideTakeover(signal)
	if decision.Reason != SkipDisabled {
		t.Fatalf("应是 disabled：%q", decision.Reason)
	}
	if !strings.Contains(decision.Detail, "session-level") {
		t.Fatalf("应说明层面：%q", decision.Detail)
	}
}

// **熔断检查在调度之前**：熔断的会话不看时间。
func TestDecideTakeoverMelted(t *testing.T) {
	// 有 melt_state
	signal := makeRunnableSignal()
	signal.MeltState = MeltErrors
	decision := DecideTakeover(signal)

	if decision.Reason != SkipMelted {
		t.Fatalf("应是 melted：%q", decision.Reason)
	}
	if !strings.Contains(decision.Detail, "manual reset required") {
		t.Fatalf("应说明需人工重置：%q", decision.Detail)
	}
	// **熔断不是正常跳过**
	if decision.Benign() {
		t.Fatal("熔断不该是正常跳过")
	}

	// 连续失败过多
	signal = makeRunnableSignal()
	signal.ConsecutiveFailures = MeltAfterFailures
	decision = DecideTakeover(signal)
	if decision.Reason != SkipMelted {
		t.Fatalf("应是 melted：%q", decision.Reason)
	}
	if !strings.Contains(decision.Detail, "consecutive failures") {
		t.Fatalf("应说明失败次数：%q", decision.Detail)
	}
}

func TestDecideTakeoverCooldown(t *testing.T) {
	signal := makeRunnableSignal()
	// 冷却时刻必须在 now（10000）之后。
	cooldown := 20000.0
	signal.CooldownUntil = &cooldown

	decision := DecideTakeover(signal)

	if decision.Reason != SkipCooldown {
		t.Fatalf("应是 cooldown：%q", decision.Reason)
	}
	if decision.DueAt == nil || *decision.DueAt != 20000 {
		t.Fatalf("应给出下次时间：%v", decision.DueAt)
	}
	// 冷却算正常跳过
	if !decision.Benign() {
		t.Fatal("冷却应是正常跳过")
	}
}

func TestDecideTakeoverNotDue(t *testing.T) {
	// 调度未到期
	signal := makeRunnableSignal()
	lastRun := 9500.0 // 下次 13100，now 10000 未到
	signal.LastRunAt = &lastRun

	decision := DecideTakeover(signal)

	if decision.Reason != SkipNotDue {
		t.Fatalf("应是 not_due：%q", decision.Reason)
	}
	if !strings.Contains(decision.Detail, "not due yet") {
		t.Fatalf("应说明：%q", decision.Detail)
	}

	// 调度耗尽（一次性已跑过）
	onceAt := 800.0
	signal = makeRunnableSignal()
	signal.ScheduleKind = TakeoverKindOnce
	signal.OnceAt = &onceAt
	signal.LastRunAt = &onceAt

	decision = DecideTakeover(signal)
	if decision.Reason != SkipNotDue {
		t.Fatalf("应是 not_due：%q", decision.Reason)
	}
	if !strings.Contains(decision.Detail, "exhausted") {
		t.Fatalf("应说明耗尽：%q", decision.Detail)
	}
}

// **预算未配置是 fail-closed**：当成没有预算，而不是无限预算。
func TestDecideTakeoverBudgetNotConfigured(t *testing.T) {
	signal := makeRunnableSignal()
	signal.DailyTokenBudget = 0

	decision := DecideTakeover(signal)

	if decision.Reason != SkipBudget {
		t.Fatalf("应是 budget：%q", decision.Reason)
	}
	if !strings.Contains(decision.Detail, "not configured") {
		t.Fatalf("应说明未配置：%q", decision.Detail)
	}

	// 负数也一样
	signal.DailyTokenBudget = -100
	decision = DecideTakeover(signal)
	if decision.Reason != SkipBudget {
		t.Fatalf("负数也应 budget：%q", decision.Reason)
	}
}

func TestDecideTakeoverBudgetExhausted(t *testing.T) {
	signal := makeRunnableSignal()
	signal.TokensUsedToday = 100000

	decision := DecideTakeover(signal)

	if decision.Reason != SkipBudget {
		t.Fatalf("应是 budget：%q", decision.Reason)
	}
	if !strings.Contains(decision.Detail, "exhausted") {
		t.Fatalf("应说明耗尽：%q", decision.Detail)
	}
	if !strings.Contains(decision.Detail, "100000/100000") {
		t.Fatalf("应含数字：%q", decision.Detail)
	}
}

// **预算检查在锁之前**：没钱就不用抢锁。
func TestDecideTakeoverBusy(t *testing.T) {
	signal := makeRunnableSignal()
	signal.HasActiveRun = true

	decision := DecideTakeover(signal)

	if decision.Reason != SkipBusy {
		t.Fatalf("应是 busy：%q", decision.Reason)
	}
	if !strings.Contains(decision.Detail, "session lock") {
		t.Fatalf("应说明锁：%q", decision.Detail)
	}
}

func TestDecideTakeoverUserActive(t *testing.T) {
	signal := makeRunnableSignal()
	recent := signal.Now - 60 // 1 分钟前
	signal.PresenceAt = &recent
	signal.IdleMinutes = 10

	decision := DecideTakeover(signal)

	if decision.Reason != SkipUserActive {
		t.Fatalf("应是 user_active：%q", decision.Reason)
	}
	if !strings.Contains(decision.Detail, "user active") {
		t.Fatalf("应说明：%q", decision.Detail)
	}
}

func TestDecideTakeoverIdle(t *testing.T) {
	signal := makeRunnableSignal()
	signal.HasPendingWork = false

	decision := DecideTakeover(signal)

	if decision.Reason != SkipIdle {
		t.Fatalf("应是 idle：%q", decision.Reason)
	}
	if !strings.Contains(decision.Detail, "no pending work") {
		t.Fatalf("应说明：%q", decision.Detail)
	}
}

// ---------- 熔断判断 ----------

// **先看错误再看预算**：错误更根本。
func TestShouldMelt(t *testing.T) {
	// 失败过多
	if got := ShouldMelt(3, 0, 100000); got != MeltErrors {
		t.Fatalf("应是 errors：%q", got)
	}

	// 预算耗尽
	if got := ShouldMelt(0, 100000, 100000); got != MeltBudget {
		t.Fatalf("应是 budget：%q", got)
	}

	// 两者都满足时，错误优先
	if got := ShouldMelt(3, 100000, 100000); got != MeltErrors {
		t.Fatalf("错误应优先：%q", got)
	}

	// 都没满足
	if got := ShouldMelt(1, 1000, 100000); got != "" {
		t.Fatalf("不该熔断：%q", got)
	}

	// 预算未配置时不熔断
	if got := ShouldMelt(0, 1000, 0); got != "" {
		t.Fatalf("预算未配置不该熔断：%q", got)
	}
}

// ---------- 工具模式 ----------

// **`yolo` 被降级为 `auto`**——这是整个文件里最重要的安全规则。
func TestSafeToolsMode(t *testing.T) {
	// **yolo → auto**
	if got := SafeToolsMode("yolo"); got != UnattendedFallbackMode {
		t.Fatalf("yolo 应降级为 auto，实际 %q", got)
	}

	// ask 与 auto 保留
	if got := SafeToolsMode("ask"); got != ToolsModeAsk {
		t.Fatalf("ask 应保留：%q", got)
	}
	if got := SafeToolsMode("auto"); got != ToolsModeAuto {
		t.Fatalf("auto 应保留：%q", got)
	}

	// 空与其他值 → auto
	for _, raw := range []string{"", "  ", "manual", "unknown"} {
		if got := SafeToolsMode(raw); got != UnattendedFallbackMode {
			t.Errorf("%q 应回落到 auto，实际 %q", raw, got)
		}
	}

	// 前后空白
	if got := SafeToolsMode("  ask  "); got != ToolsModeAsk {
		t.Fatalf("应去空白：%q", got)
	}
}

// ---------- 中断 ----------

// **一次性调度中断后永不运行**。
func TestApplyInterruptOnce(t *testing.T) {
	signal := TakeoverSignal{ScheduleKind: TakeoverKindOnce}

	got := ApplyInterrupt(signal, 1000)

	if !math.IsInf(got, 1) {
		t.Fatalf("一次性中断后应是正无穷，实际 %v", got)
	}
}

// 循环调度冷却一个周期。
func TestApplyInterruptInterval(t *testing.T) {
	signal := TakeoverSignal{
		ScheduleKind:    TakeoverKindInterval,
		IntervalSeconds: 3600,
	}

	got := ApplyInterrupt(signal, 1000)

	if got != 4600 {
		t.Fatalf("应是 4600，实际 %v", got)
	}
}

// 间隔无效时也是永不运行。
func TestApplyInterruptInvalidInterval(t *testing.T) {
	signal := TakeoverSignal{
		ScheduleKind:    TakeoverKindInterval,
		IntervalSeconds: 600, // 不足 15 分钟
	}

	got := ApplyInterrupt(signal, 1000)

	if !math.IsInf(got, 1) {
		t.Fatalf("间隔无效应是正无穷，实际 %v", got)
	}
}

// ---------- 调度校验 ----------

func TestValidateScheduleOnce(t *testing.T) {
	now := 1000.0

	// 合法
	onceAt := now + 3600
	errors := ValidateSchedule(TakeoverKindOnce, &onceAt, nil, now)
	if len(errors) != 0 {
		t.Fatalf("不该有错误：%v", errors)
	}

	// 缺 once_at
	errors = ValidateSchedule(TakeoverKindOnce, nil, nil, now)
	if len(errors) != 1 {
		t.Fatalf("应有 1 个错误：%v", errors)
	}
	if !strings.Contains(errors[0], "required") {
		t.Fatalf("应说明必需：%v", errors)
	}

	// 在过去
	past := now - 100
	errors = ValidateSchedule(TakeoverKindOnce, &past, nil, now)
	if len(errors) != 1 || !strings.Contains(errors[0], "future") {
		t.Fatalf("应说明要在未来：%v", errors)
	}

	// **超过 24 小时**
	far := now + MaxOnceHorizonSeconds + 1
	errors = ValidateSchedule(TakeoverKindOnce, &far, nil, now)
	if len(errors) != 1 || !strings.Contains(errors[0], "24 hours") {
		t.Fatalf("应说明 24 小时限制：%v", errors)
	}

	// 恰好 24 小时
	exact := now + MaxOnceHorizonSeconds
	errors = ValidateSchedule(TakeoverKindOnce, &exact, nil, now)
	if len(errors) != 0 {
		t.Fatalf("恰好 24 小时应通过：%v", errors)
	}
}

func TestValidateScheduleInterval(t *testing.T) {
	now := 1000.0

	// 合法
	errors := ValidateSchedule(TakeoverKindInterval, nil, float64(3600), now)
	if len(errors) != 0 {
		t.Fatalf("不该有错误：%v", errors)
	}

	// 恰好下限
	errors = ValidateSchedule(TakeoverKindInterval, nil, float64(MinIntervalSeconds), now)
	if len(errors) != 0 {
		t.Fatalf("恰好下限应通过：%v", errors)
	}

	// 不足
	errors = ValidateSchedule(TakeoverKindInterval, nil, float64(600), now)
	if len(errors) != 1 {
		t.Fatalf("应有 1 个错误：%v", errors)
	}
	if !strings.Contains(errors[0], ">= 900") {
		t.Fatalf("应说明下限：%v", errors)
	}

	// 字符串输入
	errors = ValidateSchedule(TakeoverKindInterval, nil, "3600", now)
	if len(errors) != 0 {
		t.Fatalf("字符串应被接受：%v", errors)
	}

	// 非数字输入
	errors = ValidateSchedule(TakeoverKindInterval, nil, "abc", now)
	if len(errors) != 1 {
		t.Fatalf("非数字应报错：%v", errors)
	}
}

func TestValidateScheduleUnknownKind(t *testing.T) {
	errors := ValidateSchedule("weekly", nil, nil, 1000)

	if len(errors) != 1 {
		t.Fatalf("应有 1 个错误：%v", errors)
	}
	if !strings.Contains(errors[0], "must be one of") {
		t.Fatalf("应说明合法值：%v", errors)
	}
	// 应列出两个合法值
	if !strings.Contains(errors[0], "interval") || !strings.Contains(errors[0], "once") {
		t.Fatalf("应列出类型：%v", errors)
	}
}

// ---------- 字典 ----------

func TestTakeoverDecisionDict(t *testing.T) {
	// 运行
	dueAt := 1000.0
	decision := TakeoverDecision{Run: true, DueAt: &dueAt, Detail: "proceed"}
	dict := decision.Dict()

	if dict["run"] != true {
		t.Fatalf("run 不对：%v", dict)
	}
	if dict["benign"] != true {
		t.Fatalf("benign 不对：%v", dict)
	}

	// 熔断
	melted := TakeoverDecision{Reason: SkipMelted, Detail: "熔断了"}
	meltedDict := melted.Dict()
	if meltedDict["benign"] != false {
		t.Fatalf("熔断不该是 benign：%v", meltedDict)
	}
	if meltedDict["reason"] != SkipMelted {
		t.Fatalf("reason 不对：%v", meltedDict)
	}

	// 空 DueAt 不输出
	noDue := TakeoverDecision{Reason: SkipDisabled}
	if _, exists := noDue.Dict()["due_at"]; exists {
		t.Fatal("空 DueAt 不该输出")
	}
}

func TestDefaultSignal(t *testing.T) {
	signal := DefaultSignal(1000)

	// **安全默认**：全部关闭
	if decision := DecideTakeover(signal); decision.Reason != SkipDisabled {
		t.Fatalf("默认应是 disabled：%q", decision.Reason)
	}
	if signal.IdleMinutes != 10 {
		t.Fatalf("默认空闲窗口应为 10：%d", signal.IdleMinutes)
	}
}

// ---------- 端到端 ----------

// 完整的接管生命周期：校验配置 → 决策 → 中断 → 再决策。
func TestTakeoverEndToEnd(t *testing.T) {
	now := 10000.0

	// 1. 校验配置
	errors := ValidateSchedule(TakeoverKindInterval, nil, float64(3600), now)
	if len(errors) != 0 {
		t.Fatalf("配置应合法：%v", errors)
	}

	// 2. 构造信号
	lastRun := now - 4000 // 下次 3600 秒后到期
	signal := TakeoverSignal{
		Now:              now,
		UserEnabled:      true,
		SessionEnabled:   true,
		ScheduleKind:     TakeoverKindInterval,
		IntervalSeconds:  3600,
		LastRunAt:        &lastRun,
		DailyTokenBudget: 200000,
		TokensUsedToday:  50000,
		IdleMinutes:      10,
		HasPendingWork:   true,
	}

	// 3. 决策——已到期且条件满足
	decision := DecideTakeover(signal)
	if !decision.Run {
		t.Fatalf("应运行：%+v", decision)
	}

	// 4. 模拟连续失败熔断
	signal.ConsecutiveFailures = 3
	decision = DecideTakeover(signal)
	if decision.Reason != SkipMelted {
		t.Fatalf("应熔断：%q", decision.Reason)
	}
	if decision.Benign() {
		t.Fatal("熔断不该是正常跳过")
	}

	// 5. 中断后的冷却
	melted := ApplyInterrupt(signal, now)
	if melted != now+3600 {
		t.Fatalf("中断后应是 now+3600，实际 %v", melted)
	}
}

// 无人值守的工具模式降级链路。
func TestTakeoverToolsModeSafety(t *testing.T) {
	// 用户在有人的时候用 yolo
	userMode := "yolo"

	// 无人值守时必须降级
	safeMode := SafeToolsMode(userMode)

	if safeMode == UnattendedUnsafeMode {
		t.Fatal("yolo 在无人值守时必须降级")
	}
	if safeMode != UnattendedFallbackMode {
		t.Fatalf("应降级到 auto：%q", safeMode)
	}

	// 降级后的模式能通过 guards 的解析
	// （auto 是合法模式，yolo 不是）
	if safeMode != ToolsModeAuto && safeMode != ToolsModeAsk {
		t.Fatalf("降级后应是合法模式：%q", safeMode)
	}
}

// 预算相关的一条完整判断链。
func TestTakeoverBudgetChain(t *testing.T) {
	now := 5000.0
	budget := 100000
	used := 95000

	// 还剩 5000，不够跑一次（预估 30000）
	remaining := budget - used
	if remaining >= EstimatedRunTokens {
		t.Fatal("测试前提：剩余应不足一次运行")
	}

	// 但 decide 只看 used >= budget
	signal := makeRunnableSignal()
	signal.Now = now
	signal.DailyTokenBudget = budget
	signal.TokensUsedToday = used

	decision := DecideTakeover(signal)
	// 未耗尽，所以不因预算跳过
	if decision.Reason == SkipBudget {
		t.Fatalf("未耗尽不该 budget：%+v", decision)
	}

	// **注意**：剩余的 5000 不够一次运行，但 decide 不检查这个。
	// 预估 token 由调用方自行判断——decide 只负责硬性预算上限。
}
