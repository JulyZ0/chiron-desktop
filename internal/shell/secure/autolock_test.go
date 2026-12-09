package secure

import (
	"testing"
	"time"
)

// TestAutoLockEvaluate 覆盖会话采样到事件序列的映射。
//
// 源实现挂的是 powerMonitor 的 lock-screen / suspend / resume 三个事件；
// 这里用「锁屏状态翻转」与「墙钟-开机计时差额」两种观测重建同一组事件。
func TestAutoLockEvaluate(t *testing.T) {
	watcher := newAutolockWatcher(&scriptedProbe{}, nil)
	base := testNow

	if events := watcher.evaluate(sessionSnapshot{LockedKnown: true, Locked: false, Wall: base, UptimeMillis: 1000}); len(events) != 0 {
		t.Fatalf("初始未锁屏不应有事件: %v", events)
	}
	events := watcher.evaluate(sessionSnapshot{LockedKnown: true, Locked: true, Wall: base.Add(2 * time.Second), UptimeMillis: 3000})
	if len(events) != 1 || events[0] != "lock-screen" {
		t.Fatalf("锁屏翻转应发 lock-screen: %v", events)
	}
	if events := watcher.evaluate(sessionSnapshot{LockedKnown: true, Locked: true, Wall: base.Add(4 * time.Second), UptimeMillis: 5000}); len(events) != 0 {
		t.Fatalf("持续锁屏不应重复发事件: %v", events)
	}
	if events := watcher.evaluate(sessionSnapshot{LockedKnown: true, Locked: false, Wall: base.Add(6 * time.Second), UptimeMillis: 7000}); len(events) != 0 {
		t.Fatalf("解锁不应发事件（源实现没有 unlock 事件）: %v", events)
	}
	// 睡眠：墙钟走了 10 分钟，开机计时只走了 2 秒。
	events = watcher.evaluate(sessionSnapshot{
		LockedKnown:  true,
		Locked:       false,
		Wall:         base.Add(6*time.Second + 10*time.Minute),
		UptimeMillis: 9000,
	})
	if len(events) != 2 || events[0] != "suspend" || events[1] != "resume" {
		t.Fatalf("睡眠应补发 suspend+resume: %v", events)
	}
	// 锁屏状态未知时不能误报。
	watcher2 := newAutolockWatcher(&scriptedProbe{}, nil)
	if events := watcher2.evaluate(sessionSnapshot{LockedKnown: false, Wall: base, UptimeMillis: 1}); len(events) != 0 {
		t.Fatalf("状态未知不应发事件: %v", events)
	}
}

// TestAutoLockLoopEmits 覆盖轮询循环真的把事件交给回调。
func TestAutoLockLoopEmits(t *testing.T) {
	probe := &scriptedProbe{snapshots: []sessionSnapshot{
		{LockedKnown: true, Locked: false, Wall: testNow, UptimeMillis: 1000},
		{LockedKnown: true, Locked: true, Wall: testNow.Add(2 * time.Second), UptimeMillis: 3000},
		{LockedKnown: true, Locked: true, Wall: testNow.Add(4 * time.Second), UptimeMillis: 5000},
	}}
	reasons := make(chan string, 4)
	watcher := newAutolockWatcher(probe, func(reason string) { reasons <- reason })
	watcher.interval = time.Millisecond
	if !watcher.Start() {
		t.Fatal("支持的探测器应能启动")
	}
	defer watcher.Stop()

	select {
	case reason := <-reasons:
		if reason != "lock-screen" {
			t.Fatalf("应收到 lock-screen，实际 %q", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("轮询循环没有发出事件")
	}
}

// noProbe 模拟「平台不支持会话探测」。
type noProbe struct{}

func (noProbe) Supported() bool { return false }

func (noProbe) Snapshot() (sessionSnapshot, error) { return sessionSnapshot{}, nil }

// TestAutoLockUnsupportedProbe 覆盖不支持探测的平台：Start 返回 false，不起协程。
func TestAutoLockUnsupportedProbe(t *testing.T) {
	watcher := newAutolockWatcher(noProbe{}, func(string) {})
	if watcher.Start() {
		t.Fatal("不支持的探测器不应启动")
	}
	watcher.Stop() // 未启动时 Stop 必须安全返回
}

// TestAutoLockGatedByModeAndSecondFactor 覆盖推送的两道前置条件（inventory A7）。
func TestAutoLockGatedByModeAndSecondFactor(t *testing.T) {
	t.Run("cloud模式不推", func(t *testing.T) {
		harness := newTestEnv(t)
		harness.writeConfig(t, `{"mode":"cloud"}`)
		service := NewTwoFactorService(harness.env)
		service.handleAutoLockEvent("lock-screen")
		if len(harness.emits) != 0 {
			t.Fatalf("cloud 模式不应推送: %v", harness.emits)
		}
	})

	t.Run("未启用2FA不推", func(t *testing.T) {
		harness := localEnv(t)
		service := NewTwoFactorService(harness.env)
		service.handleAutoLockEvent("lock-screen")
		if len(harness.emits) != 0 {
			t.Fatalf("未启用第二因素不应推送: %v", harness.emits)
		}
	})

	t.Run("本地且启用2FA才推", func(t *testing.T) {
		harness := localEnv(t)
		enableTwoFactor(t, harness)
		service := NewTwoFactorService(harness.env)
		service.handleAutoLockEvent("lock-screen")
		if len(harness.emits) != 1 || harness.emits[0] != autoLockEventName {
			t.Fatalf("应推送一条自动锁定事件: %v", harness.emits)
		}
	})
}

// TestAutoLockState 覆盖可观测状态。
func TestAutoLockState(t *testing.T) {
	harness := localEnv(t)
	service := NewTwoFactorService(harness.env)
	state := service.AutoLockState()
	if state.Watching {
		t.Fatal("未调用 ServiceStartup 时不应声称在探测")
	}
	if state.Mode != "local" || state.Event != autoLockEventName {
		t.Fatalf("状态字段不对: %+v", state)
	}
}
