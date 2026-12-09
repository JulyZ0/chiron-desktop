package plugins

import (
	"errors"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/queue"
)

func TestOwnerLeaseConstants(t *testing.T) {
	if LeaseKeyOwnerPrefix != "mcp:owner:" {
		t.Fatalf("归属前缀不对：%q", LeaseKeyOwnerPrefix)
	}
	if LeaseKeyToolsPrefix != "mcp:tools:" {
		t.Fatalf("工具前缀不对：%q", LeaseKeyToolsPrefix)
	}
	if LeaseChannelInvokePrefix != "mcp:invoke:" {
		t.Fatalf("调用通道不对：%q", LeaseChannelInvokePrefix)
	}
	if LeaseMinTTLSeconds != 30 {
		t.Fatalf("TTL 下限不对：%d", LeaseMinTTLSeconds)
	}
	if BridgeMinTimeoutSeconds != 1.0 {
		t.Fatalf("超时下限不对：%v", BridgeMinTimeoutSeconds)
	}
	if BridgeDefaultTimeoutSeconds != 30.0 {
		t.Fatalf("默认超时不对：%v", BridgeDefaultTimeoutSeconds)
	}
}

// **三个脚本都必须先比对所有者**。
func TestLeaseLuaScripts(t *testing.T) {
	// 获取用 SET NX EX（原子）
	if !strings.Contains(LeaseAcquireLua, "'NX'") {
		t.Fatalf("获取脚本应用 NX：%q", LeaseAcquireLua)
	}
	if !strings.Contains(LeaseAcquireLua, "'EX'") {
		t.Fatalf("获取脚本应用 EX：%q", LeaseAcquireLua)
	}

	// **续期与释放都要比对所有者**
	for name, script := range map[string]string{
		"renew":   LeaseRenewLua,
		"release": LeaseReleaseLua,
	} {
		if !strings.Contains(script, "GET") {
			t.Errorf("%s 脚本应读取现值：%q", name, script)
		}
		if !strings.Contains(script, "== ARGV[1]") {
			t.Errorf("%s 脚本应比对所有者：%q", name, script)
		}
	}
}

func TestLeaseKeys(t *testing.T) {
	t.Setenv(queue.HeartbeatOriginsEnv, "")

	if got := OwnerKey("u1"); got != "mcp:owner:u1" {
		t.Fatalf("归属键不对：%q", got)
	}
	if got := ToolsKey("u1"); got != "mcp:tools:u1" {
		t.Fatalf("工具键不对：%q", got)
	}
	if got := InvokeChannel("i1"); got != "mcp:invoke:i1" {
		t.Fatalf("调用通道不对：%q", got)
	}
	if got := ReplyChannel("i1"); got != "mcp:reply:i1" {
		t.Fatalf("回复通道不对：%q", got)
	}

	// 环境前缀
	t.Setenv(queue.HeartbeatOriginsEnv, "test:")
	if got := OwnerKey("u1"); got != "test:mcp:owner:u1" {
		t.Fatalf("应加前缀：%q", got)
	}
}

// ---------- 租约 ----------

// **TTL 下限 30**。
func TestNewMCPOwnerLeaseTTLFloor(t *testing.T) {
	lease := NewMCPOwnerLease(LeaseOptions{InstanceID: "i1", TTLSeconds: 5})
	if lease.TTLSeconds() != LeaseMinTTLSeconds {
		t.Fatalf("应夹到 30：%d", lease.TTLSeconds())
	}

	lease = NewMCPOwnerLease(LeaseOptions{InstanceID: "i1", TTLSeconds: 120})
	if lease.TTLSeconds() != 120 {
		t.Fatalf("应保留：%d", lease.TTLSeconds())
	}
}

// **不可用时所有操作都成功**。
func TestMCPOwnerLeaseDisabled(t *testing.T) {
	lease := NewMCPOwnerLease(LeaseOptions{InstanceID: "i1", Enabled: false})

	if lease.Enabled() {
		t.Fatal("应报告不可用")
	}
	// **获取"成功"**
	if !lease.Acquire("u1") {
		t.Fatal("不可用时应返回 true")
	}
	// **续期成功且非 nil**
	renewed := lease.Renew("u1")
	if renewed == nil || !*renewed {
		t.Fatalf("不可用时应返回 true：%v", renewed)
	}
	// 释放不 panic
	lease.Release("u1")
	// 归属为空
	if got := lease.OwnerOf("u1"); got != "" {
		t.Fatalf("应是空：%q", got)
	}
	// 工具为空
	if got := lease.ReadTools("u1"); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// **空 user_id 也走"成功"路径**。
func TestMCPOwnerLeaseEmptyUser(t *testing.T) {
	lease := NewMCPOwnerLease(LeaseOptions{
		InstanceID: "i1",
		Enabled:    true,
		Evaluate: func(string, string, []any) (int, error) {
			t.Fatal("空 user_id 不该调脚本")
			return 0, nil
		},
	})

	if !lease.Acquire("") {
		t.Fatal("应返回 true")
	}
	if renewed := lease.Renew(""); renewed == nil || !*renewed {
		t.Fatal("应返回 true")
	}
	lease.Release("")
	if got := lease.OwnerOf(""); got != "" {
		t.Fatal("应是空")
	}
}

// 获取成功与失败。
func TestMCPOwnerLeaseAcquire(t *testing.T) {
	// 成功
	lease := NewMCPOwnerLease(LeaseOptions{
		InstanceID: "i1", TTLSeconds: 60, Enabled: true,
		Evaluate: func(script, key string, args []any) (int, error) {
			if script != LeaseAcquireLua {
				t.Errorf("脚本不对")
			}
			if key != OwnerKey("u1") {
				t.Errorf("键不对：%q", key)
			}
			// **参数是 instance 与 ttl**
			if len(args) != 2 || args[0] != "i1" || args[1] != 60 {
				t.Errorf("参数不对：%v", args)
			}
			return 1, nil
		},
	})
	if !lease.Acquire("u1") {
		t.Fatal("应成功")
	}

	// 别人持有
	lease = NewMCPOwnerLease(LeaseOptions{
		InstanceID: "i1", Enabled: true,
		Evaluate: func(string, string, []any) (int, error) { return 0, nil },
	})
	if lease.Acquire("u1") {
		t.Fatal("不该成功")
	}

	// **出错 → 不接管**
	lease = NewMCPOwnerLease(LeaseOptions{
		InstanceID: "i1", Enabled: true,
		Evaluate: func(string, string, []any) (int, error) {
			return 0, errors.New("redis down")
		},
	})
	if lease.Acquire("u1") {
		t.Fatal("出错不该接管")
	}
}

// **续期的三态**。
func TestMCPOwnerLeaseRenewThreeStates(t *testing.T) {
	// 1. 成功
	lease := NewMCPOwnerLease(LeaseOptions{
		InstanceID: "i1", Enabled: true,
		Evaluate: func(string, string, []any) (int, error) { return 1, nil },
	})
	renewed := lease.Renew("u1")
	if renewed == nil || !*renewed {
		t.Fatalf("应成功：%v", renewed)
	}

	// 2. **已失去所有权**
	lease = NewMCPOwnerLease(LeaseOptions{
		InstanceID: "i1", Enabled: true,
		Evaluate: func(string, string, []any) (int, error) { return 0, nil },
	})
	renewed = lease.Renew("u1")
	if renewed == nil {
		t.Fatal("应是明确的 false 而不是 nil")
	}
	if *renewed {
		t.Fatal("应是 false")
	}

	// 3. **出错 → nil（保留所有权）**
	lease = NewMCPOwnerLease(LeaseOptions{
		InstanceID: "i1", Enabled: true,
		Evaluate: func(string, string, []any) (int, error) {
			return 0, errors.New("redis down")
		},
	})
	renewed = lease.Renew("u1")
	if renewed != nil {
		t.Fatalf("出错应返回 nil（保留）：%v", renewed)
	}
}

// 释放总是静默。
func TestMCPOwnerLeaseRelease(t *testing.T) {
	called := false
	lease := NewMCPOwnerLease(LeaseOptions{
		InstanceID: "i1", Enabled: true,
		Evaluate: func(script, key string, args []any) (int, error) {
			called = true
			if script != LeaseReleaseLua {
				t.Errorf("脚本不对")
			}
			// **释放只传 instance，不传 ttl**
			if len(args) != 1 || args[0] != "i1" {
				t.Errorf("参数不对：%v", args)
			}
			return 1, nil
		},
	})

	lease.Release("u1")

	if !called {
		t.Fatal("应调用脚本")
	}

	// **出错不 panic**
	lease = NewMCPOwnerLease(LeaseOptions{
		InstanceID: "i1", Enabled: true,
		Evaluate: func(string, string, []any) (int, error) {
			return 0, errors.New("boom")
		},
	})
	lease.Release("u1")
}

func TestMCPOwnerLeaseOwnerOf(t *testing.T) {
	store := map[string]string{"mcp:owner:u1": "i9"}

	lease := NewMCPOwnerLease(LeaseOptions{
		InstanceID: "i1", Enabled: true,
		Get: func(key string) (string, error) {
			if value, exists := store[key]; exists {
				return value, nil
			}
			return "", nil
		},
	})

	if got := lease.OwnerOf("u1"); got != "i9" {
		t.Fatalf("归属不对：%q", got)
	}
	// 无归属
	if got := lease.OwnerOf("u2"); got != "" {
		t.Fatalf("应是空：%q", got)
	}

	// **读失败 → 空**
	lease = NewMCPOwnerLease(LeaseOptions{
		InstanceID: "i1", Enabled: true,
		Get: func(string) (string, error) { return "", errors.New("down") },
	})
	if got := lease.OwnerOf("u1"); got != "" {
		t.Fatalf("应空：%q", got)
	}
}

// ---------- 工具清单 ----------

func TestMCPOwnerLeasePublishTools(t *testing.T) {
	var storedKey, storedValue string
	var storedTTL int

	lease := NewMCPOwnerLease(LeaseOptions{
		InstanceID: "i1", TTLSeconds: 90, Enabled: true,
		Set: func(key, value string, ttl int) error {
			storedKey, storedValue, storedTTL = key, value, ttl
			return nil
		},
	})

	lease.PublishTools("u1", []map[string]any{
		{"name": "read", "description": "读"},
	})

	if storedKey != ToolsKey("u1") {
		t.Fatalf("键不对：%q", storedKey)
	}
	if storedTTL != 90 {
		t.Fatalf("TTL 不对：%d", storedTTL)
	}
	// **中文不被转义**（ensure_ascii=False 等价）
	if !strings.Contains(storedValue, "读") {
		t.Fatalf("应保留 UTF-8：%q", storedValue)
	}
}

// **三处容错**。
func TestMCPOwnerLeaseReadTools(t *testing.T) {
	// 正常
	lease := NewMCPOwnerLease(LeaseOptions{
		InstanceID: "i1", Enabled: true,
		Get: func(string) (string, error) {
			return `[{"name":"read"},{"name":"write"}]`, nil
		},
	})
	tools := lease.ReadTools("u1")
	if len(tools) != 2 {
		t.Fatalf("应有 2 个：%v", tools)
	}
	if tools[0]["name"] != "read" {
		t.Fatalf("内容不对：%v", tools[0])
	}

	// **非法 JSON → 空**
	lease = NewMCPOwnerLease(LeaseOptions{
		InstanceID: "i1", Enabled: true,
		Get: func(string) (string, error) { return "{not json", nil },
	})
	if len(lease.ReadTools("u1")) != 0 {
		t.Fatal("非法 JSON 应是空")
	}

	// **非数组 → 空**
	lease = NewMCPOwnerLease(LeaseOptions{
		InstanceID: "i1", Enabled: true,
		Get: func(string) (string, error) { return `{"a":1}`, nil },
	})
	if len(lease.ReadTools("u1")) != 0 {
		t.Fatal("非数组应是空")
	}

	// **读失败 → 空**
	lease = NewMCPOwnerLease(LeaseOptions{
		InstanceID: "i1", Enabled: true,
		Get: func(string) (string, error) { return "", errors.New("down") },
	})
	if len(lease.ReadTools("u1")) != 0 {
		t.Fatal("读失败应是空")
	}

	// 空值 → 空
	lease = NewMCPOwnerLease(LeaseOptions{
		InstanceID: "i1", Enabled: true,
		Get: func(string) (string, error) { return "", nil },
	})
	if len(lease.ReadTools("u1")) != 0 {
		t.Fatal("空值应是空")
	}
}

// 往返。
func TestToolsRoundTrip(t *testing.T) {
	var stored string

	lease := NewMCPOwnerLease(LeaseOptions{
		InstanceID: "i1", TTLSeconds: 60, Enabled: true,
		Set: func(key, value string, ttl int) error {
			stored = value
			return nil
		},
		Get: func(string) (string, error) { return stored, nil },
	})

	original := []map[string]any{
		{"name": "read", "description": "读取文件"},
		{"name": "write", "description": "写入文件"},
	}
	lease.PublishTools("u1", original)

	read := lease.ReadTools("u1")

	if len(read) != 2 {
		t.Fatalf("应有 2 个：%v", read)
	}
	if read[0]["description"] != "读取文件" {
		t.Fatalf("往返丢了中文：%v", read[0])
	}
}

// ---------- 桥接载荷 ----------

func TestBuildInvokePayload(t *testing.T) {
	encoded, err := BuildInvokePayload("req-1", "inst-b", "read_file",
		map[string]any{"path": "a.txt"})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	request := ParseInvokeRequest(encoded)
	if request == nil {
		t.Fatal("应能解析回去")
	}
	if request.RequestID != "req-1" {
		t.Fatalf("请求 id 不对：%q", request.RequestID)
	}
	if request.ReplyTo != "inst-b" {
		t.Fatalf("回程路由不对：%q", request.ReplyTo)
	}
	if request.Tool != "read_file" {
		t.Fatalf("工具名不对：%q", request.Tool)
	}
	if request.Args["path"] != "a.txt" {
		t.Fatalf("参数不对：%v", request.Args)
	}
}

// **nil args 变成空对象**（不是 null）。
func TestBuildInvokePayloadNilArgs(t *testing.T) {
	encoded, err := BuildInvokePayload("r", "i", "t", nil)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !strings.Contains(encoded, `"args":{}`) {
		t.Fatalf("应该是空对象：%q", encoded)
	}
}

// **非法消息丢弃**。
func TestParseInvokeRequestInvalid(t *testing.T) {
	if got := ParseInvokeRequest("{not json"); got != nil {
		t.Fatal("非法 JSON 应丢弃")
	}
	// 缺 reply_to
	if got := ParseInvokeRequest(`{"req_id":"r","tool":"t"}`); got != nil {
		t.Fatal("缺 reply_to 应丢弃")
	}
	// 缺 req_id
	if got := ParseInvokeRequest(`{"reply_to":"i","tool":"t"}`); got != nil {
		t.Fatal("缺 req_id 应丢弃")
	}
	// 空 args → 空对象
	got := ParseInvokeRequest(`{"req_id":"r","reply_to":"i","tool":"t"}`)
	if got == nil || len(got.Args) != 0 {
		t.Fatalf("空 args 应是空对象：%v", got)
	}
}

func TestBuildReplyPayload(t *testing.T) {
	// 成功
	encoded, err := BuildReplyPayload("req-1", "结果", nil)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	reply := ParseReplyPayload(encoded)
	if reply == nil || !reply.OK {
		t.Fatalf("应成功：%v", reply)
	}
	if reply.Result != "结果" {
		t.Fatalf("结果不对：%v", reply.Result)
	}

	// **失败如实回传**
	encoded, err = BuildReplyPayload("req-2", nil, errors.New("远端炸了"))
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	reply = ParseReplyPayload(encoded)
	if reply == nil || reply.OK {
		t.Fatalf("应失败：%v", reply)
	}
	if !strings.Contains(reply.ErrorMessage, "远端炸了") {
		t.Fatalf("应含原因：%q", reply.ErrorMessage)
	}
}

// **失败但无消息时给兜底**。
func TestParseReplyPayloadFallback(t *testing.T) {
	reply := ParseReplyPayload(`{"req_id":"r","ok":false}`)

	if reply == nil {
		t.Fatal("应解析")
	}
	if reply.ErrorMessage != "remote MCP call failed" {
		t.Fatalf("应用兜底：%q", reply.ErrorMessage)
	}
}

func TestParseReplyPayloadInvalid(t *testing.T) {
	if got := ParseReplyPayload("{bad"); got != nil {
		t.Fatal("非法 JSON 应丢弃")
	}
	if got := ParseReplyPayload(`{"ok":true}`); got != nil {
		t.Fatal("缺 req_id 应丢弃")
	}
}

func TestBridgeTimeout(t *testing.T) {
	// **下限 1 秒**
	if got := BridgeTimeout(0.1); got != BridgeMinTimeoutSeconds {
		t.Fatalf("应夹到 1：%v", got)
	}
	if got := BridgeTimeout(0); got != BridgeMinTimeoutSeconds {
		t.Fatalf("应夹到 1：%v", got)
	}
	if got := BridgeTimeout(15); got != 15 {
		t.Fatalf("应保留：%v", got)
	}
}

// 超时消息要说明 owner 可能下线。
func TestBridgeTimeoutMessage(t *testing.T) {
	msg := BridgeTimeoutMessage("inst-a", "read_file", 30)

	for _, expected := range []string{"inst-a", "read_file", "30", "owner 可能已下线"} {
		if !strings.Contains(msg, expected) {
			t.Errorf("应含 %q：%q", expected, msg)
		}
	}
}

func TestDescribeOwnerLease(t *testing.T) {
	if got := DescribeOwnerLease(nil); !strings.Contains(got, "none") {
		t.Fatalf("应说明无：%q", got)
	}

	disabled := NewMCPOwnerLease(LeaseOptions{InstanceID: "i1"})
	if got := DescribeOwnerLease(disabled); !strings.Contains(got, "disabled") {
		t.Fatalf("应说明禁用：%q", got)
	}

	enabled := NewMCPOwnerLease(LeaseOptions{
		InstanceID: "i1", TTLSeconds: 60, Enabled: true,
	})
	got := DescribeOwnerLease(enabled)
	if !strings.Contains(got, "enabled") || !strings.Contains(got, "ttl=60s") {
		t.Fatalf("描述不对：%q", got)
	}
}

func TestDescribeBridge(t *testing.T) {
	got := DescribeBridge("i1", 0.5)

	if !strings.Contains(got, "i1") {
		t.Fatalf("应含实例：%q", got)
	}
	// **超时被夹到 1**
	if !strings.Contains(got, "timeout=1s") {
		t.Fatalf("应夹到 1：%q", got)
	}
}

// ---------- 端到端 ----------

// 两个实例竞争同一用户的完整链路。
func TestOwnerLeaseContentionEndToEnd(t *testing.T) {
	t.Setenv(queue.HeartbeatOriginsEnv, "")

	// 模拟 Redis 里的归属状态
	owner := ""

	newLease := func(instanceID string) *MCPOwnerLease {
		return NewMCPOwnerLease(LeaseOptions{
			InstanceID: instanceID,
			TTLSeconds: 60,
			Enabled:    true,
			Evaluate: func(script, key string, args []any) (int, error) {
				instance := args[0].(string)
				switch script {
				case LeaseAcquireLua:
					if owner == "" {
						owner = instance
						return 1, nil
					}
					return 0, nil
				case LeaseRenewLua:
					if owner == instance {
						return 1, nil
					}
					return 0, nil
				case LeaseReleaseLua:
					if owner == instance {
						owner = ""
						return 1, nil
					}
					return 0, nil
				}
				return 0, nil
			},
		})
	}

	first := newLease("inst-a")
	second := newLease("inst-b")

	// 1. A 接管
	if !first.Acquire("user-1") {
		t.Fatal("A 应接管")
	}
	// 2. **B 接管失败**
	if second.Acquire("user-1") {
		t.Fatal("B 不该接管")
	}
	// 3. A 续期成功
	if renewed := first.Renew("user-1"); renewed == nil || !*renewed {
		t.Fatal("A 应续期成功")
	}
	// 4. **B 续期明确失败**
	renewed := second.Renew("user-1")
	if renewed == nil || *renewed {
		t.Fatal("B 应明确失败")
	}
	// 5. **B 释放无效**（不能删 A 的租约）
	second.Release("user-1")
	if owner != "inst-a" {
		t.Fatalf("B 不该删掉 A 的租约：%q", owner)
	}
	// 6. A 释放
	first.Release("user-1")
	if owner != "" {
		t.Fatalf("应释放：%q", owner)
	}
	// 7. B 现在可以接管
	if !second.Acquire("user-1") {
		t.Fatal("释放后 B 应能接管")
	}
}

// 续期时 Redis 抖动不应放弃所有权。
func TestRenewOnRedisFailureKeepsOwnershipEndToEnd(t *testing.T) {
	failing := true

	lease := NewMCPOwnerLease(LeaseOptions{
		InstanceID: "i1", Enabled: true,
		Evaluate: func(string, string, []any) (int, error) {
			if failing {
				return 0, errors.New("timeout")
			}
			return 1, nil
		},
	})

	// 抖动期间：nil = 保留
	if renewed := lease.Renew("u1"); renewed != nil {
		t.Fatalf("抖动时应返回 nil（保留）：%v", renewed)
	}

	// 恢复后：正常续期
	failing = false
	if renewed := lease.Renew("u1"); renewed == nil || !*renewed {
		t.Fatal("恢复后应续期成功")
	}
}

// 跨实例调用的完整载荷往返。
func TestBridgeEndToEnd(t *testing.T) {
	t.Setenv(queue.HeartbeatOriginsEnv, "")

	// 1. 调用方构造载荷
	encoded, err := BuildInvokePayload("req-42", "inst-caller", "grep",
		map[string]any{"pattern": "needle", "path": "src"})
	if err != nil {
		t.Fatalf("构造失败：%v", err)
	}

	// 2. 被调方解析
	request := ParseInvokeRequest(encoded)
	if request == nil {
		t.Fatal("应解析")
	}
	// 3. 被调方构造回复
	replyEncoded, err := BuildReplyPayload(request.RequestID,
		map[string]any{"matches": 3}, nil)
	if err != nil {
		t.Fatalf("构造回复失败：%v", err)
	}

	// 4. 调用方解析回复
	reply := ParseReplyPayload(replyEncoded)
	if reply == nil || !reply.OK {
		t.Fatalf("应成功：%v", reply)
	}
	if reply.RequestID != "req-42" {
		t.Fatalf("配对失败：%q", reply.RequestID)
	}
	result, isMap := reply.Result.(map[string]any)
	if !isMap {
		t.Fatalf("结果类型不对：%T", reply.Result)
	}
	if result["matches"] != float64(3) {
		t.Fatalf("结果值不对：%v", result)
	}

	// 5. **通道名用于路由**
	if InvokeChannel("inst-owner") != "mcp:invoke:inst-owner" {
		t.Fatal("调用通道路由不对")
	}
	if ReplyChannel("inst-caller") != "mcp:reply:inst-caller" {
		t.Fatal("回复通道路由不对")
	}
}
