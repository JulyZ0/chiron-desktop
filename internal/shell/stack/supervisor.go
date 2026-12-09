package stack

// supervisor.go：崩溃自愈，对应 supervisor.cjs（1:1 行为）。
//
// 规则照抄源文件，不做「更聪明」的调整：
//   - 退避序列 1s/2s/4s，末位复用；
//   - 单次存活满 stableMs 才把重启计数归零；
//   - 滑动窗口内崩溃次数到上限判 crash-loop，重启预算用尽判 budget-exhausted；
//   - 重启失败会当作「又一次非预期退出」再进一轮（源文件是同名递归，这里写成循环）。

import (
	"strconv"
	"sync"
	"time"
)

// 默认值与 supervisor.cjs:3-10 一致。
const (
	DefaultMaxRestarts        = 3
	DefaultStableWindow       = 60 * time.Second
	DefaultCrashWindow        = 10 * time.Minute
	DefaultMaxCrashesInWindow = 3
)

// DefaultBackoff 是默认退避序列（supervisor.cjs:3）。
var DefaultBackoff = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}

// ExitInfo 描述一次非预期退出。
type ExitInfo struct {
	Code       *int
	Signal     string
	StderrTail string
	At         time.Time
	// Reason 由监督器在放弃自愈时填入（crash-loop / budget-exhausted）。
	Reason          string
	CrashesInWindow int
}

// RestartOutcome 是重启回调的结果，对应源文件里的 `result.ok` / `reason` / `message`。
type RestartOutcome struct {
	OK      bool
	Reason  string
	Message string
}

// ExitHandling 是 HandleExit 的返回值。
type ExitHandling struct {
	Action          string // ignored / give-up / restart
	Reason          string
	Restarts        int
	Attempt         int
	CrashesInWindow int
}

// SupervisorOptions 与 createSupervisor 的入参一一对应。
// 零值字段走默认值；测试可以注入 Now 与 MaxRestarts 等。
type SupervisorOptions struct {
	Restart            func(role string, attempt int, info ExitInfo) (RestartOutcome, error)
	OnGiveUp           func(role string, info ExitInfo)
	Backoff            []time.Duration
	MaxRestarts        int
	Stable             time.Duration
	CrashWindow        time.Duration
	MaxCrashesInWindow int
	Now                func() time.Time
	Logf               func(string)
}

type supervisorSlot struct {
	restarts int
	upSince  *time.Time
	pending  bool
	crashes  []time.Time
	stopped  bool
}

// Supervisor 是 createSupervisor 的 Go 版本。
type Supervisor struct {
	mu  sync.Mutex
	opt SupervisorOptions

	active bool
	slots  map[string]*supervisorSlot
	stopCh chan struct{}
	once   sync.Once
}

// NewSupervisor 构造监督器，restart 回调必填（对应源文件的 throw）。
func NewSupervisor(opt SupervisorOptions) *Supervisor {
	if opt.Restart == nil {
		panic("stack: NewSupervisor 需要 restart 回调")
	}
	if len(opt.Backoff) == 0 {
		opt.Backoff = DefaultBackoff
	}
	if opt.MaxRestarts == 0 {
		opt.MaxRestarts = DefaultMaxRestarts
	}
	if opt.Stable == 0 {
		opt.Stable = DefaultStableWindow
	}
	if opt.CrashWindow == 0 {
		opt.CrashWindow = DefaultCrashWindow
	}
	if opt.MaxCrashesInWindow == 0 {
		opt.MaxCrashesInWindow = DefaultMaxCrashesInWindow
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.Logf == nil {
		opt.Logf = func(string) {}
	}
	return &Supervisor{
		opt:    opt,
		active: true,
		slots:  make(map[string]*supervisorSlot),
		stopCh: make(chan struct{}),
	}
}

func (s *Supervisor) slot(role string) *supervisorSlot {
	slot, ok := s.slots[role]
	if !ok {
		slot = &supervisorSlot{}
		s.slots[role] = slot
	}
	return slot
}

// MarkAlive 记录「角色从此刻起活着」，对应 markAlive。
func (s *Supervisor) MarkAlive(role string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.opt.Now()
	s.slot(role).upSince = &now
}

// Stop 停掉监督器并中断正在进行的退避等待（对应 stop()）。
func (s *Supervisor) Stop() {
	s.mu.Lock()
	s.active = false
	s.mu.Unlock()
	s.once.Do(func() { close(s.stopCh) })
}

func (s *Supervisor) isActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active
}

func (s *Supervisor) sleep(d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-s.stopCh:
	}
}

// HandleExit 是 handleExit 的等价实现：失败重启会继续进入下一轮（源文件是递归）。
func (s *Supervisor) HandleExit(role string, info ExitInfo) ExitHandling {
	for {
		handling, again := s.handleOnce(role, info)
		if !again {
			return handling
		}
	}
}

func (s *Supervisor) handleOnce(role string, info ExitInfo) (ExitHandling, bool) {
	s.mu.Lock()
	if !s.active {
		s.mu.Unlock()
		return ExitHandling{Action: "ignored", Reason: "stopped"}, false
	}
	slot := s.slot(role)
	if slot.stopped {
		s.mu.Unlock()
		return ExitHandling{Action: "ignored", Reason: "gave-up"}, false
	}
	if slot.pending {
		s.mu.Unlock()
		return ExitHandling{Action: "ignored", Reason: "pending"}, false
	}

	now := s.opt.Now()
	kept := slot.crashes[:0]
	for _, ts := range slot.crashes {
		if now.Sub(ts) < s.opt.CrashWindow {
			kept = append(kept, ts)
		}
	}
	slot.crashes = append(kept, now)

	if slot.upSince != nil && now.Sub(*slot.upSince) >= s.opt.Stable {
		slot.restarts = 0
	}
	slot.upSince = nil

	windowHit := len(slot.crashes) >= s.opt.MaxCrashesInWindow
	if windowHit || slot.restarts >= s.opt.MaxRestarts {
		reason := "budget-exhausted"
		if windowHit {
			reason = "crash-loop"
		}
		slot.stopped = true
		crashes := len(slot.crashes)
		restarts := slot.restarts
		s.mu.Unlock()

		if reason == "crash-loop" {
			s.opt.Logf(role + ": " + strconv.Itoa(int(s.opt.CrashWindow/time.Minute)) + " 分钟内崩溃 " +
				strconv.Itoa(crashes) + " 次，判定为崩溃循环，停止自愈")
		} else {
			s.opt.Logf(role + ": 连续崩溃已达上限（" + strconv.Itoa(s.opt.MaxRestarts) + " 次），不再重启")
		}
		giveUp := info
		giveUp.Reason = reason
		giveUp.CrashesInWindow = crashes
		if s.opt.OnGiveUp != nil {
			s.opt.OnGiveUp(role, giveUp)
		}
		return ExitHandling{Action: "give-up", Restarts: restarts, Reason: reason, CrashesInWindow: crashes}, false
	}

	attempt := slot.restarts + 1
	idx := slot.restarts
	if idx >= len(s.opt.Backoff) {
		idx = len(s.opt.Backoff) - 1
	}
	delay := s.opt.Backoff[idx]
	slot.restarts = attempt
	slot.pending = true
	s.mu.Unlock()

	s.opt.Logf(role + ": 非预期退出（code=" + formatCode(info.Code) + " signal=" + info.Signal + "），" +
		delay.String() + " 后第 " + strconv.Itoa(attempt) + " 次重启")
	s.sleep(delay)

	if !s.isActive() {
		s.clearPending(role)
		return ExitHandling{Action: "ignored", Reason: "stopped"}, false
	}

	outcome, err := s.opt.Restart(role, attempt, info)
	if err == nil && outcome.OK {
		s.MarkAlive(role)
		s.clearPending(role)
		s.opt.Logf(role + ": 第 " + strconv.Itoa(attempt) + " 次重启成功")
		return ExitHandling{Action: "restart", Attempt: attempt, Restarts: attempt}, false
	}

	reason := outcome.Reason
	if reason == "" {
		reason = outcome.Message
	}
	if err != nil {
		s.opt.Logf(role + ": 第 " + strconv.Itoa(attempt) + " 次重启抛错（" + err.Error() + "）")
	} else {
		if reason == "" {
			reason = "unknown"
		}
		s.opt.Logf(role + ": 第 " + strconv.Itoa(attempt) + " 次重启失败（" + reason + "）")
	}
	s.clearPending(role)
	// 源文件在此处递归 handleExit(role, {restartFailed:true})，循环等价。
	return ExitHandling{}, true
}

func (s *Supervisor) clearPending(role string) {
	s.mu.Lock()
	s.slot(role).pending = false
	s.mu.Unlock()
}

// Snapshot 对应 snapshot(role)。
type Snapshot struct {
	Restarts        int  `json:"restarts"`
	Pending         bool `json:"pending"`
	Active          bool `json:"active"`
	Stopped         bool `json:"stopped"`
	CrashesInWindow int  `json:"crashesInWindow"`
}

func (s *Supervisor) Snapshot(role string) Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := s.slot(role)
	return Snapshot{
		Restarts:        slot.restarts,
		Pending:         slot.pending,
		Active:          s.active,
		Stopped:         slot.stopped,
		CrashesInWindow: len(slot.crashes),
	}
}

func formatCode(code *int) string {
	if code == nil {
		return "null"
	}
	return strconv.Itoa(*code)
}
