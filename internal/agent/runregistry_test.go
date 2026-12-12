package agent

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestRunRegistryRegisterAndLookup(t *testing.T) {
	registry := NewRunRegistry()
	handle, err := registry.Register(context.Background(), "s1", "u1")
	if err != nil {
		t.Fatalf("登记失败：%v", err)
	}
	if handle.RunToken == "" {
		t.Fatal("run token 不该为空")
	}
	if len(handle.RunToken) != 32 {
		t.Fatalf("token 应当是 16 字节 hex：%d", len(handle.RunToken))
	}

	found, ok := registry.Lookup("s1")
	if !ok || found != handle {
		t.Fatal("应当查得到同一个句柄")
	}
	if _, ok := registry.Lookup("missing"); ok {
		t.Fatal("不存在的会话不该查到")
	}
	if registry.ActiveCount() != 1 {
		t.Fatalf("活动数不对：%d", registry.ActiveCount())
	}

	registry.Release("s1")
	if _, ok := registry.Lookup("s1"); ok {
		t.Fatal("释放后不该查到")
	}
	if registry.ActiveCount() != 0 {
		t.Fatalf("释放后活动数应当 0：%d", registry.ActiveCount())
	}
}

func TestRunRegistryRejectsDuplicate(t *testing.T) {
	registry := NewRunRegistry()
	if _, err := registry.Register(context.Background(), "s1", "u1"); err != nil {
		t.Fatal(err)
	}
	_, err := registry.Register(context.Background(), "s1", "u1")
	if err == nil || err.Error() != ErrRunAlreadyActive {
		t.Fatalf("同会话重复登记应当报 %q：%v", ErrRunAlreadyActive, err)
	}
	// 不同会话不受影响。
	if _, err := registry.Register(context.Background(), "s2", "u1"); err != nil {
		t.Fatalf("不同会话应当能登记：%v", err)
	}
}

func TestRunRegistryRequiresSessionID(t *testing.T) {
	registry := NewRunRegistry()
	if _, err := registry.Register(context.Background(), "", "u1"); err == nil {
		t.Fatal("空 session 应当报错")
	}
}

func TestRunRegistryTokensDiffer(t *testing.T) {
	registry := NewRunRegistry()
	first, _ := registry.Register(context.Background(), "a", "u")
	second, _ := registry.Register(context.Background(), "b", "u")
	if first.RunToken == second.RunToken {
		t.Fatal("不同运行的 token 必须不同")
	}
}

func TestRunHandleAuthorize(t *testing.T) {
	handle := &RunHandle{RunToken: "tok", OwnerUID: "u1"}

	if err := handle.Authorize("u1", "tok"); err != nil {
		t.Fatalf("本人 + 正确 token 应当通过：%v", err)
	}
	// 非本人。
	if err := handle.Authorize("u2", "tok"); err == nil || err.Error() != ErrNotSessionOwner {
		t.Fatalf("非本人应当被拒：%v", err)
	}
	// 旧 token。
	if err := handle.Authorize("u1", "old"); err == nil || err.Error() != ErrStaleRunToken {
		t.Fatalf("旧 token 应当被拒：%v", err)
	}
	// 空 token（老客户端）跳过该检查。
	if err := handle.Authorize("u1", ""); err != nil {
		t.Fatalf("空 token 应当放行：%v", err)
	}
	// owner 为空时不做归属检查。
	anon := &RunHandle{RunToken: "tok"}
	if err := anon.Authorize("anyone", "tok"); err != nil {
		t.Fatalf("无主运行不该拦人：%v", err)
	}
}

func TestRunHandleApprovalRoundTrip(t *testing.T) {
	registry := NewRunRegistry()
	handle, _ := registry.Register(context.Background(), "s1", "u1")

	done := make(chan ApprovalDecision, 1)
	go func() {
		decision, err := handle.AwaitApproval(context.Background(), "tc-1")
		if err == nil {
			done <- decision
		}
	}()

	// 等它登记上再投递（避免竞态：真实用法里是由 run goroutine 先登记）。
	waitForPending(t, handle, "tc-1")
	if !handle.ResolveApproval("tc-1", ApprovalDecision{Decision: "approve"}) {
		t.Fatal("投递应当成功")
	}
	select {
	case decision := <-done:
		if decision.Decision != "approve" {
			t.Fatalf("决定不对：%+v", decision)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待超时")
	}
}

func TestRunHandleResolveWithoutWaiter(t *testing.T) {
	handle := &RunHandle{RunToken: "t", pending: map[string]*pendingInteraction{}}
	if handle.ResolveApproval("nope", ApprovalDecision{Decision: "approve"}) {
		t.Fatal("没有等待者时不该报告成功")
	}
	if handle.ResolveAnswer("nope", "x") {
		t.Fatal("没有等待者时不该报告成功")
	}
}

func TestRunHandleInterruptWakesWaiters(t *testing.T) {
	registry := NewRunRegistry()
	handle, _ := registry.Register(context.Background(), "s1", "u1")

	released := make(chan struct{})
	go func() {
		_, err := handle.AwaitApproval(context.Background(), "tc-1")
		if err != nil {
			close(released)
		}
	}()
	waitForPending(t, handle, "tc-1")

	handle.Interrupt()
	if !handle.Interrupted() {
		t.Fatal("应当标记为已中止")
	}
	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("中止后等待者必须被放行，否则 goroutine 永久卡住")
	}
	// 运行上下文也要结束。
	select {
	case <-handle.Context().Done():
	case <-time.After(time.Second):
		t.Fatal("中止应当取消运行上下文")
	}
}

func TestRunHandleReleaseFailsPending(t *testing.T) {
	registry := NewRunRegistry()
	handle, _ := registry.Register(context.Background(), "s1", "u1")
	go func() {
		_, _ = handle.AwaitApproval(context.Background(), "tc-1")
	}()
	waitForPending(t, handle, "tc-1")

	registry.Release("s1")
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if len(pendingIDs(handle)) == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("释放后不应留下等待者")
}

func TestRunHandleDuplicatePending(t *testing.T) {
	handle := &RunHandle{RunToken: "t", pending: map[string]*pendingInteraction{}}
	if _, err := handle.RegisterApproval("tc"); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.RegisterApproval("tc"); err == nil {
		t.Fatal("同一个 tool call 重复登记应当报错")
	}
	if _, err := handle.RegisterApproval(""); err == nil {
		t.Fatal("空 tool call id 应当报错")
	}
}

func TestRunHandleConcurrentRegisterLookup(t *testing.T) {
	// 并发注册/查询不能 panic（`-race` 下也能过）。
	registry := NewRunRegistry()
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			session := "s-" + string(rune('a'+index%4))
			if _, err := registry.Register(context.Background(), session, "u"); err == nil {
				registry.Lookup(session)
				registry.Release(session)
			}
		}(i)
	}
	wg.Wait()
}

func TestDefaultRunRegistry(t *testing.T) {
	if DefaultRunRegistry() == nil {
		t.Fatal("默认注册表不该为空")
	}
	first := DefaultRunRegistry()
	if DefaultRunRegistry() != first {
		t.Fatal("应当是同一个实例")
	}
}

// waitForPending 等到某个 tool call 登记上。
func waitForPending(t *testing.T, handle *RunHandle, toolCallID string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		handle.mu.Lock()
		_, ok := handle.pending[toolCallID]
		handle.mu.Unlock()
		if ok {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("等待 %s 登记超时", toolCallID)
}

// pendingIDs 列出当前等待中的交互。
func pendingIDs(handle *RunHandle) []string {
	handle.mu.Lock()
	defer handle.mu.Unlock()
	out := make([]string, 0, len(handle.pending))
	for id := range handle.pending {
		out = append(out, id)
	}
	return out
}

func TestAuthorizeErrorsAreStable(t *testing.T) {
	// 错误文案是契约：前端按它显示提示。
	if errors.New(ErrNoActiveRun).Error() != "no active agent for this session" {
		t.Fatal("ErrNoActiveRun 文案变了")
	}
	if errors.New(ErrNotSessionOwner).Error() != "not session owner" {
		t.Fatal("ErrNotSessionOwner 文案变了")
	}
	if errors.New(ErrStaleRunToken).Error() != "stale run token" {
		t.Fatal("ErrStaleRunToken 文案变了")
	}
}

// waitTiny 是测试里的短等待（避免每处写 time.Sleep(5ms)）。
func waitTiny() { time.Sleep(5 * time.Millisecond) }
