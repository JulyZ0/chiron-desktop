package subagent

import (
	"strings"
	"testing"
)

func TestRunRegistryConstants(t *testing.T) {
	if RunDefaultIdleTimeout != 300 {
		t.Fatalf("空闲超时应为 300，实际 %d", RunDefaultIdleTimeout)
	}
	if RunDefaultMaxRuntime != 1800 {
		t.Fatalf("总时长应为 1800，实际 %d", RunDefaultMaxRuntime)
	}
	if RunWatchdogInterval != 60 {
		t.Fatalf("巡检间隔应为 60，实际 %d", RunWatchdogInterval)
	}
	// **巡检间隔远小于最短超时**
	if RunWatchdogInterval >= RunDefaultIdleTimeout {
		t.Fatal("巡检间隔应远小于超时阈值")
	}
}

// 五个原因码。
func TestCancelReasons(t *testing.T) {
	codes := []string{
		CancelReasonUser, CancelReasonSession, CancelReasonParent,
		CancelReasonIdle, CancelReasonMaxRuntime,
	}
	if len(CancelReasonShortcuts) != 5 {
		t.Fatalf("应有 5 个短名：%d", len(CancelReasonShortcuts))
	}
	for _, code := range codes {
		found := false
		for _, mapped := range CancelReasonShortcuts {
			if mapped == code {
				found = true
			}
		}
		if !found {
			t.Errorf("%q 缺少短名映射", code)
		}
	}
}

func TestResolveCancelReason(t *testing.T) {
	// 短名映射
	if got := ResolveCancelReason("user"); got != CancelReasonUser {
		t.Fatalf("user 应映射：%q", got)
	}
	if got := ResolveCancelReason("timeout"); got != CancelReasonMaxRuntime {
		t.Fatalf("timeout 应映射：%q", got)
	}

	// **原因码原样返回**
	if got := ResolveCancelReason("cancelled_by_user"); got != CancelReasonUser {
		t.Fatalf("原因码应原样：%q", got)
	}

	// **未知值原样返回**
	if got := ResolveCancelReason("future_reason"); got != "future_reason" {
		t.Fatalf("未知值应原样：%q", got)
	}

	// 空值默认 user
	if got := ResolveCancelReason(""); got != CancelReasonUser {
		t.Fatalf("空应默认 user：%q", got)
	}

	// 去空白
	if got := ResolveCancelReason("  idle  "); got != CancelReasonIdle {
		t.Fatalf("应去空白：%q", got)
	}
}

// ---------- 注册与注销 ----------

// makeHandle 构造一个可用的句柄。
func makeHandle(runID, sessionID string, done *bool) *RunHandle {
	doneFn := func() bool { return false }
	if done != nil {
		doneFn = func() bool { return *done }
	}
	return &RunHandle{
		RunID:     runID,
		SessionID: sessionID,
		done:      doneFn,
		cancel:    func() {},
	}
}

func TestRunRegistryRegister(t *testing.T) {
	registry := NewRunRegistry()

	registry.Register(makeHandle("run-1", "sess-1", nil))

	if registry.Size() != 1 {
		t.Fatalf("应有 1 条：%d", registry.Size())
	}
	if registry.SessionSize("sess-1") != 1 {
		t.Fatalf("会话索引应有 1 条：%d", registry.SessionSize("sess-1"))
	}
}

// **空 run_id 直接返回**。
func TestRunRegistryRegisterEmptyID(t *testing.T) {
	registry := NewRunRegistry()

	registry.Register(makeHandle("", "sess-1", nil))
	registry.Register(nil)

	if registry.Size() != 0 {
		t.Fatalf("不该登记：%d", registry.Size())
	}
}

// 无会话的运行不进会话索引。
func TestRunRegistryRegisterNoSession(t *testing.T) {
	registry := NewRunRegistry()

	registry.Register(makeHandle("run-1", "", nil))

	if registry.Size() != 1 {
		t.Fatalf("应登记：%d", registry.Size())
	}
	// 会话索引里不该有东西
	if registry.SessionSize("") != 0 {
		t.Fatalf("空会话不该建索引：%d", registry.SessionSize(""))
	}
}

// **注销要清理空的会话键**。
func TestRunRegistryUnregister(t *testing.T) {
	registry := NewRunRegistry()
	registry.Register(makeHandle("run-1", "sess-1", nil))
	registry.Register(makeHandle("run-2", "sess-1", nil))

	registry.Unregister("run-1")
	if registry.Size() != 1 {
		t.Fatalf("应剩 1 条：%d", registry.Size())
	}
	if registry.SessionSize("sess-1") != 1 {
		t.Fatalf("会话索引应剩 1 条：%d", registry.SessionSize("sess-1"))
	}

	// **最后一个注销后会话键要消失**
	registry.Unregister("run-2")
	if registry.SessionSize("sess-1") != 0 {
		t.Fatalf("会话键应被清理：%d", registry.SessionSize("sess-1"))
	}

	// 不存在的 run_id 不 panic
	registry.Unregister("ghost")
}

// ---------- 活跃判定 ----------

// **未结束才算活跃**。
func TestRunRegistryIsActive(t *testing.T) {
	registry := NewRunRegistry()

	done := false
	registry.Register(makeHandle("run-1", "", &done))

	if !registry.IsActive("run-1") {
		t.Fatal("应活跃")
	}

	// 任务结束后不再活跃（即使还没注销）
	done = true
	if registry.IsActive("run-1") {
		t.Fatal("结束后不该活跃")
	}

	// 空 id
	if registry.IsActive("") {
		t.Fatal("空 id 不该活跃")
	}

	// 不存在
	if registry.IsActive("ghost") {
		t.Fatal("不存在不该活跃")
	}
}

// 没有 done 函数的句柄视为活跃。
func TestRunRegistryIsActiveNoDoneFn(t *testing.T) {
	registry := NewRunRegistry()
	registry.Register(&RunHandle{RunID: "run-1"})

	if !registry.IsActive("run-1") {
		t.Fatal("无 done 应视为活跃")
	}
}

// ---------- 取消 ----------

// **先记原因再取消**。
func TestRunRegistryCancel(t *testing.T) {
	registry := NewRunRegistry()

	cancelCalled := false
	handle := makeHandle("run-1", "", nil)
	handle.cancel = func() { cancelCalled = true }
	registry.Register(handle)

	if !registry.Cancel("run-1", "user") {
		t.Fatal("应成功")
	}
	if !cancelCalled {
		t.Fatal("应调用取消")
	}
	// 原因应是映射后的完整码
	if registry.ReasonOf("run-1") != CancelReasonUser {
		t.Fatalf("原因不对：%q", registry.ReasonOf("run-1"))
	}
}

// 取消不存在的不报错。
func TestRunRegistryCancelMissing(t *testing.T) {
	registry := NewRunRegistry()

	if registry.Cancel("ghost", "user") {
		t.Fatal("不该成功")
	}
}

// **会话取消逐条计数**。
func TestRunRegistryCancelSession(t *testing.T) {
	registry := NewRunRegistry()
	registry.Register(makeHandle("run-1", "sess-1", nil))
	registry.Register(makeHandle("run-2", "sess-1", nil))
	registry.Register(makeHandle("run-3", "sess-2", nil))

	cancelled := registry.CancelSession("sess-1", "session")

	if cancelled != 2 {
		t.Fatalf("应取消 2 个：%d", cancelled)
	}
	// 另一个会话不受影响
	if registry.ReasonOf("run-3") != "" {
		t.Fatal("别的会话不该被取消")
	}

	// 空会话
	if registry.CancelSession("", "session") != 0 {
		t.Fatal("空会话应返回 0")
	}

	// 不存在的会话
	if registry.CancelSession("ghost", "session") != 0 {
		t.Fatal("不存在应返回 0")
	}
}

func TestRunRegistryReasonOf(t *testing.T) {
	registry := NewRunRegistry()
	registry.Register(makeHandle("run-1", "", nil))

	// 未取消时是空
	if registry.ReasonOf("run-1") != "" {
		t.Fatalf("应是空：%q", registry.ReasonOf("run-1"))
	}

	registry.Cancel("run-1", "idle")
	if registry.ReasonOf("run-1") != CancelReasonIdle {
		t.Fatalf("原因不对：%q", registry.ReasonOf("run-1"))
	}

	// 不存在
	if registry.ReasonOf("ghost") != "" {
		t.Fatalf("不存在应是空：%q", registry.ReasonOf("ghost"))
	}
}

// ---------- 列表 ----------

// **按 run_id 排序**。
func TestRunRegistryListActive(t *testing.T) {
	registry := NewRunRegistry()
	current := 1000.0
	registry.SetClock(func() float64 { return current })

	registry.Register(makeHandle("run-b", "sess-1", nil))
	registry.Register(makeHandle("run-a", "sess-1", nil))
	registry.Register(makeHandle("run-c", "sess-2", nil))

	current = 1005.5
	views := registry.ListActive("")

	if len(views) != 3 {
		t.Fatalf("应有 3 条：%d", len(views))
	}
	// **排序**
	if views[0].RunID != "run-a" || views[1].RunID != "run-b" || views[2].RunID != "run-c" {
		t.Fatalf("应排序：%v", views)
	}
	// 经过时间
	if views[0].ElapsedS != 5.5 {
		t.Fatalf("elapsed 不对：%v", views[0].ElapsedS)
	}
}

// 按会话过滤。
func TestRunRegistryListActiveSession(t *testing.T) {
	registry := NewRunRegistry()
	registry.Register(makeHandle("run-1", "sess-1", nil))
	registry.Register(makeHandle("run-2", "sess-2", nil))

	views := registry.ListActive("sess-1")

	if len(views) != 1 {
		t.Fatalf("应只 1 条：%d", len(views))
	}
	if views[0].RunID != "run-1" {
		t.Fatalf("会话不对：%v", views)
	}
}

// **时间保留 1 位小数**。
func TestRunRegistryListActiveRounding(t *testing.T) {
	registry := NewRunRegistry()
	current := 1000.0
	registry.SetClock(func() float64 { return current })
	registry.Register(makeHandle("run-1", "", nil))

	// 用非半数避免舍入方向争议
	current = 1003.14
	views := registry.ListActive("")

	if views[0].ElapsedS != 3.1 {
		t.Fatalf("应保留 1 位：%v", views[0].ElapsedS)
	}
}

func TestRunActiveViewDict(t *testing.T) {
	view := RunActiveView{
		RunID: "r", SessionID: "s", Profile: "p", ElapsedS: 1.5, IdleS: 0.5,
	}
	dict := view.Dict()

	if dict["run_id"] != "r" {
		t.Fatalf("run_id 不对：%v", dict)
	}
	if dict["elapsed_s"] != 1.5 {
		t.Fatalf("elapsed 不对：%v", dict)
	}
}

// ---------- 看门狗 ----------

// **两个阈值都 <=0 时整体短路**。
func TestWatchdogTickDisabled(t *testing.T) {
	registry := NewRunRegistry()
	current := 1000.0
	registry.SetClock(func() float64 { return current })

	done := false
	registry.Register(makeHandle("run-1", "", &done))

	current = 100000.0 // 很久以后

	// 两个都 0
	if fired := registry.WatchdogTick(0, 0, nil); len(fired) != 0 {
		t.Fatalf("不该触发：%v", fired)
	}
	// 负数也算关闭
	if fired := registry.WatchdogTick(-1, -1, nil); len(fired) != 0 {
		t.Fatalf("不该触发：%v", fired)
	}
	// 运行应仍在
	if registry.Size() != 1 {
		t.Fatal("不该被移除")
	}
	if registry.ReasonOf("run-1") != "" {
		t.Fatal("不该有原因")
	}
}

// 空闲超时触发。
func TestWatchdogTickIdle(t *testing.T) {
	registry := NewRunRegistry()
	current := 1000.0
	registry.SetClock(func() float64 { return current })
	registry.Register(makeHandle("run-1", "", nil))

	// 未超时
	current = 1200
	if fired := registry.WatchdogTick(300, 1800, nil); len(fired) != 0 {
		t.Fatalf("不该触发：%v", fired)
	}

	// 超时
	current = 1301
	fired := registry.WatchdogTick(300, 1800, nil)
	if len(fired) != 1 {
		t.Fatalf("应触发 1 个：%v", fired)
	}
	if fired[0] != "run-1" {
		t.Fatalf("run 不对：%v", fired)
	}
	if registry.ReasonOf("run-1") != CancelReasonIdle {
		t.Fatalf("原因应是 idle：%q", registry.ReasonOf("run-1"))
	}
}

// 总时长超限触发（需要持续 touch 保持不空闲）。
func TestWatchdogTickMaxRuntime(t *testing.T) {
	registry := NewRunRegistry()
	current := 1000.0
	registry.SetClock(func() float64 { return current })
	registry.Register(makeHandle("run-1", "", nil))

	// 每 100 秒 touch 一次，累计到 2900 秒
	// （必须 > 1800，否则总时长没超）
	for current = 1000; current <= 2900; current += 100 {
		registry.Touch("run-1")
	}

	fired := registry.WatchdogTick(300, 1800, nil)
	if len(fired) != 1 {
		t.Fatalf("应触发：%v", fired)
	}
	if registry.ReasonOf("run-1") != CancelReasonMaxRuntime {
		t.Fatalf("原因应是 max_runtime：%q", registry.ReasonOf("run-1"))
	}
}

// **idle 优先于 max_runtime**。
func TestWatchdogTickIdleTakesPrecedence(t *testing.T) {
	registry := NewRunRegistry()
	current := 1000.0
	registry.SetClock(func() float64 { return current })
	registry.Register(makeHandle("run-1", "", nil))

	// 又空闲又超时
	current = 5000

	fired := registry.WatchdogTick(300, 1800, nil)
	if len(fired) != 1 {
		t.Fatalf("应触发：%v", fired)
	}
	// **记 idle 而不是 max_runtime**
	if registry.ReasonOf("run-1") != CancelReasonIdle {
		t.Fatalf("应记 idle：%q", registry.ReasonOf("run-1"))
	}
}

// 只开一项也能工作。
func TestWatchdogTickPartialConfig(t *testing.T) {
	// 只开空闲
	registry := NewRunRegistry()
	current := 1000.0
	registry.SetClock(func() float64 { return current })
	registry.Register(makeHandle("run-1", "", nil))
	current = 2000

	fired := registry.WatchdogTick(300, 0, nil)
	if len(fired) != 1 || registry.ReasonOf("run-1") != CancelReasonIdle {
		t.Fatalf("只开空闲应触发：%v", fired)
	}

	// 只开总时长（持续 touch）
	registry = NewRunRegistry()
	current = 1000.0
	registry.SetClock(func() float64 { return current })
	registry.Register(makeHandle("run-2", "", nil))
	for current = 1000; current <= 2900; current += 100 {
		registry.Touch("run-2")
	}

	fired = registry.WatchdogTick(0, 1800, nil)
	if len(fired) != 1 || registry.ReasonOf("run-2") != CancelReasonMaxRuntime {
		t.Fatalf("只开总时长应触发：%v", fired)
	}
}

// 多个运行同时触发时结果有序。
func TestWatchdogTickMultiple(t *testing.T) {
	registry := NewRunRegistry()
	current := 1000.0
	registry.SetClock(func() float64 { return current })

	registry.Register(makeHandle("run-c", "", nil))
	registry.Register(makeHandle("run-a", "", nil))
	registry.Register(makeHandle("run-b", "", nil))

	current = 5000

	fired := registry.WatchdogTick(300, 1800, nil)

	if len(fired) != 3 {
		t.Fatalf("应触发 3 个：%v", fired)
	}
	// **有序**
	if fired[0] != "run-a" || fired[1] != "run-b" || fired[2] != "run-c" {
		t.Fatalf("应排序：%v", fired)
	}
}

// 显式 now 覆盖时钟。
func TestWatchdogTickNowOverride(t *testing.T) {
	registry := NewRunRegistry()
	current := 1000.0
	registry.SetClock(func() float64 { return current })
	registry.Register(makeHandle("run-1", "", nil))

	// 时钟仍在 1000，但显式传 5000
	override := 5000.0
	fired := registry.WatchdogTick(300, 1800, &override)

	if len(fired) != 1 {
		t.Fatalf("应触发：%v", fired)
	}
}

// ---------- 配置 ----------

func TestResolveRunRegistrySettings(t *testing.T) {
	// 默认
	settings := ResolveRunRegistrySettings(func(string) string { return "" })
	if settings.IdleTimeout != RunDefaultIdleTimeout {
		t.Fatalf("空闲应是默认：%d", settings.IdleTimeout)
	}
	if settings.MaxRuntime != RunDefaultMaxRuntime {
		t.Fatalf("总时长应是默认：%d", settings.MaxRuntime)
	}

	// 覆盖
	settings = ResolveRunRegistrySettings(func(name string) string {
		switch name {
		case "SUBAGENT_IDLE_TIMEOUT":
			return "60"
		case "SUBAGENT_MAX_RUNTIME":
			return "600"
		}
		return ""
	})
	if settings.IdleTimeout != 60 || settings.MaxRuntime != 600 {
		t.Fatalf("覆盖不对：%+v", settings)
	}
}

// **负值夹到 0**（等于关闭该项）。
func TestResolveRunRegistrySettingsNegative(t *testing.T) {
	settings := ResolveRunRegistrySettings(func(name string) string {
		switch name {
		case "SUBAGENT_IDLE_TIMEOUT":
			return "-100"
		case "SUBAGENT_MAX_RUNTIME":
			return "-1"
		}
		return ""
	})

	// **夹到 0 而不是回落默认**
	if settings.IdleTimeout != 0 {
		t.Fatalf("负值应夹到 0：%d", settings.IdleTimeout)
	}
	if settings.MaxRuntime != 0 {
		t.Fatalf("负值应夹到 0：%d", settings.MaxRuntime)
	}
}

// 非法值回落默认。
func TestResolveRunRegistrySettingsInvalid(t *testing.T) {
	settings := ResolveRunRegistrySettings(func(name string) string {
		switch name {
		case "SUBAGENT_IDLE_TIMEOUT":
			return "abc"
		case "SUBAGENT_MAX_RUNTIME":
			return "1.5"
		}
		return ""
	})

	if settings.IdleTimeout != RunDefaultIdleTimeout {
		t.Fatalf("非法应回落：%d", settings.IdleTimeout)
	}
	if settings.MaxRuntime != RunDefaultMaxRuntime {
		t.Fatalf("小数应回落：%d", settings.MaxRuntime)
	}
}

func TestDescribeRunRegistry(t *testing.T) {
	registry := NewRunRegistry()
	registry.Register(makeHandle("run-1", "sess-1", nil))

	desc := DescribeRunRegistry(registry, "")
	if !strings.Contains(desc, "1 active") {
		t.Fatalf("描述不对：%q", desc)
	}

	desc = DescribeRunRegistry(registry, "sess-1")
	if !strings.Contains(desc, "sess-1") {
		t.Fatalf("应含会话：%q", desc)
	}
}

// ---------- 端到端 ----------

// 登记 → 活跃 → 看门狗 → 取消的完整链路。
func TestRunRegistryEndToEnd(t *testing.T) {
	registry := NewRunRegistry()
	current := 1000.0
	registry.SetClock(func() float64 { return current })

	// 1. 登记两个运行
	done1, done2 := false, false
	registry.Register(makeHandle("run-1", "sess-1", &done1))
	registry.Register(makeHandle("run-2", "sess-1", &done2))

	// 2. 都在跑
	if !registry.IsActive("run-1") || !registry.IsActive("run-2") {
		t.Fatal("都该活跃")
	}
	if registry.SessionSize("sess-1") != 2 {
		t.Fatalf("会话应有 2 条：%d", registry.SessionSize("sess-1"))
	}

	// 3. run-1 结束并注销
	done1 = true
	registry.Unregister("run-1")
	if registry.IsActive("run-1") {
		t.Fatal("注销后不该活跃")
	}
	if registry.SessionSize("sess-1") != 1 {
		t.Fatalf("会话应剩 1 条：%d", registry.SessionSize("sess-1"))
	}

	// 4. 时间流逝，看门狗取消 run-2
	current = 2000
	fired := registry.WatchdogTick(300, 1800, nil)

	if len(fired) != 1 || fired[0] != "run-2" {
		t.Fatalf("应取消 run-2：%v", fired)
	}
	if registry.ReasonOf("run-2") != CancelReasonIdle {
		t.Fatalf("原因应是 idle：%q", registry.ReasonOf("run-2"))
	}

	// 5. 会话取消（对已取消的是幂等）
	cancelled := registry.CancelSession("sess-1", "session")
	if cancelled != 1 {
		t.Fatalf("应是 1：%d", cancelled)
	}
}

// 会话清理的完整链路。
func TestRunRegistrySessionCleanupEndToEnd(t *testing.T) {
	registry := NewRunRegistry()

	// 多个会话各登记若干运行
	registry.Register(makeHandle("a-1", "sess-a", nil))
	registry.Register(makeHandle("a-2", "sess-a", nil))
	registry.Register(makeHandle("b-1", "sess-b", nil))

	// 清掉 sess-a
	registry.CancelSession("sess-a", "session")
	registry.Unregister("a-1")
	registry.Unregister("a-2")

	// **sess-a 的索引应完全消失**
	if registry.SessionSize("sess-a") != 0 {
		t.Fatalf("索引应清理：%d", registry.SessionSize("sess-a"))
	}
	// sess-b 不受影响
	if registry.SessionSize("sess-b") != 1 {
		t.Fatalf("sess-b 不该受影响：%d", registry.SessionSize("sess-b"))
	}
	if registry.Size() != 1 {
		t.Fatalf("总量应是 1：%d", registry.Size())
	}
}

// 并发登记的竞态安全。
func TestRunRegistryConcurrent(t *testing.T) {
	registry := NewRunRegistry()

	const workers = 50
	var waiter = make(chan struct{}, workers)

	for i := 0; i < workers; i++ {
		go func(n int) {
			defer func() { waiter <- struct{}{} }()
			id := "run-" + strings.Repeat("a", n%5)
			registry.Register(makeHandle(id, "sess", nil))
			registry.Touch(id)
			registry.IsActive(id)
			registry.ListActive("")
		}(i)
	}

	for i := 0; i < workers; i++ {
		<-waiter
	}

	// 不 panic 且有内容即通过
	if registry.Size() == 0 {
		t.Fatal("应有登记")
	}
}
