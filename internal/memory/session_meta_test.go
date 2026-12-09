package memory

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// fixedClock 返回可控的时钟。
type fixedClock struct {
	value time.Time
}

func (f *fixedClock) Now() time.Time          { return f.value }
func (f *fixedClock) Advance(d time.Duration) { f.value = f.value.Add(d) }

func newStoreWithClock() (*SessionMetaStore, *fixedClock) {
	clock := &fixedClock{value: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)}
	store := NewSessionMetaStore()
	store.now = clock.Now
	return store, clock
}

func TestIdleTTL(t *testing.T) {
	if IdleTTLSeconds != 900 {
		t.Fatalf("空闲 TTL 应为 900 秒，实际 %d", IdleTTLSeconds)
	}
}

// ---------- 创建 ----------

func TestSessionMetaCreate(t *testing.T) {
	store, _ := newStoreWithClock()

	meta := store.Create("s1", 1, "u1", ChannelWeb, "agent")
	if meta == nil {
		t.Fatal("应返回元信息")
	}
	if meta.SessionID != "s1" || meta.TenantID != 1 {
		t.Fatalf("字段不对：%+v", meta)
	}
	if meta.EntryChannel != ChannelWeb || meta.Mode != "agent" {
		t.Fatalf("渠道或模式不对：%+v", meta)
	}
	if meta.StartedAt == 0 || meta.LastActiveAt == 0 {
		t.Fatal("应记录时间")
	}
}

// 空值用默认。
func TestSessionMetaCreateDefaults(t *testing.T) {
	store, _ := newStoreWithClock()
	meta := store.Create("s1", 1, "u1", "", "")

	if meta.EntryChannel != ChannelWeb {
		t.Fatalf("渠道应默认 web，实际 %q", meta.EntryChannel)
	}
	if meta.Mode != "agent" {
		t.Fatalf("模式应默认 agent，实际 %q", meta.Mode)
	}
}

// 同 ID 存在时覆盖而不是保留旧的——保留会让新会话莫名继承旧状态。
func TestSessionMetaCreateOverwrites(t *testing.T) {
	store, clock := newStoreWithClock()

	first := store.Create("s1", 1, "u1", ChannelWeb, "agent")
	first.MarkTurnComplete(100, 50)

	clock.Advance(time.Minute)
	second := store.Create("s1", 2, "u2", ChannelAPI, "chat")

	if second.TenantID != 2 || second.UserID != "u2" {
		t.Fatalf("应被覆盖：%+v", second)
	}
	// 轮次应该清零
	if second.TurnCount != 0 {
		t.Fatalf("不该继承旧状态：%d", second.TurnCount)
	}
}

// ---------- 读取与过期 ----------

func TestSessionMetaGet(t *testing.T) {
	store, _ := newStoreWithClock()
	store.Create("s1", 1, "u1", ChannelWeb, "agent")

	if got := store.Get("s1"); got == nil {
		t.Fatal("应能读到")
	}
	// 不存在的
	if got := store.Get("nope"); got != nil {
		t.Fatalf("不存在应返回 nil：%+v", got)
	}
}

// **空闲超时自动删除并返回 nil**：过期的元信息即使返回也会带着陈旧状态。
func TestSessionMetaGetExpires(t *testing.T) {
	store, clock := newStoreWithClock()
	store.Create("s1", 1, "u1", ChannelWeb, "agent")

	// 刚好到 TTL 边界（没超过）
	clock.Advance(time.Duration(IdleTTLSeconds) * time.Second)
	if got := store.Get("s1"); got == nil {
		t.Fatal("恰好 TTL 时不该过期")
	}

	// 超过 TTL
	clock.Advance(time.Second)
	if got := store.Get("s1"); got != nil {
		t.Fatalf("超过 TTL 应返回 nil：%+v", got)
	}
	// 应该真的被删了
	store.mu.RLock()
	_, exists := store.sessions["s1"]
	store.mu.RUnlock()
	if exists {
		t.Fatal("过期后应被删除")
	}
}

// ---------- 更新 ----------

func TestSessionMetaUpdate(t *testing.T) {
	store, clock := newStoreWithClock()
	store.Create("s1", 1, "u1", ChannelWeb, "agent")

	clock.Advance(time.Minute)

	updated := store.Update("s1", func(meta *SessionMeta) {
		meta.Mode = "chat"
		meta.Flags = map[string]any{"k": "v"}
	})
	if updated == nil {
		t.Fatal("应返回更新后的元信息")
	}
	if updated.Mode != "chat" {
		t.Fatalf("模式应更新：%q", updated.Mode)
	}
	// 活跃时间要刷新
	if updated.LastActiveAt <= updated.StartedAt {
		t.Fatal("活跃时间应刷新")
	}
}

func TestSessionMetaUpdateMissing(t *testing.T) {
	store, _ := newStoreWithClock()
	if got := store.Update("nope", func(*SessionMeta) {}); got != nil {
		t.Fatalf("不存在的会话应返回 nil：%+v", got)
	}
}

// 更新后不该再过期（活跃时间被刷新）。
func TestSessionMetaUpdateRefreshesTTL(t *testing.T) {
	store, clock := newStoreWithClock()
	store.Create("s1", 1, "u1", ChannelWeb, "agent")

	// 快到期时更新一次
	clock.Advance(time.Duration(IdleTTLSeconds-10) * time.Second)
	store.Update("s1", func(*SessionMeta) {})

	// 再过 20 秒（累计超过原 TTL，但距上次更新只有 20 秒）
	clock.Advance(20 * time.Second)
	if got := store.Get("s1"); got == nil {
		t.Fatal("更新后不该过期")
	}
}

// ---------- 删除 ----------

func TestSessionMetaDelete(t *testing.T) {
	store, _ := newStoreWithClock()
	store.Create("s1", 1, "u1", ChannelWeb, "agent")

	if !store.Delete("s1") {
		t.Fatal("删除应返回 true")
	}
	if store.Delete("s1") {
		t.Fatal("再删应返回 false")
	}
}

// ---------- 集合操作 ----------

func TestSessionMetaAll(t *testing.T) {
	store, clock := newStoreWithClock()
	store.Create("s1", 1, "u1", ChannelWeb, "agent")
	store.Create("s2", 1, "u1", ChannelWeb, "agent")

	if got := len(store.All()); got != 2 {
		t.Fatalf("应有 2 条，实际 %d", got)
	}

	// 让 s1 过期
	store.Update("s2", func(*SessionMeta) {})
	clock.Advance(time.Duration(IdleTTLSeconds+10) * time.Second)
	store.Update("s2", func(*SessionMeta) {})

	// All 会先清理
	all := store.All()
	if len(all) != 1 {
		t.Fatalf("应只剩 1 条，实际 %d：%+v", len(all), all)
	}
	if all[0].SessionID != "s2" {
		t.Fatalf("剩下的应是 s2：%q", all[0].SessionID)
	}
}

func TestSessionMetaCount(t *testing.T) {
	store, _ := newStoreWithClock()
	if got := store.Count(); got != 0 {
		t.Fatalf("初始应为 0，实际 %d", got)
	}

	store.Create("s1", 1, "u1", ChannelWeb, "agent")
	store.Create("s2", 1, "u1", ChannelWeb, "agent")
	if got := store.Count(); got != 2 {
		t.Fatalf("应为 2，实际 %d", got)
	}
}

func TestExpiredSessions(t *testing.T) {
	store, clock := newStoreWithClock()
	store.Create("s1", 1, "u1", ChannelWeb, "agent")
	store.Create("s2", 1, "u1", ChannelWeb, "agent")

	clock.Advance(time.Duration(IdleTTLSeconds+10) * time.Second)
	store.Create("s3", 1, "u1", ChannelWeb, "agent")

	expired := store.ExpiredSessions()
	if len(expired) != 2 {
		t.Fatalf("应有 2 个过期，实际 %v", expired)
	}
}

func TestCleanupExpired(t *testing.T) {
	store, clock := newStoreWithClock()
	store.Create("s1", 1, "u1", ChannelWeb, "agent")

	// 没有过期的
	if got := store.CleanupExpired(); got != 0 {
		t.Fatalf("不该清理：%d", got)
	}

	clock.Advance(time.Duration(IdleTTLSeconds+10) * time.Second)
	if got := store.CleanupExpired(); got != 1 {
		t.Fatalf("应清理 1 个，实际 %d", got)
	}
}

// ---------- 周期清理 ----------

func TestPeriodicCleanupRuns(t *testing.T) {
	store, clock := newStoreWithClock()
	store.Create("s1", 1, "u1", ChannelWeb, "agent")

	var hookCalls atomic.Int32
	hook := func(_ context.Context, sessionID string) error {
		hookCalls.Add(1)
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	store.StartPeriodicCleanup(ctx, 20*time.Millisecond, hook)

	// 让会话过期
	clock.Advance(time.Duration(IdleTTLSeconds+10) * time.Second)

	// 等一轮清理
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if hookCalls.Load() > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	store.StopPeriodicCleanup()

	if hookCalls.Load() == 0 {
		t.Fatal("hook 应被调用")
	}
	if got := store.Count(); got != 0 {
		t.Fatalf("过期会话应被清理，剩 %d", got)
	}
}

// 重复启动被忽略：调用方可能每个请求都调一次。
func TestPeriodicCleanupIgnoresDuplicate(t *testing.T) {
	store, _ := newStoreWithClock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	store.StartPeriodicCleanup(ctx, time.Hour, nil)
	// 再启动一次不该 panic 也不该启动第二个
	store.StartPeriodicCleanup(ctx, time.Hour, nil)

	store.StopPeriodicCleanup()
}

// **hook 失败不阻断清理**：一个会话的收尾失败不该让整个清理卡住。
func TestPeriodicCleanupHookFailure(t *testing.T) {
	store, clock := newStoreWithClock()
	store.Create("s1", 1, "u1", ChannelWeb, "agent")

	hook := func(context.Context, string) error {
		return errors.New("收尾失败")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	store.StartPeriodicCleanup(ctx, 20*time.Millisecond, hook)
	clock.Advance(time.Duration(IdleTTLSeconds+10) * time.Second)

	// 即使 hook 失败，会话仍应被清理
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if store.Count() == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	store.StopPeriodicCleanup()

	if got := store.Count(); got != 0 {
		t.Fatalf("hook 失败也应清理，剩 %d", got)
	}
}

// Stop 要等 goroutine 真正退出。
func TestPeriodicCleanupStop(t *testing.T) {
	store, _ := newStoreWithClock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	store.StartPeriodicCleanup(ctx, 10*time.Millisecond, nil)
	// 不该阻塞
	store.StopPeriodicCleanup()

	// 没启动时停止也不该 panic
	store.StopPeriodicCleanup()
}

// ---------- 清空 ----------

func TestSessionMetaClear(t *testing.T) {
	store, _ := newStoreWithClock()
	store.Create("s1", 1, "u1", ChannelWeb, "agent")
	store.Create("s2", 1, "u1", ChannelWeb, "agent")

	store.Clear()
	if got := store.Count(); got != 0 {
		t.Fatalf("清空后应为 0，实际 %d", got)
	}
}

// ---------- 并发安全 ----------

func TestSessionMetaConcurrency(t *testing.T) {
	store := NewSessionMetaStore()
	done := make(chan struct{})

	// 并发写
	for i := 0; i < 10; i++ {
		go func(n int) {
			defer func() { done <- struct{}{} }()
			id := string(rune('a' + n))
			store.Create(id, 1, "u1", ChannelWeb, "agent")
			store.Update(id, func(meta *SessionMeta) { meta.TurnCount++ })
			_ = store.Get(id)
			store.Count()
		}(i)
	}

	for i := 0; i < 10; i++ {
		<-done
	}
}
