package mcp

import (
	"net"
	"strings"
	"testing"
)

func TestMCPConstants(t *testing.T) {
	if MCPProtocolVersion != "2025-06-18" {
		t.Fatalf("版本不对：%q", MCPProtocolVersion)
	}
	if MCPMaxListPages != 50 {
		t.Fatalf("分页上限不对：%d", MCPMaxListPages)
	}
	if MCPRequestTimeoutSeconds != 30.0 {
		t.Fatalf("请求超时不对：%v", MCPRequestTimeoutSeconds)
	}
	if MCPCancelTimeoutSeconds != 1.0 {
		t.Fatalf("取消超时不对：%v", MCPCancelTimeoutSeconds)
	}
	// **三个支持版本**
	if len(MCPSupportedProtocolVersions) != 3 {
		t.Fatalf("应有 3 个：%v", MCPSupportedProtocolVersions)
	}
	// **兜底是最旧的那个**
	if MCPFallbackProtocolVersion != "2024-11-05" {
		t.Fatalf("兜底版本不对：%q", MCPFallbackProtocolVersion)
	}
	if MCPFallbackProtocolVersion != MCPSupportedProtocolVersions[2] {
		t.Fatal("兜底应是最后一项")
	}
}

// ---------- 请求 id ----------

// **只有 int 与 string**。
func TestIsValidRequestID(t *testing.T) {
	// 合法
	for _, value := range []any{1, 0, -5, int64(3), "abc", ""} {
		if !IsValidRequestID(value) {
			t.Errorf("%v 应合法", value)
		}
	}

	// **bool 不合法**
	if IsValidRequestID(true) {
		t.Fatal("bool 不该合法")
	}
	if IsValidRequestID(false) {
		t.Fatal("bool 不该合法")
	}

	// 其他类型
	for _, value := range []any{1.5, nil, []int{1}, map[string]any{}} {
		if IsValidRequestID(value) {
			t.Errorf("%v 不该合法", value)
		}
	}
}

// **非对象报错而不是返回空**。
func TestResultDict(t *testing.T) {
	// 对象
	dict, err := ResultDict(map[string]any{"a": 1})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if dict["a"] != 1 {
		t.Fatalf("内容不对：%v", dict)
	}

	// **非对象**
	for _, value := range []any{nil, "text", 42, []int{1}} {
		_, err := ResultDict(value)
		if err == nil {
			t.Errorf("%v 应报错", value)
		}
		if !strings.Contains(err.Error(), "must be an object") {
			t.Errorf("%v 消息不对：%v", value, err)
		}
	}
}

// ---------- 协议协商 ----------

// **四支**。
func TestNegotiateProtocolVersion(t *testing.T) {
	// 1. **nil 与空串 → 兜底**
	for _, reply := range []any{nil, ""} {
		got, err := NegotiateProtocolVersion(reply)
		if err != nil {
			t.Errorf("%v 不该报错：%v", reply, err)
		}
		if got != MCPFallbackProtocolVersion {
			t.Errorf("%v 应用兜底：%q", reply, got)
		}
	}

	// 2. **非字符串 → 报错**
	for _, reply := range []any{42, true, []string{}, map[string]any{}} {
		if _, err := NegotiateProtocolVersion(reply); err == nil {
			t.Errorf("%v 应报错", reply)
		}
	}

	// 3. 支持的版本
	for _, version := range MCPSupportedProtocolVersions {
		got, err := NegotiateProtocolVersion(version)
		if err != nil {
			t.Errorf("%q 不该报错：%v", version, err)
		}
		if got != version {
			t.Errorf("%q 应原样返回：%q", version, got)
		}
	}

	// 4. 不支持的版本
	for _, version := range []string{"2020-01-01", "2026-01-01", " "} {
		if _, err := NegotiateProtocolVersion(version); err == nil {
			t.Errorf("%q 应报错", version)
		}
	}
}

// 错误消息含具体版本。
func TestNegotiateProtocolVersionMessage(t *testing.T) {
	_, err := NegotiateProtocolVersion("1999-01-01")

	if !strings.Contains(err.Error(), "1999-01-01") {
		t.Fatalf("应含版本：%v", err)
	}
	if !strings.Contains(err.Error(), "Unsupported") {
		t.Fatalf("应说 Unsupported：%v", err)
	}
}

// ---------- 私有地址 ----------

// **两段判定**。
func TestIsPrivateHost(t *testing.T) {
	// 直接是私有 IP
	privateIPs := []string{
		"127.0.0.1", "10.0.0.1", "192.168.1.1", "172.16.0.1",
		"::1", "fe80::1",
	}
	for _, host := range privateIPs {
		if !IsPrivateHost(host, nil) {
			t.Errorf("%q 应是私有", host)
		}
	}

	// 公网 IP
	publicIPs := []string{"8.8.8.8", "1.1.1.1", "2001:4860:4860::8888"}
	for _, host := range publicIPs {
		if IsPrivateHost(host, nil) {
			t.Errorf("%q 不该是私有", host)
		}
	}

	// 空
	if IsPrivateHost("", nil) {
		t.Fatal("空不该是私有")
	}
	if IsPrivateHost("   ", nil) {
		t.Fatal("空白不该是私有")
	}
}

// **域名解析出多个地址时，任一私有就算私有**。
func TestIsPrivateHostMultipleAddresses(t *testing.T) {
	// 公网在前、私有在后
	parser := func(host string) ([]net.IP, error) {
		return []net.IP{
			net.ParseIP("8.8.8.8"),
			net.ParseIP("10.0.0.1"), // **第二个是私有**
		}, nil
	}

	if !IsPrivateHost("rebind.example", parser) {
		t.Fatal("任一私有就该判私有")
	}

	// 全是公网
	parser = func(host string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("8.8.8.8"), net.ParseIP("1.1.1.1")}, nil
	}
	if IsPrivateHost("public.example", parser) {
		t.Fatal("全公网不该判私有")
	}
}

// **解析失败按「不是私有」**。
func TestIsPrivateHostResolveFailure(t *testing.T) {
	parser := func(host string) ([]net.IP, error) {
		return nil, &net.DNSError{Err: "no such host"}
	}

	if IsPrivateHost("nonexistent.invalid", parser) {
		t.Fatal("解析失败不该判私有")
	}
}

// nil 解析器用默认实现。
func TestIsPrivateHostNilParser(t *testing.T) {
	// 纯 IP 不需要 DNS
	if !IsPrivateHost("127.0.0.1", nil) {
		t.Fatal("应判私有")
	}
}

// ---------- 连接门控 ----------

// **五道顺序**。
func TestAssertServerConnectable(t *testing.T) {
	readOnly := NewServerDef("ro", "cmd")
	readOnly.ReadOnly = true
	writable := NewServerDef("rw", "cmd")

	// 1. **离线 → 拒绝（所有角色）**
	for _, role := range []string{MCPRoleEngine, MCPRoleBroker} {
		err := AssertServerConnectable(readOnly, role, MCPPolicy{
			Offline: true, Network: "offline", SourceNetwork: "settings",
		})
		if err == nil {
			t.Errorf("离线时 %q 应被拒", role)
		}
		if !strings.Contains(err.Error(), "network policy") {
			t.Errorf("消息不对：%v", err)
		}
	}

	// 2. **broker → 放行（非离线）**
	if err := AssertServerConnectable(writable, MCPRoleBroker, MCPPolicy{}); err != nil {
		t.Fatalf("broker 应放行：%v", err)
	}

	// 3. **隔离凭据 + 非只读 → 拒绝**
	err := AssertServerConnectable(writable, MCPRoleEngine, MCPPolicy{
		IsolatedCredentials: true, Credentials: "isolated", SourceCredentials: "session",
	})
	if err == nil {
		t.Fatal("应被拒")
	}
	if !strings.Contains(err.Error(), "credential policy") {
		t.Fatalf("消息不对：%v", err)
	}

	// 4. 只读 → 放行
	if err := AssertServerConnectable(readOnly, MCPRoleEngine, MCPPolicy{}); err != nil {
		t.Fatalf("只读应放行：%v", err)
	}

	// 5. 非只读 → 拒绝
	err = AssertServerConnectable(writable, MCPRoleEngine, MCPPolicy{})
	if err == nil {
		t.Fatal("非只读应被拒")
	}
	// **消息要教用户怎么改配置**
	if !strings.Contains(err.Error(), "read_only") {
		t.Fatalf("应指路：%v", err)
	}
	if !strings.Contains(err.Error(), "agent reach") {
		t.Fatalf("应说明风险：%v", err)
	}
}

// **broker 的放行位置**：在离线之后、凭据之前。
func TestAssertServerConnectableBrokerPosition(t *testing.T) {
	writable := NewServerDef("rw", "cmd")

	// 隔离凭据下 broker 也放行
	if err := AssertServerConnectable(writable, MCPRoleBroker, MCPPolicy{
		IsolatedCredentials: true,
	}); err != nil {
		t.Fatalf("broker 应放行：%v", err)
	}

	// **但离线仍拒**
	if err := AssertServerConnectable(writable, MCPRoleBroker,
		MCPPolicy{Offline: true}); err == nil {
		t.Fatal("离线应拒")
	}
}

// ---------- 工具判定 ----------

// **两种名字都查**。
func TestIsToolDenied(t *testing.T) {
	server := NewServerDef("myserver", "cmd")
	server.DenyTools["delete"] = struct{}{}

	// **带前缀**
	if !IsToolDenied(server, "myserver_delete") {
		t.Fatal("带前缀应命中")
	}
	// **裸名**
	if !IsToolDenied(server, "delete") {
		t.Fatal("裸名应命中")
	}
	// 其他名字
	if IsToolDenied(server, "myserver_read") {
		t.Fatal("不该命中")
	}

	// 空拒绝列表
	empty := NewServerDef("s", "cmd")
	if IsToolDenied(empty, "anything") {
		t.Fatal("空列表不该命中")
	}
}

// **保守默认是破坏性**。
func TestIsToolDestructive(t *testing.T) {
	// destructiveHint=true → 破坏性
	if !IsToolDestructive(MCPTool{
		Annotations: map[string]any{"destructiveHint": true},
	}) {
		t.Fatal("应判破坏性")
	}

	// readOnlyHint=true → 非破坏性
	if IsToolDestructive(MCPTool{
		Annotations: map[string]any{"readOnlyHint": true},
	}) {
		t.Fatal("应判非破坏性")
	}

	// **无注解 → 破坏性**
	if !IsToolDestructive(MCPTool{}) {
		t.Fatal("无注解应判破坏性")
	}
	if !IsToolDestructive(MCPTool{Annotations: map[string]any{}}) {
		t.Fatal("空注解应判破坏性")
	}

	// **两者冲突 → destructiveHint 优先**
	if !IsToolDestructive(MCPTool{
		Annotations: map[string]any{"destructiveHint": true, "readOnlyHint": true},
	}) {
		t.Fatal("冲突时应判破坏性")
	}

	// **非 bool 值不算**
	if !IsToolDestructive(MCPTool{
		Annotations: map[string]any{"readOnlyHint": "true"},
	}) {
		t.Fatal("字符串不该当布尔")
	}
}

// ---------- 能力 ----------

// **只有非 SSE 且注册了处理器才有**。
func TestClientCapabilities(t *testing.T) {
	// 都满足
	caps := ClientCapabilities(false, true)
	if len(caps) != 2 {
		t.Fatalf("应有 2 个能力：%v", caps)
	}
	if _, exists := caps["sampling"]; !exists {
		t.Fatal("应有 sampling")
	}
	if _, exists := caps["elicitation"]; !exists {
		t.Fatal("应有 elicitation")
	}

	// **SSE → 无能力**
	if caps := ClientCapabilities(true, true); len(caps) != 0 {
		t.Fatalf("SSE 不该有能力：%v", caps)
	}

	// **无处理器 → 无能力**
	if caps := ClientCapabilities(false, false); len(caps) != 0 {
		t.Fatalf("无处理器不该有能力：%v", caps)
	}
}

// **只保留字符串键**。
func TestServerCapabilities(t *testing.T) {
	// 正常
	caps := ServerCapabilities(map[string]any{"tools": true, "prompts": true})
	if len(caps) != 2 {
		t.Fatalf("应有 2 个：%v", caps)
	}

	// 非对象 → 空
	for _, raw := range []any{nil, "text", 42, []int{1}} {
		if got := ServerCapabilities(raw); len(got) != 0 {
			t.Errorf("%v 应是空：%v", raw, got)
		}
	}
}

// ---------- 配置 ----------

// **补默认值**。
func TestBuildServerDefs(t *testing.T) {
	configs := []MCPServerConfig{
		{Name: "a", Command: "npx", Args: []string{"-y", "server"}},
		{Name: "b", Transport: MCPTransportHTTPSSE, URL: "https://x", ReadOnly: true},
	}

	servers := BuildServerDefs(configs)

	if len(servers) != 2 {
		t.Fatalf("应有 2 个：%d", len(servers))
	}
	// **transport 缺省 stdio**
	if servers[0].Transport != MCPTransportStdio {
		t.Fatalf("应缺省 stdio：%q", servers[0].Transport)
	}
	if len(servers[0].Args) != 2 {
		t.Fatalf("args 不对：%v", servers[0].Args)
	}
	// 第二个
	if servers[1].Transport != MCPTransportHTTPSSE {
		t.Fatalf("transport 不对：%q", servers[1].Transport)
	}
	if !servers[1].ReadOnly {
		t.Fatal("read_only 应保留")
	}
	// **builtin 不从配置读**
	if servers[0].Builtin {
		t.Fatal("builtin 不该来自配置")
	}
}

// **参数是副本**。
func TestBuildServerDefsCopies(t *testing.T) {
	args := []string{"a", "b"}
	env := map[string]string{"K": "V"}
	configs := []MCPServerConfig{{Name: "s", Command: "c", Args: args, Env: env}}

	servers := BuildServerDefs(configs)

	// 改原切片不该影响结果
	args[0] = "changed"
	env["K"] = "changed"
	if servers[0].Args[0] != "a" {
		t.Fatalf("args 应是副本：%v", servers[0].Args)
	}
	if servers[0].Env["K"] != "V" {
		t.Fatalf("env 应是副本：%v", servers[0].Env)
	}
}

func TestNewServerDef(t *testing.T) {
	server := NewServerDef("s", "cmd")

	if server.Transport != MCPTransportStdio {
		t.Fatalf("transport 不对：%q", server.Transport)
	}
	if server.Args == nil {
		t.Fatal("args 不该是 nil")
	}
	if server.Env == nil {
		t.Fatal("env 不该是 nil")
	}
	if server.DenyTools == nil {
		t.Fatal("deny_tools 不该是 nil")
	}
}

// ---------- 错误类型 ----------

func TestMCPError(t *testing.T) {
	err := MCPError{Code: -32601, Message: "method not found", RequestID: 1}

	if !strings.Contains(err.Error(), "-32601") {
		t.Fatalf("应含 code：%q", err.Error())
	}
	if !strings.Contains(err.Error(), "method not found") {
		t.Fatalf("应含 message：%q", err.Error())
	}

	// **无 message 时给 unknown**
	err = MCPError{Code: 500}
	if !strings.Contains(err.Error(), "unknown") {
		t.Fatalf("应给占位：%q", err.Error())
	}
}

func TestMCPProtocolError(t *testing.T) {
	var err error = MCPProtocolError("bad protocol")

	if !strings.Contains(err.Error(), "bad protocol") {
		t.Fatalf("内容不对：%q", err.Error())
	}
}

// ---------- 描述 ----------

func TestDescribeServerDef(t *testing.T) {
	// 只读
	server := NewServerDef("s", "cmd")
	server.ReadOnly = true
	desc := DescribeServerDef(server)
	if !strings.Contains(desc, "read-only") {
		t.Fatalf("应说只读：%q", desc)
	}

	// 可写 + 内置
	server = NewServerDef("s", "cmd")
	server.Builtin = true
	server.DenyTools["x"] = struct{}{}
	desc = DescribeServerDef(server)
	if !strings.Contains(desc, "write") {
		t.Fatalf("应说可写：%q", desc)
	}
	if !strings.Contains(desc, "builtin") {
		t.Fatalf("应说内置：%q", desc)
	}
	if !strings.Contains(desc, "1 denied") {
		t.Fatalf("应含拒绝数：%q", desc)
	}
}

func TestDescribeCapabilities(t *testing.T) {
	if got := DescribeCapabilities(nil); !strings.Contains(got, "none") {
		t.Fatalf("应说无：%q", got)
	}

	desc := DescribeCapabilities(map[string]any{
		"sampling": map[string]any{}, "elicitation": map[string]any{},
	})
	if !strings.Contains(desc, "2 [") {
		t.Fatalf("应含数量：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次连接的完整判定链。
func TestMCPConnectEndToEnd(t *testing.T) {
	// 1. 从配置构造
	configs := []MCPServerConfig{
		{Name: "fs", Command: "npx", Args: []string{"-y", "@mcp/fs"}, ReadOnly: true},
	}
	servers := BuildServerDefs(configs)
	if len(servers) != 1 {
		t.Fatalf("应有 1 个：%d", len(servers))
	}

	// 2. **协议协商**
	version, err := NegotiateProtocolVersion(nil)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if version != MCPFallbackProtocolVersion {
		t.Fatalf("应用兜底：%q", version)
	}

	// 3. **连接门控通过**
	if err := AssertServerConnectable(servers[0], MCPRoleEngine, MCPPolicy{}); err != nil {
		t.Fatalf("应通过：%v", err)
	}

	// 4. **能力协商**
	caps := ClientCapabilities(false, true)
	if len(caps) != 2 {
		t.Fatalf("能力不对：%v", caps)
	}

	// 5. 描述
	desc := DescribeServerDef(servers[0])
	if !strings.Contains(desc, "fs") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// 工具过滤的完整链。
func TestMCPToolFilterEndToEnd(t *testing.T) {
	server := NewServerDef("fs", "cmd")
	server.ReadOnly = true
	server.DenyTools["write"] = struct{}{}

	// 1. **写工具被配置禁用**
	if !IsToolDenied(server, "fs_write") {
		t.Fatal("应被禁用")
	}

	// 2. 读工具未被禁用
	if IsToolDenied(server, "fs_read") {
		t.Fatal("不该禁用")
	}

	// 3. **无注解的工具按破坏性处理**
	tool := MCPTool{
		Name: "fs_read", LocalName: "fs_read",
		InputSchema: map[string]any{"type": "object"},
	}
	if !IsToolDestructive(tool) {
		t.Fatal("无注解应判破坏性")
	}

	// 4. 显式只读
	tool.Annotations = map[string]any{"readOnlyHint": true}
	if IsToolDestructive(tool) {
		t.Fatal("显式只读应判非破坏性")
	}
}

// 私有地址判定在连接前的用法。
func TestMCPPrivateHostEndToEnd(t *testing.T) {
	// 一个解析到内网的域名
	parser := func(host string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("192.168.1.10")}, nil
	}

	if !IsPrivateHost("internal.example", parser) {
		t.Fatal("应判私有")
	}

	// 公网域名
	parser = func(host string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	}
	if IsPrivateHost("example.com", parser) {
		t.Fatal("不该判私有")
	}
}
