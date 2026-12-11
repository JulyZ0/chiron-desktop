// autolock.go 迁移 `desktop:auto-lock`（main.cjs:675 registerAutoLock）。
//
// 源实现挂的是 Electron powerMonitor 的 lock-screen / suspend / resume 三个事件，
// Wails v3.1.0 没有等价的会话事件 API（inventory 缺口表里没有列它，因为
// 2a 的 window 事件面不覆盖系统会话），所以这里用「轮询会话状态」重建：
//
//   - 锁屏：输入桌面打不开（OpenInputDesktop 返回 ACCESS_DENIED）→ lock-screen
//   - 挂起/恢复：墙钟走了但开机计时没走 → 判定经历了一次睡眠，补发 suspend + resume
//
// 语义照抄源实现的两道前置条件：
//  1. 只有 local 模式才推（inventory A7：cloud 模式永不触发，且不保留半条推送路径）；
//  2. 只有第二因素启用时才推（源实现在事件发生时查 getStatus().enabled）。
package secure

import (
	"sync"
	"sync/atomic"
	"time"
)

// autoLockEventName 是推给前端的事件名。沿用原 IPC 通道名，P3 的 shim 直接按名订阅。
const autoLockEventName = "desktop:auto-lock"

const (
	// autoLockPollInterval 是轮询间隔：1–2 秒足够让锁屏遮罩「立刻」出现。
	autoLockPollInterval = 2 * time.Second
	// suspendGapThreshold 是「墙钟比开机计时多走这么多」就认定发生过睡眠。
	suspendGapThreshold = 30 * time.Second
)

// sessionSnapshot 是一次会话状态采样。
type sessionSnapshot struct {
	Locked       bool
	LockedKnown  bool
	UptimeMillis uint64
	Wall         time.Time
}

// sessionProbe 抽象「读一次会话状态」，平台实现在 autolock_windows.go / autolock_other.go。
type sessionProbe interface {
	Supported() bool
	Snapshot() (sessionSnapshot, error)
}

// autolockWatcher 把会话采样翻译成事件序列。
//
// 判定逻辑与平台无关，因此可以脱离 Windows 做单元测试（evaluate 是纯函数式的状态转移）。
type autolockWatcher struct {
	probe   sessionProbe
	onEvent func(reason string)

	stopCh chan struct{}
	done   chan struct{}
	once   sync.Once
	// running 表示 loop 协程已经起来：没起来时 Stop 不能等 done。
	running atomic.Bool

	// interval 默认为 autoLockPollInterval；测试里可以调小。
	interval time.Duration

	wasLocked  bool
	primed     bool
	lastUptime uint64
	lastWall   time.Time
}

func newAutolockWatcher(probe sessionProbe, onEvent func(reason string)) *autolockWatcher {
	return &autolockWatcher{
		probe:    probe,
		onEvent:  onEvent,
		stopCh:   make(chan struct{}),
		done:     make(chan struct{}),
		interval: autoLockPollInterval,
	}
}

// Start 在支持探测的平台上起后台轮询；不支持时立刻返回 false。
func (w *autolockWatcher) Start() bool {
	if w == nil || w.probe == nil || !w.probe.Supported() {
		return false
	}
	w.running.Store(true)
	go w.loop()
	return true
}

// Stop 停止轮询（可重复调用；未启动时立即返回）。
func (w *autolockWatcher) Stop() {
	if w == nil {
		return
	}
	w.once.Do(func() { close(w.stopCh) })
	if w.running.Load() {
		<-w.done
	}
}

func (w *autolockWatcher) loop() {
	defer close(w.done)
	interval := w.interval
	if interval <= 0 {
		interval = autoLockPollInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-w.stopCh:
			return
		case <-ticker.C:
			snapshot, err := w.probe.Snapshot()
			if err != nil {
				continue
			}
			for _, event := range w.evaluate(snapshot) {
				if w.onEvent != nil {
					w.onEvent(event)
				}
			}
		}
	}
}

// evaluate 是一次状态转移：输入采样，输出本次要发的事件。纯函数，便于测试。
func (w *autolockWatcher) evaluate(snapshot sessionSnapshot) []string {
	var events []string
	if snapshot.LockedKnown {
		if snapshot.Locked && !w.wasLocked {
			events = append(events, "lock-screen")
		}
		w.wasLocked = snapshot.Locked
	}
	if w.primed {
		wallDelta := snapshot.Wall.Sub(w.lastWall)
		var tickDelta time.Duration
		if snapshot.UptimeMillis >= w.lastUptime {
			// #nosec G115 —— 开机计时差值（毫秒）远小于 int64 上限。
			tickDelta = time.Duration(snapshot.UptimeMillis-w.lastUptime) * time.Millisecond
		}
		// 开机计时不含睡眠时间，墙钟含：差额超过阈值说明中间睡了一觉。
		if wallDelta-tickDelta >= suspendGapThreshold {
			events = append(events, "suspend", "resume")
		}
	}
	w.primed = true
	w.lastWall = snapshot.Wall
	w.lastUptime = snapshot.UptimeMillis
	return events
}

// handleAutoLockEvent 是 TwoFactorService 侧的事件闸门（对应 registerAutoLock 的两个 return）。
func (s *TwoFactorService) handleAutoLockEvent(reason string) {
	if s.env.resolveCurrentMode() != "local" {
		return
	}
	state := s.store.read()
	if !state.Enabled {
		return
	}
	s.env.log.Info("触发自动锁定", "reason", reason)
	s.env.emit(autoLockEventName, map[string]any{"reason": reason})
}

// AutoLockState 是自动锁定的可观测状态（诊断用，不含凭据）。
type AutoLockState struct {
	Watching     bool   `json:"watching"`
	Mode         string `json:"mode"`
	SecondFactor bool   `json:"secondFactor"`
	Event        string `json:"event"`
}

// AutoLockState 返回自动锁定探测是否在运行，以及推送的前置条件此刻是否成立。
func (s *TwoFactorService) AutoLockState() AutoLockState {
	return AutoLockState{
		Watching:     s.currentWatcher() != nil,
		Mode:         s.env.resolveCurrentMode(),
		SecondFactor: s.store.read().Enabled,
		Event:        autoLockEventName,
	}
}
