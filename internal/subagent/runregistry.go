package subagent

import (
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 运行注册表与看门狗的常量。对应 subagent/registry.py:15-23。
const (
	// RunDefaultIdleTimeout 是判空闲的默认秒数。
	//
	// 300：5 分钟没有任何事件。子代理每个工具调用都会 touch，
	// 5 分钟不动基本可以确定卡死了。
	RunDefaultIdleTimeout = 300
	// RunDefaultMaxRuntime 是单次运行的默认总时长上限。
	//
	// 1800：30 分钟。即使一直在产出，也到了该收敛的时候。
	RunDefaultMaxRuntime = 1800
	// RunWatchdogInterval 是看门狗的巡检间隔。
	//
	// 60：比最短的超时（300）小很多，不会漏判；
	// 也不用更密——巡检要遍历全表。
	RunWatchdogInterval = 60
)

// 取消原因码。
const (
	// CancelReasonUser 表示用户主动取消。
	CancelReasonUser = "cancelled_by_user"
	// CancelReasonSession 表示整个会话被取消。
	CancelReasonSession = "cancelled_by_session"
	// CancelReasonParent 表示父运行被取消。
	CancelReasonParent = "parent_cancelled"
	// CancelReasonIdle 表示空闲超时。
	CancelReasonIdle = "idle_timeout"
	// CancelReasonMaxRuntime 表示总时长超限。
	CancelReasonMaxRuntime = "max_runtime"
)

// CancelReasonShortcuts 是短名到原因码的映射。
var CancelReasonShortcuts = map[string]string{
	"user":    CancelReasonUser,
	"session": CancelReasonSession,
	"parent":  CancelReasonParent,
	"idle":    CancelReasonIdle,
	"timeout": CancelReasonMaxRuntime,
}

// ResolveCancelReason 把短名或原因码归一。
//
// **未知值原样返回**：调用方可能直接传原因码，
// 也可能是将来新增的原因；吞掉或替换会丢失诊断信息。
func ResolveCancelReason(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return CancelReasonUser
	}
	if mapped, ok := CancelReasonShortcuts[trimmed]; ok {
		return mapped
	}
	return trimmed
}

// RunHandle 是一次运行句柄。
//
// 对应 RunHandle。**Task 用函数指针代替**：Go 的任务是
// goroutine，由 Done 判定是否结束、Cancel 请求取消。
type RunHandle struct {
	RunID       string
	SessionID   string
	TenantID    int
	Profile     string
	StartedAt   float64
	LastEventAt float64
	Reason      string

	// done 报告任务是否已结束。
	done func() bool
	// cancel 请求取消任务。
	cancel func()
}

// RunActiveView 是运行的一行快照。
type RunActiveView struct {
	RunID     string
	SessionID string
	Profile   string
	ElapsedS  float64
	IdleS     float64
}

// Dict 转成对外字典。
func (v RunActiveView) Dict() map[string]any {
	out := map[string]any{
		"run_id":     v.RunID,
		"session_id": v.SessionID,
		"profile":    v.Profile,
		"elapsed_s":  v.ElapsedS,
		"idle_s":     v.IdleS,
	}
	return out
}

// RunRegistry 是内存中的运行注册表。
type RunRegistry struct {
	mu        sync.Mutex
	runs      map[string]*RunHandle
	bySession map[string]map[string]struct{}
	now       func() float64
}

// NewRunRegistry 返回一个空注册表。
func NewRunRegistry() *RunRegistry {
	return &RunRegistry{
		runs:      map[string]*RunHandle{},
		bySession: map[string]map[string]struct{}{},
		now:       func() float64 { return float64(time.Now().UnixNano()) / 1e9 },
	}
}

// SetClock 注入时钟（测试用）。
func (r *RunRegistry) SetClock(clock func() float64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if clock != nil {
		r.now = clock
	}
}

// Register 登记一次运行。
//
// 对应 register。**空 run_id 直接返回**：没有标识的句柄
// 之后既查不到也取消不了，登记它只是泄漏。
//
// 按会话建索引，让 `cancel_session` 不必全表扫描。
func (r *RunRegistry) Register(handle *RunHandle) {
	if handle == nil || handle.RunID == "" {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	handle.StartedAt = now
	handle.LastEventAt = now
	r.runs[handle.RunID] = handle

	if handle.SessionID != "" {
		ids := r.bySession[handle.SessionID]
		if ids == nil {
			ids = map[string]struct{}{}
			r.bySession[handle.SessionID] = ids
		}
		ids[handle.RunID] = struct{}{}
	}
}

// Unregister 注销一次运行。
//
// 对应 unregister。**会话集合空了要删掉键**：否则
// 已结束的会话会在索引里永久占位，索引随会话数单调增长。
func (r *RunRegistry) Unregister(runID string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	handle, exists := r.runs[runID]
	if !exists {
		return
	}
	delete(r.runs, runID)

	if handle.SessionID != "" {
		if ids, ok := r.bySession[handle.SessionID]; ok {
			delete(ids, runID)
			if len(ids) == 0 {
				delete(r.bySession, handle.SessionID)
			}
		}
	}
}

// Touch 标记一次活动。
func (r *RunRegistry) Touch(runID string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if handle, exists := r.runs[runID]; exists {
		handle.LastEventAt = r.now()
	}
}

// IsActive 判断运行是否仍在进行。
//
// 对应 is_active。**两个条件**：存在 且 任务未结束。
//
// 已结束但还没注销的句柄仍是 active=false——注销是
// 上层调用的，可能延迟。
func (r *RunRegistry) IsActive(runID string) bool {
	if runID == "" {
		return false
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	handle, exists := r.runs[runID]
	if !exists {
		return false
	}
	if handle.done == nil {
		return true
	}
	return !handle.done()
}

// Cancel 取消一次运行。
//
// 对应 cancel。**先记原因再取消**：取消是异步的，
// 原因必须先落到句柄上，之后 `ReasonOf` 才读得到。
func (r *RunRegistry) Cancel(runID, reason string) bool {
	r.mu.Lock()
	handle, exists := r.runs[runID]
	if exists {
		handle.Reason = ResolveCancelReason(reason)
	}
	cancelFunc := (*func())(nil)
	if handle != nil {
		cancelFunc = &handle.cancel
	}
	r.mu.Unlock()

	if !exists {
		return false
	}
	// **锁外调用 cancel**：它可能触发回调重新进入本注册表
	if cancelFunc != nil && *cancelFunc != nil {
		(*cancelFunc)()
	}
	return true
}

// CancelSession 取消一个会话的全部运行，返回成功条数。
//
// 对应 cancel_session。**逐条计数而不是返回会话的成员数**：
// 有些运行可能已消失，报「取消了 5 个」比「会话有 5 个」诚实。
func (r *RunRegistry) CancelSession(sessionID, reason string) int {
	if sessionID == "" {
		return 0
	}

	r.mu.Lock()
	ids := make([]string, 0, len(r.bySession[sessionID]))
	for runID := range r.bySession[sessionID] {
		ids = append(ids, runID)
	}
	r.mu.Unlock()

	cancelled := 0
	for _, runID := range ids {
		if r.Cancel(runID, reason) {
			cancelled++
		}
	}
	return cancelled
}

// ReasonOf 返回取消原因。
func (r *RunRegistry) ReasonOf(runID string) string {
	r.mu.Lock()
	defer r.mu.Unlock()

	if handle, exists := r.runs[runID]; exists {
		return handle.Reason
	}
	return ""
}

// ListActive 列出运行快照。
//
// 对应 list_active。**按 run_id 排序**：Go 的 map 遍历无序，
// 不排序会让输出在两次调用间抖动。
//
// 时间保留 1 位小数——毫秒精度对这个用途没有意义。
func (r *RunRegistry) ListActive(sessionID string) []RunActiveView {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	views := make([]RunActiveView, 0, len(r.runs))
	for runID, handle := range r.runs {
		if sessionID != "" && handle.SessionID != sessionID {
			continue
		}
		views = append(views, RunActiveView{
			RunID:     runID,
			SessionID: handle.SessionID,
			Profile:   handle.Profile,
			ElapsedS:  roundToTenth(now - handle.StartedAt),
			IdleS:     roundToTenth(now - handle.LastEventAt),
		})
	}
	sort.SliceStable(views, func(i, j int) bool {
		return views[i].RunID < views[j].RunID
	})
	return views
}

// roundToTenth 保留 1 位小数。
//
// **不用 Python 的 round 语义**（银行家舍入）：Go 这里是
// 四舍五入远离零。差异只影响恰好 x.x5 的边界，
// 而这个值只用于展示。
func roundToTenth(value float64) float64 {
	return math.Round(value*10) / 10
}

// WatchdogTick 巡检并取消超限的运行。
//
// 对应 watchdog_tick。**三条语义**：
//
//  1. **两个阈值都 <=0 时整体短路**：不做任何遍历
//  2. **idle 优先于 max_runtime**（elif）：一个既空闲又超时的
//     运行记 idle——那是更具体的诊断，能指向「卡住了」
//     而不是笼统的「太久了」
//  3. 返回实际被取消的 run_id 列表
//
// 第 1 条意味着「关掉看门狗」是配置两个 0，而不是一个
// 特殊开关——少一个状态就少一类 bug。
func (r *RunRegistry) WatchdogTick(idleTimeout, maxRuntime int, nowOverride *float64) []string {
	if idleTimeout <= 0 && maxRuntime <= 0 {
		return nil
	}

	r.mu.Lock()
	timestamp := r.now()
	if nowOverride != nil {
		timestamp = *nowOverride
	}

	type victim struct {
		runID  string
		reason string
	}
	victims := make([]victim, 0)

	for runID, handle := range r.runs {
		reason := ""
		if idleTimeout > 0 && timestamp-handle.LastEventAt > float64(idleTimeout) {
			reason = CancelReasonIdle
		} else if maxRuntime > 0 && timestamp-handle.StartedAt > float64(maxRuntime) {
			reason = CancelReasonMaxRuntime
		}
		if reason == "" {
			continue
		}
		victims = append(victims, victim{runID: runID, reason: reason})
	}
	r.mu.Unlock()

	sort.SliceStable(victims, func(i, j int) bool {
		return victims[i].runID < victims[j].runID
	})

	fired := make([]string, 0, len(victims))
	for _, v := range victims {
		if r.Cancel(v.runID, v.reason) {
			fired = append(fired, v.runID)
		}
	}
	return fired
}

// Size 返回登记数量。
func (r *RunRegistry) Size() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.runs)
}

// SessionSize 返回某个会话的登记数量。
func (r *RunRegistry) SessionSize(sessionID string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.bySession[sessionID])
}

// RunRegistrySettings 是看门狗的配置。
type RunRegistrySettings struct {
	IdleTimeout int
	MaxRuntime  int
}

// ResolveRunRegistrySettings 从环境变量解析看门狗配置。
//
// 对应 `_env_int` 的两处调用。**每项都夹到 >=0**：
// 负值等于关掉该项，不是报错。
func ResolveRunRegistrySettings(lookup func(string) string) RunRegistrySettings {
	if lookup == nil {
		lookup = os.Getenv
	}
	return RunRegistrySettings{
		IdleTimeout: envNonNegative(lookup, "SUBAGENT_IDLE_TIMEOUT", RunDefaultIdleTimeout),
		MaxRuntime:  envNonNegative(lookup, "SUBAGENT_MAX_RUNTIME", RunDefaultMaxRuntime),
	}
}

// envNonNegative 读取非负整数环境变量。
func envNonNegative(lookup func(string) string, name string, fallback int) int {
	raw := strings.TrimSpace(lookup(name))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	if value < 0 {
		return 0
	}
	return value
}

// DescribeRunRegistry 返回注册表的一行描述。
func DescribeRunRegistry(registry *RunRegistry, sessionID string) string {
	views := registry.ListActive(sessionID)
	if sessionID == "" {
		return fmt.Sprintf("subagent runs: %d active", len(views))
	}
	return fmt.Sprintf("subagent runs for %s: %d active", sessionID, len(views))
}
