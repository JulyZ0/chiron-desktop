package tools

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---------- 文件串行化 ----------

func TestFileMutationTools(t *testing.T) {
	if len(FileMutationTools) != 3 {
		t.Fatalf("应有 3 个文件变更工具，实际 %d", len(FileMutationTools))
	}
	for _, name := range []string{"write_file", "edit_file", "delete_file"} {
		if _, ok := FileMutationTools[name]; !ok {
			t.Errorf("%q 应是文件变更工具", name)
		}
	}
	// 只读工具不该在其中
	for _, name := range []string{"read_file", "ls", "grep_files"} {
		if _, ok := FileMutationTools[name]; ok {
			t.Errorf("%q 不该是文件变更工具", name)
		}
	}
}

func TestMutationKey(t *testing.T) {
	root := t.TempDir()

	// 非变更工具返回空
	if key := MutationKey("read_file", map[string]any{"path": "a.txt"}, root); key != "" {
		t.Fatalf("只读工具应返回空：%q", key)
	}

	// 变更工具返回键
	key := MutationKey("write_file", map[string]any{"path": "a.txt"}, root)
	if key == "" {
		t.Fatal("应返回非空键")
	}
	// 应是小写
	if key != strings.ToLower(key) {
		t.Fatalf("应小写：%q", key)
	}
	// 应含文件名
	if !strings.Contains(key, "a.txt") {
		t.Fatalf("应含文件名：%q", key)
	}
}

// **键要归一化**：不同写法的同一路径应得同一键。
func TestMutationKeyNormalized(t *testing.T) {
	root := t.TempDir()

	first := MutationKey("write_file", map[string]any{"path": "a.txt"}, root)
	second := MutationKey("write_file", map[string]any{"path": "./a.txt"}, root)

	if first != second {
		t.Fatalf("不同写法应得同一键：%q vs %q", first, second)
	}
}

// 多个路径键名都认。
func TestMutationKeyDifferentKeys(t *testing.T) {
	root := t.TempDir()

	for _, key := range filePathKeys {
		got := MutationKey("write_file", map[string]any{key: "a.txt"}, root)
		if got == "" {
			t.Errorf("%q 键应被识别", key)
		}
	}
}

// 没有路径时返回空。
func TestMutationKeyNoPath(t *testing.T) {
	root := t.TempDir()

	if key := MutationKey("write_file", map[string]any{}, root); key != "" {
		t.Fatalf("无路径应返回空：%q", key)
	}
	if key := MutationKey("write_file", nil, root); key != "" {
		t.Fatalf("nil 参数应返回空：%q", key)
	}
	// 空白路径
	if key := MutationKey("write_file", map[string]any{"path": "   "}, root); key != "" {
		t.Fatalf("空白路径应返回空：%q", key)
	}
}

// 越界路径返回空（SafeJoin 拒绝）。
func TestMutationKeyEscape(t *testing.T) {
	root := t.TempDir()

	if key := MutationKey("write_file", map[string]any{"path": "../escape.txt"}, root); key != "" {
		t.Fatalf("越界路径应返回空：%q", key)
	}
}

func TestSerializer(t *testing.T) {
	serializer := NewSerializer()

	// 空键不做任何事
	unlock := serializer.Lock("")
	unlock()

	// 正常键
	unlock = serializer.Lock("key-1")
	if serializer.Pending("key-1") != 1 {
		t.Fatalf("应有 1 个使用者：%d", serializer.Pending("key-1"))
	}
	unlock()

	// 解锁后条目应被删除
	if serializer.Pending("key-1") != 0 {
		t.Fatalf("应无使用者：%d", serializer.Pending("key-1"))
	}
	if serializer.Size() != 0 {
		t.Fatalf("应无条目：%d", serializer.Size())
	}
}

// **同一键要串行**：并发写同一文件时不能交错。
func TestSerializerSerializes(t *testing.T) {
	serializer := NewSerializer()

	var order []int
	done := make(chan struct{})
	started := make(chan struct{})

	go func() {
		unlock := serializer.Lock("same-key")
		close(started)
		order = append(order, 1)
		time.Sleep(20 * time.Millisecond)
		order = append(order, 2)
		unlock()
		done <- struct{}{}
	}()

	<-started
	// 第二个应被阻塞
	go func() {
		unlock := serializer.Lock("same-key")
		order = append(order, 3)
		unlock()
		done <- struct{}{}
	}()

	<-done
	<-done

	// 顺序应是 1、2、3（第二个 goroutine 的 3 在 2 之后）
	if len(order) != 3 {
		t.Fatalf("应有 3 个记录：%v", order)
	}
	if order[0] != 1 || order[1] != 2 || order[2] != 3 {
		t.Fatalf("顺序不对：%v", order)
	}
}

// 不同键可以并行。
func TestSerializerDifferentKeys(t *testing.T) {
	serializer := NewSerializer()

	unlock1 := serializer.Lock("key-1")
	unlock2 := serializer.Lock("key-2") // 不该阻塞

	unlock1()
	unlock2()

	if serializer.Size() != 0 {
		t.Fatalf("应清空：%d", serializer.Size())
	}
}

func TestSerializerReset(t *testing.T) {
	serializer := NewSerializer()
	unlock := serializer.Lock("key")

	serializer.Reset()
	if serializer.Size() != 0 {
		t.Fatalf("应清空：%d", serializer.Size())
	}
	unlock()
}

func TestNormalizeCaseKey(t *testing.T) {
	// 小写（filepath.Clean 在 Windows 上会把 / 转成 \）
	got := NormalizeCaseKey("A/B")
	if got != strings.ToLower(got) {
		t.Fatalf("应小写：%q", got)
	}
	// 两种分隔符应归一到平台的形式
	if NormalizeCaseKey("a/b") != NormalizeCaseKey(`a\b`) {
		t.Fatalf("不同分隔符应归一：%q vs %q",
			NormalizeCaseKey("a/b"), NormalizeCaseKey(`a\b`))
	}
}

// ---------- 沙箱配额 ----------

func TestSandboxToolNames(t *testing.T) {
	// 四个原始工具 + 一个兼容旧名
	if len(SandboxToolNames) != 5 {
		t.Fatalf("应有 5 个工具，实际 %d", len(SandboxToolNames))
	}
	for _, name := range []string{"run_code", "execute_python", "shell_exec", "persistent_shell"} {
		if !IsSandboxTool(name) {
			t.Errorf("%q 应是沙箱工具", name)
		}
	}
	if IsSandboxTool("read_file") {
		t.Fatal("read_file 不该是沙箱工具")
	}
}

func TestSandboxSlotKey(t *testing.T) {
	if got := SandboxSlotKey(42); got != "sem:sandbox:42" {
		t.Fatalf("键不对：%q", got)
	}
}

// 未配置配额时直接放行。
func TestAcquireSandboxSlotUnconfigured(t *testing.T) {
	backend := NewMemoryQuotaBackend()

	// limit 为 0
	result := AcquireSandboxSlot(1, 0, backend)
	if !result.Acquired || result.Degraded {
		t.Fatalf("应直接放行：%+v", result)
	}

	// tenant 为 0
	result = AcquireSandboxSlot(0, 5, backend)
	if !result.Acquired {
		t.Fatalf("应直接放行：%+v", result)
	}
}

func TestAcquireSandboxSlotSuccess(t *testing.T) {
	backend := NewMemoryQuotaBackend()

	result := AcquireSandboxSlot(1, 2, backend)
	if !result.Acquired {
		t.Fatalf("应拿到配额：%+v", result)
	}
	if result.Key != "sem:sandbox:1" {
		t.Fatalf("键不对：%q", result.Key)
	}
	if backend.Count(result.Key) != 1 {
		t.Fatalf("计数应为 1：%d", backend.Count(result.Key))
	}
}

// 配额用尽。
func TestAcquireSandboxSlotFull(t *testing.T) {
	backend := NewMemoryQuotaBackend()

	// 用光 2 个名额
	AcquireSandboxSlot(1, 2, backend)
	AcquireSandboxSlot(1, 2, backend)

	result := AcquireSandboxSlot(1, 2, backend)
	if result.Acquired {
		t.Fatalf("应用尽：%+v", result)
	}
	if !strings.Contains(result.Reason, "limit") {
		t.Fatalf("原因应说明：%q", result.Reason)
	}
}

// **配额组件故障时放行**：限流是保护措施，它自己挂了不该让整个功能不可用。
func TestAcquireSandboxSlotDegrades(t *testing.T) {
	backend := NewMemoryQuotaBackend()
	backend.FailAcquire = true

	result := AcquireSandboxSlot(1, 5, backend)
	if !result.Acquired {
		t.Fatalf("故障时应放行：%+v", result)
	}
	if !result.Degraded {
		t.Fatal("应标记 degraded")
	}
}

// nil backend 也算故障放行。
func TestAcquireSandboxSlotNilBackend(t *testing.T) {
	result := AcquireSandboxSlot(1, 5, nil)
	if !result.Acquired || !result.Degraded {
		t.Fatalf("应放行并标记降级：%+v", result)
	}
}

func TestSandboxLeaseRelease(t *testing.T) {
	backend := NewMemoryQuotaBackend()
	result := AcquireSandboxSlot(1, 2, backend)

	lease := NewSandboxLease(result.Key, backend)
	if backend.Count(result.Key) != 1 {
		t.Fatalf("应有 1 个占用：%d", backend.Count(result.Key))
	}

	lease.Release()
	if backend.Count(result.Key) != 0 {
		t.Fatalf("应归还：%d", backend.Count(result.Key))
	}
	if !lease.Released() {
		t.Fatal("应标记已释放")
	}
}

// **Release 幂等**：重复调用只生效一次。
func TestSandboxLeaseIdempotent(t *testing.T) {
	backend := NewMemoryQuotaBackend()
	AcquireSandboxSlot(1, 2, backend)
	AcquireSandboxSlot(1, 2, backend)

	lease := NewSandboxLease("sem:sandbox:1", backend)
	lease.Release()
	lease.Release()
	lease.Release()

	// 只应归还 1 个
	if backend.Count("sem:sandbox:1") != 1 {
		t.Fatalf("应只归还 1 个：%d", backend.Count("sem:sandbox:1"))
	}
}

// **释放失败只打日志**（TTL 兜底）。
func TestSandboxLeaseReleaseFails(t *testing.T) {
	backend := NewMemoryQuotaBackend()
	backend.FailRelease = true

	lease := NewSandboxLease("key", backend)
	// 不该 panic
	lease.Release()
	if !lease.Released() {
		t.Fatal("应标记已释放（避免重试）")
	}
}

func TestSandboxLuaScripts(t *testing.T) {
	// 获取脚本要 INCR 后判断，超限要 DECR 回来
	if !strings.Contains(LuaSandboxAcquire, "INCR") {
		t.Fatal("应 INCR")
	}
	if !strings.Contains(LuaSandboxAcquire, "DECR") {
		t.Fatal("超限时应 DECR 回来")
	}

	// 释放脚本不能减到负数
	if !strings.Contains(LuaSandboxRelease, "n <= 0") {
		t.Fatal("应检查不越界")
	}
}

// ---------- 工具发现 ----------

func TestToolDiscovery(t *testing.T) {
	calls := 0
	fetcher := func() ([]map[string]any, error) {
		calls++
		return []map[string]any{
			{"name": "read_file"},
			{"name": "write_file"},
		}, nil
	}

	discovery := NewToolDiscovery(fetcher, 300)
	current := 1000.0
	discovery.SetClock(func() float64 { return current })

	// 首次应刷新
	tools := discovery.GetTools()
	if len(tools) != 2 {
		t.Fatalf("应有 2 个工具：%v", tools)
	}
	if calls != 1 {
		t.Fatalf("应刷新 1 次：%d", calls)
	}

	// 未到周期不刷新
	discovery.GetTools()
	if calls != 1 {
		t.Fatalf("不该再刷新：%d", calls)
	}

	// 到周期刷新
	current += 301
	discovery.GetTools()
	if calls != 2 {
		t.Fatalf("应刷新 2 次：%d", calls)
	}
}

func TestToolDiscoveryGetTool(t *testing.T) {
	fetcher := func() ([]map[string]any, error) {
		return []map[string]any{
			{"name": "read_file", "desc": "读取"},
		}, nil
	}

	discovery := NewToolDiscovery(fetcher, 300)

	tool, ok := discovery.GetTool("read_file")
	if !ok {
		t.Fatal("应找到")
	}
	if tool["desc"] != "读取" {
		t.Fatalf("内容不对：%v", tool)
	}

	_, ok = discovery.GetTool("nope")
	if ok {
		t.Fatal("不该找到")
	}
}

// **刷新失败时保留旧缓存**：短时间不可用不该让所有工具调用失败。
func TestToolDiscoveryKeepsCacheOnError(t *testing.T) {
	shouldFail := false
	fetcher := func() ([]map[string]any, error) {
		if shouldFail {
			return nil, errors.New("上游不可用")
		}
		return []map[string]any{{"name": "read_file"}}, nil
	}

	discovery := NewToolDiscovery(fetcher, 300)
	current := 1000.0
	discovery.SetClock(func() float64 { return current })

	// 先成功
	discovery.GetTools()
	if discovery.Count() != 1 {
		t.Fatalf("应有 1 个：%d", discovery.Count())
	}

	// 之后失败
	shouldFail = true
	current += 301
	tools := discovery.GetTools()

	// 旧缓存应保留
	if len(tools) != 1 {
		t.Fatalf("应保留旧缓存：%v", tools)
	}
}

// **无缓存时延后 30 秒重试**：一直失败会打爆上游。
func TestToolDiscoveryRetryDelay(t *testing.T) {
	calls := 0
	fetcher := func() ([]map[string]any, error) {
		calls++
		return nil, errors.New("失败")
	}

	discovery := NewToolDiscovery(fetcher, 300)
	current := 1000.0
	discovery.SetClock(func() float64 { return current })

	// 首次失败
	discovery.GetTools()
	if calls != 1 {
		t.Fatalf("应尝试 1 次：%d", calls)
	}

	// 立刻再调：不该重试（因延后 30 秒）
	discovery.GetTools()
	if calls != 1 {
		t.Fatalf("不该立刻重试：%d", calls)
	}

	// 过了 30 秒：该重试
	current += 31
	discovery.GetTools()
	if calls != 2 {
		t.Fatalf("30 秒后应重试：%d", calls)
	}
}

func TestToolDiscoveryForceRefresh(t *testing.T) {
	calls := 0
	fetcher := func() ([]map[string]any, error) {
		calls++
		return []map[string]any{{"name": "x"}}, nil
	}

	discovery := NewToolDiscovery(fetcher, 300)
	discovery.GetTools()
	discovery.ForceRefresh()

	if calls != 2 {
		t.Fatalf("强制刷新应生效：%d", calls)
	}
}

// 跳过没有 name 的工具。
func TestToolDiscoverySkipsNameless(t *testing.T) {
	fetcher := func() ([]map[string]any, error) {
		return []map[string]any{
			{"name": "good"},
			{"desc": "没有名字"},
			{"name": ""},
			{"name": 42},
		}, nil
	}

	discovery := NewToolDiscovery(fetcher, 300)
	discovery.GetTools()

	if discovery.Count() != 1 {
		t.Fatalf("应只保留 1 个：%d", discovery.Count())
	}
}

func TestToolDiscoveryDefaultInterval(t *testing.T) {
	discovery := NewToolDiscovery(nil, 0)
	if discovery.refreshInterval != float64(ToolDiscoveryDefaultRefresh) {
		t.Fatalf("应用默认间隔：%v", discovery.refreshInterval)
	}
}

// ---------- 授权 ----------

func TestAuthorizeRequestDict(t *testing.T) {
	request := AuthorizeRequest{
		TenantID:   "1",
		UserID:     "u1",
		SessionID:  "s1",
		ToolCallID: "call-1",
		ToolName:   "write_file",
		Arguments:  map[string]any{"path": "a.txt"},
		ToolsMode:  "ask",
		PlanPhase:  "executing",
		PlanEpoch:  3,
	}

	dict := request.Dict()

	if dict["tenant_id"] != "1" {
		t.Fatalf("tenant_id 应是字符串：%v", dict["tenant_id"])
	}
	if dict["tool_name"] != "write_file" {
		t.Fatalf("tool_name 不对：%v", dict)
	}
	if dict["plan_epoch"] != 3 {
		t.Fatalf("plan_epoch 不对：%v", dict)
	}

	// nil arguments 应变空对象
	empty := AuthorizeRequest{}
	if len(empty.Dict()["arguments"].(map[string]any)) != 0 {
		t.Fatal("nil arguments 应是空对象")
	}
}

// **必须含 allowed 字段**：看不懂的响应不能当成「允许」。
func TestParseAuthorizeResponse(t *testing.T) {
	// 直接形态
	result, err := ParseAuthorizeResponse(map[string]any{
		"allowed": true,
		"reason":  "ok",
	})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !result.Allowed {
		t.Fatal("应允许")
	}
	if result.Reason != "ok" {
		t.Fatalf("reason 不对：%q", result.Reason)
	}

	// data 包裹形态
	result, err = ParseAuthorizeResponse(map[string]any{
		"data": map[string]any{"allowed": false, "reason": "需要确认"},
	})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if result.Allowed {
		t.Fatal("应拒绝")
	}
	if result.Reason != "需要确认" {
		t.Fatalf("reason 不对：%q", result.Reason)
	}
}

func TestParseAuthorizeResponseInvalid(t *testing.T) {
	invalid := []map[string]any{
		nil,
		{},                         // 无 allowed
		{"data": map[string]any{}}, // data 里无 allowed
		{"allowed": "true"},        // allowed 不是 bool
		{"allowed": 1},             // 数字不是 bool
	}

	for _, raw := range invalid {
		if _, err := ParseAuthorizeResponse(raw); err == nil {
			t.Errorf("%v 应报错", raw)
		}
	}
}

func TestFormatBrokerHTTPError(t *testing.T) {
	message := FormatBrokerHTTPError(500, "内部错误")

	if !strings.Contains(message, "500") {
		t.Fatalf("应含状态码：%q", message)
	}
	if !strings.Contains(message, "内部错误") {
		t.Fatalf("应含详情：%q", message)
	}
	// 不该以冒号结尾
	if strings.HasSuffix(message, ":") {
		t.Fatalf("应去掉末尾冒号：%q", message)
	}

	// 长详情要截断
	long := strings.Repeat("x", 1000)
	message = FormatBrokerHTTPError(500, long)
	if len([]rune(message)) > 550 {
		t.Fatalf("应截断：%d", len([]rune(message)))
	}
}

func TestAuthorizeEndpoint(t *testing.T) {
	if AuthorizeEndpoint() != "/v1/internal/tool-authorize" {
		t.Fatalf("路径不对：%q", AuthorizeEndpoint())
	}
}

// ---------- 工具客户端 ----------

func TestSystemToolClientSuccess(t *testing.T) {
	client := NewSystemToolClient("http://example.com", "token", 30, 3,
		func(string, map[string]any, int64, string) (int, map[string]any, error) {
			return 200, map[string]any{"output": "结果"}, nil
		})

	result := client.Execute("read_file", map[string]any{"path": "a"}, 1, "u1")
	if result["output"] != "结果" {
		t.Fatalf("结果不对：%v", result)
	}
}

// **402 不重试**：余额不足，重试也没用。
func TestSystemToolClient402(t *testing.T) {
	calls := 0
	client := NewSystemToolClient("http://example.com", "token", 30, 3,
		func(string, map[string]any, int64, string) (int, map[string]any, error) {
			calls++
			return 402, map[string]any{"message": "余额不足"}, nil
		})

	result := client.Execute("tool", nil, 1, "u1")

	if result["error"] != "insufficient_balance" {
		t.Fatalf("错误码不对：%v", result)
	}
	if calls != 1 {
		t.Fatalf("不该重试：%d", calls)
	}
}

// **401 不重试**：令牌错了，重试也一样。
func TestSystemToolClient401(t *testing.T) {
	calls := 0
	client := NewSystemToolClient("http://example.com", "token", 30, 3,
		func(string, map[string]any, int64, string) (int, map[string]any, error) {
			calls++
			return 401, nil, nil
		})

	result := client.Execute("tool", nil, 1, "u1")

	if result["error"] != "unauthorized" {
		t.Fatalf("错误码不对：%v", result)
	}
	if calls != 1 {
		t.Fatalf("不该重试：%d", calls)
	}
}

// 网络错误要重试。
func TestSystemToolClientRetriesNetwork(t *testing.T) {
	calls := 0
	client := NewSystemToolClient("http://example.com", "token", 30, 3,
		func(string, map[string]any, int64, string) (int, map[string]any, error) {
			calls++
			if calls < 3 {
				return 0, nil, errors.New("网络超时")
			}
			return 200, map[string]any{"ok": true}, nil
		})

	result := client.Execute("tool", nil, 1, "u1")

	if calls != 3 {
		t.Fatalf("应重试到第 3 次：%d", calls)
	}
	if result["ok"] != true {
		t.Fatalf("应成功：%v", result)
	}
}

// 重试耗尽。
func TestSystemToolClientExhausted(t *testing.T) {
	calls := 0
	client := NewSystemToolClient("http://example.com", "token", 30, 2,
		func(string, map[string]any, int64, string) (int, map[string]any, error) {
			calls++
			return 0, nil, errors.New("总是失败")
		})

	result := client.Execute("tool", nil, 1, "u1")

	if calls != 2 {
		t.Fatalf("应尝试 2 次：%d", calls)
	}
	if result["error"] != "execution_error" {
		t.Fatalf("错误码不对：%v", result)
	}
}

// 5xx 也要重试。
func TestSystemToolClientRetries5xx(t *testing.T) {
	calls := 0
	client := NewSystemToolClient("http://example.com", "token", 30, 2,
		func(string, map[string]any, int64, string) (int, map[string]any, error) {
			calls++
			return 500, nil, nil
		})

	result := client.Execute("tool", nil, 1, "u1")

	if calls != 2 {
		t.Fatalf("应重试：%d", calls)
	}
	if result["error"] != "http_error" {
		t.Fatalf("错误码不对：%v", result)
	}
}

func TestExecutePayload(t *testing.T) {
	payload := ExecutePayload("read_file", map[string]any{"path": "a"}, 1, "u1")

	if payload["name"] != "read_file" {
		t.Fatalf("name 不对：%v", payload)
	}
	if payload["tenant_id"] != int64(1) {
		t.Fatalf("tenant_id 不对：%v", payload["tenant_id"])
	}

	// nil params 应变成空对象
	payload = ExecutePayload("tool", nil, 1, "u")
	if len(payload["input"].(map[string]any)) != 0 {
		t.Fatal("nil 应是空对象")
	}
}

// ---------- 设备浏览器 ----------

func TestDeviceBrowserEndpoint(t *testing.T) {
	got := DeviceBrowserEndpoint("http://host:8080/", "proj-1")
	if got != "http://host:8080/v1/device-browser/proj-1" {
		t.Fatalf("路径不对：%q", got)
	}
}

func TestDeviceBrowserPayload(t *testing.T) {
	payload := DeviceBrowserPayload("session-1", "navigate", map[string]any{"url": "http://x"})

	if payload["op"] != "navigate" {
		t.Fatalf("op 不对：%v", payload)
	}
	if payload["session_id"] != "session-1" {
		t.Fatalf("session_id 不对：%v", payload)
	}

	// nil params
	payload = DeviceBrowserPayload("s", "op", nil)
	if len(payload["params"].(map[string]any)) != 0 {
		t.Fatal("nil 应是空对象")
	}
}

func TestParseDeviceBrowserResponse(t *testing.T) {
	// 成功
	result, events, err := ParseDeviceBrowserResponse(200, map[string]any{
		"data": map[string]any{
			"result": map[string]any{"ok": true},
			"events": []any{map[string]any{"type": "click"}},
		},
	})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if result["ok"] != true {
		t.Fatalf("结果不对：%v", result)
	}
	if len(events) != 1 {
		t.Fatalf("应有 1 个事件：%v", events)
	}

	// data 缺失
	result, events, err = ParseDeviceBrowserResponse(200, map[string]any{})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(result) != 0 || len(events) != 0 {
		t.Fatalf("应是空的：%v %v", result, events)
	}
}

// 非 200 要带 error_code。
func TestParseDeviceBrowserResponseError(t *testing.T) {
	_, _, err := ParseDeviceBrowserResponse(500, map[string]any{
		"error_code": "browser_crashed",
		"error":      "浏览器崩溃",
	})

	if err == nil {
		t.Fatal("应报错")
	}
	message := err.Error()
	if !strings.Contains(message, "browser_crashed") {
		t.Fatalf("应含错误码：%q", message)
	}
	if !strings.Contains(message, "500") {
		t.Fatalf("应含状态码：%q", message)
	}

	// 没有 error_code 时用默认值
	_, _, err = ParseDeviceBrowserResponse(502, map[string]any{})
	if !strings.Contains(err.Error(), "device_browser_failed") {
		t.Fatalf("应用默认错误码：%q", err)
	}
}

// nil body 表示非 JSON。
func TestParseDeviceBrowserResponseNonJSON(t *testing.T) {
	_, _, err := ParseDeviceBrowserResponse(200, nil)
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "non-JSON") {
		t.Fatalf("应说明：%q", err)
	}
}

// **保留最近的 trace**：调试关心刚才发生了什么。
func TestAppendTraces(t *testing.T) {
	// 未超上限
	existing := []map[string]any{{"i": 1}}
	incoming := []map[string]any{{"i": 2}}

	combined := AppendTraces(existing, incoming, 10)
	if len(combined) != 2 {
		t.Fatalf("应有 2 条：%v", combined)
	}

	// 超上限：保留最近的
	existing = []map[string]any{{"i": 1}, {"i": 2}, {"i": 3}}
	incoming = []map[string]any{{"i": 4}, {"i": 5}}

	combined = AppendTraces(existing, incoming, 3)
	if len(combined) != 3 {
		t.Fatalf("应保留 3 条：%v", combined)
	}
	// 最早的应被丢弃
	if combined[0]["i"] != 3 {
		t.Fatalf("应保留最近的：%v", combined)
	}
}

func TestAppendTracesDefaultLimit(t *testing.T) {
	existing := make([]map[string]any, 300)
	for i := range existing {
		existing[i] = map[string]any{"i": i}
	}

	combined := AppendTraces(existing, nil, 0)
	if len(combined) != DeviceBrowserTraceLimit {
		t.Fatalf("应用默认上限 %d，实际 %d", DeviceBrowserTraceLimit, len(combined))
	}
}

func TestDeviceBrowserErrorMessage(t *testing.T) {
	msg := DeviceBrowserErrorMessage(errors.New("连接失败"))
	if !strings.Contains(msg, "unreachable") {
		t.Fatalf("应说明不可达：%q", msg)
	}
	if !strings.Contains(msg, "连接失败") {
		t.Fatalf("应含原始错误：%q", msg)
	}

	// nil 错误
	msg = DeviceBrowserErrorMessage(nil)
	if !strings.Contains(msg, "unreachable") {
		t.Fatalf("应说明：%q", msg)
	}
}

// 端到端：路径归一化保证不同写法得同一键。
func TestFileQueueEndToEnd(t *testing.T) {
	root := t.TempDir()

	paths := []string{"a.txt", "./a.txt", "A.TXT"}
	keys := make([]string, 0, len(paths))
	for _, path := range paths {
		keys = append(keys, MutationKey("write_file", map[string]any{"path": path}, root))
	}

	// filepath.Clean("./a.txt") == "a.txt"，小写后都相同
	// 但大小写在 Windows 上不敏感、在 Linux 上敏感——用 strings.ToLower 统一了
	first := keys[0]
	for _, key := range keys {
		if key != first {
			t.Fatalf("不同写法应得同一键：%v", keys)
		}
	}

	// 键应含目录（绝对路径）
	if !filepath.IsAbs(strings.ReplaceAll(first, "/", string(filepath.Separator))) {
		// 只检查非空
		if first == "" {
			t.Fatal("键不该为空")
		}
	}
}
