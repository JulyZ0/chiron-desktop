package stack

// supervisor_test.go：崩溃自愈的判据与中断行为，逐条对齐 supervisor.cjs。

import (
	"testing"
	"time"
)

func okRestart() func(string, int, ExitInfo) (RestartOutcome, error) {
	return func(string, int, ExitInfo) (RestartOutcome, error) {
		return RestartOutcome{OK: true}, nil
	}
}

func failingRestart() func(string, int, ExitInfo) (RestartOutcome, error) {
	return func(string, int, ExitInfo) (RestartOutcome, error) {
		return RestartOutcome{OK: false, Reason: "boom"}, nil
	}
}

func TestSupervisorRestartsOnce(t *testing.T) {
	var attempts []int
	sup := NewSupervisor(SupervisorOptions{
		Backoff: []time.Duration{time.Millisecond},
		Restart: func(_ string, attempt int, _ ExitInfo) (RestartOutcome, error) {
			attempts = append(attempts, attempt)
			return RestartOutcome{OK: true}, nil
		},
	})
	code := 1
	handling := sup.HandleExit("engine", ExitInfo{Code: &code})
	if handling.Action != "restart" || handling.Attempt != 1 {
		t.Fatalf("应重启一次：%+v", handling)
	}
	if len(attempts) != 1 || attempts[0] != 1 {
		t.Fatalf("重启回调参数不对：%v", attempts)
	}
	snapshot := sup.Snapshot("engine")
	if snapshot.Restarts != 1 || snapshot.Pending || snapshot.Stopped {
		t.Fatalf("快照不对：%+v", snapshot)
	}
}

// TestSupervisorRestartFailuresExhaustBudget：重启预算耗尽 → budget-exhausted。
func TestSupervisorRestartFailuresExhaustBudget(t *testing.T) {
	var givenUp ExitInfo
	sup := NewSupervisor(SupervisorOptions{
		Backoff:            []time.Duration{time.Millisecond},
		MaxRestarts:        2,
		MaxCrashesInWindow: 100,
		Restart:            failingRestart(),
		OnGiveUp:           func(_ string, info ExitInfo) { givenUp = info },
	})
	code := 2
	handling := sup.HandleExit("gateway", ExitInfo{Code: &code})
	if handling.Action != "give-up" || handling.Reason != "budget-exhausted" {
		t.Fatalf("应当因预算耗尽放弃：%+v", handling)
	}
	if givenUp.Reason != "budget-exhausted" || givenUp.CrashesInWindow != 3 {
		t.Fatalf("OnGiveUp 载荷不对：%+v", givenUp)
	}
	if !sup.Snapshot("gateway").Stopped {
		t.Fatal("放弃后应标记 stopped")
	}

	// 放弃之后再来退出事件，直接忽略。
	next := sup.HandleExit("gateway", ExitInfo{})
	if next.Action != "ignored" || next.Reason != "gave-up" {
		t.Fatalf("放弃后应当忽略：%+v", next)
	}
}

// TestSupervisorCrashLoopWindow：10 分钟窗口内的崩溃次数到上限 → crash-loop。
func TestSupervisorCrashLoopWindow(t *testing.T) {
	sup := NewSupervisor(SupervisorOptions{
		Backoff:     []time.Duration{time.Millisecond},
		MaxRestarts: 10,
		Restart:     failingRestart(),
	})
	handling := sup.HandleExit("engine", ExitInfo{})
	if handling.Action != "give-up" || handling.Reason != "crash-loop" {
		t.Fatalf("应当判定崩溃循环：%+v", handling)
	}
	if handling.CrashesInWindow != DefaultMaxCrashesInWindow {
		t.Fatalf("窗口内崩溃次数不对：%+v", handling)
	}
}

// TestSupervisorStableResetsRestarts：存活满 stable 后重启计数归零（下一次又是第 1 次）。
func TestSupervisorStableResetsRestarts(t *testing.T) {
	now := time.Now()
	attempts := make([]int, 0, 2)
	sup := NewSupervisor(SupervisorOptions{
		Backoff:            []time.Duration{time.Millisecond},
		MaxRestarts:        5,
		MaxCrashesInWindow: 100,
		Stable:             time.Minute,
		Now:                func() time.Time { return now },
		Restart: func(_ string, attempt int, _ ExitInfo) (RestartOutcome, error) {
			attempts = append(attempts, attempt)
			return RestartOutcome{OK: true}, nil
		},
	})

	sup.HandleExit("engine", ExitInfo{})
	if len(attempts) != 1 || attempts[0] != 1 {
		t.Fatalf("首次重启编号不对：%v", attempts)
	}

	// 存活 2 分钟（超过 stable=1min）之后再崩：计数先归零，编号回到 1。
	now = now.Add(2 * time.Minute)
	sup.HandleExit("engine", ExitInfo{})
	if len(attempts) != 2 || attempts[1] != 1 {
		t.Fatalf("stable 之后编号没有归零：%v", attempts)
	}
}

// TestSupervisorStopInterruptsBackoff：Stop 要能中断退避等待。
func TestSupervisorStopInterruptsBackoff(t *testing.T) {
	sup := NewSupervisor(SupervisorOptions{
		Backoff: []time.Duration{5 * time.Second},
		Restart: okRestart(),
	})
	done := make(chan ExitHandling, 1)
	go func() { done <- sup.HandleExit("engine", ExitInfo{}) }()

	time.Sleep(80 * time.Millisecond)
	sup.Stop()

	select {
	case handling := <-done:
		if handling.Action != "ignored" || handling.Reason != "stopped" {
			t.Fatalf("Stop 后应当是 ignored/stopped：%+v", handling)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Stop 没有中断退避等待")
	}
	if sup.Snapshot("engine").Active {
		t.Fatal("Stop 之后 active 应当为 false")
	}
}

// TestSupervisorPendingIgnored：同一角色并发进来，第二次要返回 pending。
func TestSupervisorPendingIgnored(t *testing.T) {
	release := make(chan struct{})
	sup := NewSupervisor(SupervisorOptions{
		Backoff: []time.Duration{time.Millisecond},
		Restart: func(_ string, _ int, _ ExitInfo) (RestartOutcome, error) {
			<-release
			return RestartOutcome{OK: true}, nil
		},
	})

	first := make(chan ExitHandling, 1)
	go func() { first <- sup.HandleExit("engine", ExitInfo{}) }()
	time.Sleep(80 * time.Millisecond)

	second := sup.HandleExit("engine", ExitInfo{})
	if second.Action != "ignored" || second.Reason != "pending" {
		t.Fatalf("并发退出应当被标为 pending：%+v", second)
	}
	close(release)
	<-first
}

// TestSupervisorRestartPanicKeepsGoing：重启回调报错时按「又一次崩溃」继续，
// 与源文件 `catch (err) { ... return handleExit(role, {restartFailed:true}) }` 等价。
func TestSupervisorRestartPanicKeepsGoing(t *testing.T) {
	calls := 0
	sup := NewSupervisor(SupervisorOptions{
		Backoff:            []time.Duration{time.Millisecond},
		MaxRestarts:        5,
		MaxCrashesInWindow: 100,
		Restart: func(string, int, ExitInfo) (RestartOutcome, error) {
			calls++
			if calls == 1 {
				return RestartOutcome{}, errRestart
			}
			return RestartOutcome{OK: true}, nil
		},
	})
	handling := sup.HandleExit("engine", ExitInfo{})
	if handling.Action != "restart" || handling.Attempt != 2 {
		t.Fatalf("第一次重启抛错后应当继续到第二次：%+v", handling)
	}
	if calls != 2 {
		t.Fatalf("重启回调次数不对：%d", calls)
	}
}

type restartError struct{}

func (restartError) Error() string { return "restart boom" }

var errRestart = restartError{}
