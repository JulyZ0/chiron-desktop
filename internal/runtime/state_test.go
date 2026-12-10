package runtime

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStateTransitions(t *testing.T) {
	allowed := []struct{ from, to State }{
		{StateAvailable, StateDownloading},
		{StateDownloading, StateVerifying},
		{StateDownloading, StateBroken},
		{StateVerifying, StateInstalled},
		{StateVerifying, StateBroken},
		{StateBroken, StateDownloading},
		{StateInstalled, StateBroken},
	}
	for _, tc := range allowed {
		if !CanTransition(tc.from, tc.to) {
			t.Fatalf("%s → %s 应当允许", tc.from, tc.to)
		}
	}
	// 升级**不原地覆盖**（R5）：已安装不能再回到 downloading
	forbidden := []struct{ from, to State }{
		{StateInstalled, StateDownloading},
		{StateInstalled, StateAvailable},
	}
	for _, tc := range forbidden {
		if CanTransition(tc.from, tc.to) {
			t.Fatalf("%s → %s 必须禁止（升级走新目录，不原地覆盖）", tc.from, tc.to)
		}
	}
}

func TestStateFileRoundTripAndIdempotentWrite(t *testing.T) {
	layout := NewLayout(t.TempDir())
	state := StateFile{Schema: StateSchema}
	now := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)

	if err := state.Set(StateEntry{Kind: KindPython, Version: "3.12.9", State: StateDownloading}, now); err != nil {
		t.Fatalf("合法转移应当成功：%v", err)
	}
	if err := state.Set(StateEntry{Kind: KindPython, Version: "3.12.9", State: StateInstalled}, now); err != nil {
		t.Fatalf("合法转移应当成功：%v", err)
	}
	// 重复写同状态：保持时间戳不变（避免心跳刷文件）
	before := state.Entries[0].UpdatedAt
	if err := state.Set(StateEntry{Kind: KindPython, Version: "3.12.9", State: StateInstalled}, now.Add(time.Hour)); err != nil {
		t.Fatalf("幂等写入应当成功：%v", err)
	}
	if state.Entries[0].UpdatedAt != before {
		t.Fatalf("幂等写入不该刷新时间戳：%q ≠ %q", state.Entries[0].UpdatedAt, before)
	}

	if err := WriteState(layout, state); err != nil {
		t.Fatalf("写状态失败：%v", err)
	}
	read, err := ReadState(layout)
	if err != nil {
		t.Fatalf("读状态失败：%v", err)
	}
	entry, ok := read.Get(KindPython, "3.12.9", "")
	if !ok || entry.State != StateInstalled {
		t.Fatalf("状态没读回来：%+v %v", entry, ok)
	}
}

func TestStateFileRejectsIllegalTransition(t *testing.T) {
	state := StateFile{Schema: StateSchema}
	now := time.Now()
	_ = state.Set(StateEntry{Kind: KindNode, Version: "22.11.0", State: StateInstalled}, now)
	// 已安装 → downloading 必须被拒
	if err := state.Set(StateEntry{Kind: KindNode, Version: "22.11.0", State: StateDownloading}, now); err == nil {
		t.Fatal("非法转移必须报错")
	}
	// available 是推导状态，不该写入
	other := StateFile{Schema: StateSchema}
	if err := other.Set(StateEntry{Kind: KindNode, Version: "1.0.0", State: StateAvailable}, now); err == nil {
		t.Fatal("available 不该写进状态文件")
	}
}

func TestReadStateMissingIsEmpty(t *testing.T) {
	state, err := ReadState(NewLayout(t.TempDir()))
	if err != nil {
		t.Fatalf("不存在不该报错：%v", err)
	}
	if len(state.Entries) != 0 {
		t.Fatalf("应当是空状态：%+v", state.Entries)
	}
}

func TestParseStateFileRejectsBadSchema(t *testing.T) {
	if _, err := ParseStateFile([]byte(`{"schema":7,"entries":[]}`)); err == nil {
		t.Fatal("schema 不符应当报错")
	}
	if _, err := ParseStateFile([]byte(`nope`)); err == nil {
		t.Fatal("非法 JSON 应当报错")
	}
}

func TestFlightGroupMergesConcurrentCalls(t *testing.T) {
	group := newFlightGroup()
	var calls int
	started := make(chan struct{})
	release := make(chan struct{})

	first := make(chan InstallResult, 1)
	go func() {
		result, _ := group.Do("k", func() (InstallResult, error) {
			calls++
			close(started)
			<-release
			return InstallResult{Dir: "d1"}, nil
		})
		first <- result
	}()
	<-started

	// 第二个调用必须等待并拿到同一个结果
	second := make(chan InstallResult, 1)
	go func() {
		result, _ := group.Do("k", func() (InstallResult, error) {
			calls++
			return InstallResult{Dir: "d2"}, nil
		})
		second <- result
	}()
	time.Sleep(50 * time.Millisecond)
	close(release)

	if got := <-first; got.Dir != "d1" {
		t.Fatalf("第一个结果不对：%+v", got)
	}
	if got := <-second; got.Dir != "d1" {
		t.Fatalf("第二个应当拿到第一个的结果：%+v", got)
	}
	if calls != 1 {
		t.Fatalf("同 key 只该执行一次，实际 %d", calls)
	}
}

func TestAcquireLockDetectsStaleLease(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, ".locks", "python-3.12.9.lock")

	// 先拿锁（staleAfter 长、waitFor 短：语义分开才好测）
	release, err := acquireLock(lock, time.Minute, 100*time.Millisecond, time.Now)
	if err != nil {
		t.Fatalf("首次拿锁失败：%v", err)
	}
	// 未释放时第二次拿锁：等满 waitFor 后应当失败
	if _, secondErr := acquireLock(lock, time.Minute, 100*time.Millisecond, time.Now); secondErr == nil {
		t.Fatal("未释放时第二次拿锁应当失败")
	}
	release()

	// 释放后可以再拿
	release2, err := acquireLock(lock, time.Minute, 100*time.Millisecond, time.Now)
	if err != nil {
		t.Fatalf("释放后应当能再拿：%v", err)
	}
	release2()

	// 陈旧租约可被抢占：手工造一个老文件
	if err := os.WriteFile(lock, []byte("pid=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	release3, err := acquireLock(lock, time.Minute, 100*time.Millisecond, time.Now)
	if err != nil {
		t.Fatalf("陈旧租约应当可抢占：%v", err)
	}
	release3()
}

func TestSanitizeComponentForLockNames(t *testing.T) {
	// 锁文件名里版本号会被清洗：`21.0.5+11` 不能带 `+`
	name := SanitizeComponent("21.0.5+11")
	if strings.Contains(name, "+") {
		t.Fatalf("锁文件名不该含 `+`：%q", name)
	}
}

func TestJoinLimitedAndTruncate(t *testing.T) {
	if got := joinLimited([]string{"a", "b"}, 5); got != "a, b" {
		t.Fatalf("不该截断：%q", got)
	}
	got := joinLimited([]string{"a", "b", "c", "d"}, 2)
	if !strings.Contains(got, "等 4 个") {
		t.Fatalf("应当提示剩余数量：%q", got)
	}
	long := strings.Repeat("x", 400)
	if len(truncateReason(long)) > 320 {
		t.Fatal("超长原因应当被截断")
	}
}

func TestErrSentinels(t *testing.T) {
	if !errors.Is(ErrRuntimeInUse, ErrRuntimeInUse) {
		t.Fatal("哨兵比较异常")
	}
	if !errors.Is(ErrRuntimeReferenced, ErrRuntimeReferenced) {
		t.Fatal("哨兵比较异常")
	}
}
