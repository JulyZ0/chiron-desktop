// Package mcp 实现 MCP（Model Context Protocol）客户端的协议层。
//
// 这是从 python-engine/app/mcp/ 迁移过来的。当前只含纯逻辑：
// 协议版本协商、服务器定义、工具判定、能力协商与配置加载。
// 传输层（stdio 子进程、HTTPS+SSE）需要真实 I/O，尚未迁移。
package mcp

import (
	"fmt"
	"net"
	"strings"
)

// MCP 协议常量。对应 mcp/client.py:15-22。
const (
	// MCPProtocolVersion 是当前支持的协议版本。
	MCPProtocolVersion = "2025-06-18"
	// MCPMaxListPages 是列表分页的上限。
	//
	// **50**：一个正常的服务端不会把工具清单拆成 50 页以上。
	// 超过说明对端有问题（或者是个恶意的无限分页），继续翻
	// 只会浪费时间与内存。
	MCPMaxListPages = 50
	// MCPRequestTimeoutSeconds 是单次请求的超时。
	MCPRequestTimeoutSeconds = 30.0
	// MCPCancelTimeoutSeconds 是取消通知的超时。
	//
	// **1 秒**：取消是尽力而为的通知。等久了反而拖住调用方，
	// 而对端不收也无可奈何。
	MCPCancelTimeoutSeconds = 1.0
	// SamplingMethod 是采样请求的方法名。
	SamplingMethod = "sampling/createMessage"
	// ElicitationMethod 是征询请求的方法名。
	ElicitationMethod = "elicitation/create"
)

// MCPSupportedProtocolVersions 是支持的协议版本，**新的在前**。
var MCPSupportedProtocolVersions = []string{
	MCPProtocolVersion, "2025-03-26", "2024-11-05",
}

// MCPFallbackProtocolVersion 是与老服务端协商失败时的兜底版本。
//
// **取支持列表的最后一项**（最旧的那个）：老服务端不认识新版本
// 字段，用最旧的版本与它对话最安全。
var MCPFallbackProtocolVersion = MCPSupportedProtocolVersions[len(MCPSupportedProtocolVersions)-1]

// 传输方式。
const (
	// MCPTransportStdio 是标准输入输出传输。
	MCPTransportStdio = "stdio"
	// MCPTransportHTTPSSE 是 HTTPS + SSE 传输。
	MCPTransportHTTPSSE = "https-sse"
)

// MCPRoleBroker 是 broker 角色名。
//
// broker 是**服务端**角色：它的连接来自受控进程而不是 Agent，
// 所以凭据策略对它的约束不同。
const MCPRoleBroker = "broker"

// MCPRoleEngine 是 engine 角色名（默认）。
const MCPRoleEngine = "engine"

// ---------- 错误 ----------

// MCPProtocolError 是协议层错误。
type MCPProtocolError string

// Error 实现 error。
func (e MCPProtocolError) Error() string { return string(e) }

// MCPError 是服务端返回的错误响应。
type MCPError struct {
	Code      any
	Data      any
	RequestID any
	Message   string
}

// Error 实现 error。
func (e MCPError) Error() string {
	message := e.Message
	if message == "" {
		message = "unknown"
	}
	return fmt.Sprintf("MCP error %v: %s", e.Code, message)
}

// MCPRequestCancelledError 表示请求被取消。
type MCPRequestCancelledError struct{}

// Error 实现 error。
func (e MCPRequestCancelledError) Error() string { return "MCP request cancelled" }

// MCPElicitationUnavailableError 表示征询通道不可用。
type MCPElicitationUnavailableError struct{}

// Error 实现 error。
func (e MCPElicitationUnavailableError) Error() string {
	return "MCP elicitation is unavailable"
}

// ---------- 请求 id ----------

// IsValidRequestID 判断一个值能否当请求 id。
//
// 对应 `_valid_request_id`。**只有 int 与 string 合法**。
//
// 源实现用 `type(value) in (int, str)` 而**不是** `isinstance`：
// Python 里 `isinstance(True, int)` 为真，用 isinstance 会让
// `true` 变成一个合法的请求 id，而对端可能用 `True` 与 `1`
// 当同一个键——于是两个不同的请求撞在一起。
//
// Go 里 bool 与 int 没有子类型关系，但外部输入是 `any`，
// 所以同样要显式拒绝。
func IsValidRequestID(value any) bool {
	switch value.(type) {
	case int, int64, string:
		return true
	default:
		return false
	}
}

// ResultDict 校验一个响应结果必须是对象。
//
// 对应 `_result_dict`。**非对象直接报协议错**而不是返回空映射：
// 返回空映射会让调用方以为「服务端返回了个空结果」，而实际上
// 是对端违反了协议。
func ResultDict(value any) (map[string]any, error) {
	if dict, ok := value.(map[string]any); ok {
		return dict, nil
	}
	return nil, MCPProtocolError("MCP response result must be an object")
}

// ---------- 协议协商 ----------

// NegotiateProtocolVersion 从服务端回复里确定协议版本。
//
// 对应 `negotiate_protocol_version`。**四支，第一支最容易被漏**：
//
//  1. **回复为 nil 或空串 → 用兜底版本**
//  2. 非字符串 → 协议错
//  3. 在支持列表里 → 用它
//  4. 其他 → 协议错
//
// 第 1 支的意义：**老服务端可能根本不返回版本字段**。把它当成
// 错误会让所有老版本服务端连不上，而用最旧的版本与它对话
// 通常能工作。
func NegotiateProtocolVersion(reply any) (string, error) {
	if reply == nil {
		return MCPFallbackProtocolVersion, nil
	}
	text, isString := reply.(string)
	if !isString {
		return "", MCPProtocolError(fmt.Sprintf(
			"Unsupported MCP protocol version: %v", reply))
	}
	if text == "" {
		return MCPFallbackProtocolVersion, nil
	}
	for _, supported := range MCPSupportedProtocolVersions {
		if text == supported {
			return text, nil
		}
	}
	return "", MCPProtocolError(fmt.Sprintf(
		"Unsupported MCP protocol version: %q", text))
}

// ---------- 私有地址判定 ----------

// MCPIPParser 把字符串解析成 IP（注入以便测试）。
type MCPIPParser func(host string) ([]net.IP, error)

// IsPrivateHost 判断一个主机名是否指向私有地址。
//
// 对应 `_is_private_ip`。**两段判定**：
//
//  1. 直接当 IP 解析 → 判 private / loopback / link-local
//  2. **当成域名解析出所有地址**，任一命中就算私有
//
// 第 2 段的「任一」是关键：一个域名可能同时解析到公网与内网
// 地址（DNS rebinding 的前置条件）。只检查第一个结果的话，
// 攻击者把内网地址放在第二位就能绕过。
//
// 解析失败按「不是私有」处理——**那是保守还是激进取决于
// 调用方**，所以这个函数只回答事实，让调用方决定解析失败
// 时该放行还是拒绝。
func IsPrivateHost(host string, parser MCPIPParser) bool {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" {
		return false
	}

	if parser == nil {
		parser = defaultMCPIPParser
	}
	addresses, err := parser(trimmed)
	if err != nil {
		return false
	}
	for _, address := range addresses {
		if isPrivateAddress(address) {
			return true
		}
	}
	return false
}

// defaultMCPIPParser 解析主机名到 IP 列表。
func defaultMCPIPParser(host string) ([]net.IP, error) {
	// **先试纯 IP**
	if address := net.ParseIP(host); address != nil {
		return []net.IP{address}, nil
	}
	// 再去掉可能的方括号（IPv6 端口写法）
	stripped := strings.Trim(host, "[]")
	if address := net.ParseIP(stripped); address != nil {
		return []net.IP{address}, nil
	}
	return net.LookupIP(host)
}

// isPrivateAddress 判断一个地址是否属于受限范围。
func isPrivateAddress(address net.IP) bool {
	if address == nil {
		return false
	}
	return address.IsPrivate() || address.IsLoopback() || address.IsLinkLocalUnicast() ||
		address.IsLinkLocalMulticast() || address.IsUnspecified()
}

// ---------- 服务器定义 ----------

// ServerDef 是一个 MCP 服务器的定义。
//
// 对应 `ServerDef`。**九个字段**，其中 `ReadOnly` 是连接
// 门控的核心：非只读的服务器不能被 Agent 直接连（见
// `AssertServerConnectable`）。
type ServerDef struct {
	Name      string
	Command   string
	Args      []string
	Env       map[string]string
	Transport string
	URL       string
	ReadOnly  bool
	DenyTools map[string]struct{}
	Builtin   bool
}

// NewServerDef 构造一个服务器定义，补上默认值。
//
// **`Transport` 缺省 `stdio`**：命令式服务器是最常见的形式，
// 而把缺省设成 `https-sse` 会让「只给了 command 没给 transport」
// 的配置去连一个空 URL。
func NewServerDef(name, command string) ServerDef {
	return ServerDef{
		Name:      name,
		Command:   command,
		Args:      []string{},
		Env:       map[string]string{},
		Transport: MCPTransportStdio,
		DenyTools: map[string]struct{}{},
	}
}

// MCPPolicy 是连接门控需要的策略快照。
type MCPPolicy struct {
	// Offline 表示会话处于离线模式。
	Offline bool
	// Network 是网络策略名（用于消息）。
	Network string
	// SourceNetwork 是网络策略的来源（用于消息）。
	SourceNetwork string
	// IsolatedCredentials 表示会话处于隔离凭据模式。
	IsolatedCredentials bool
	// Credentials 是凭据策略名（用于消息）。
	Credentials string
	// SourceCredentials 是凭据策略的来源（用于消息）。
	SourceCredentials string
}

// AssertServerConnectable 检查能否连接一个 MCP 服务器。
//
// 对应 `assert_server_connectable`。**五道，顺序即优先级**：
//
//  1. **离线 → 拒绝**（无论角色）
//  2. **`broker` 角色 → 放行**
//  3. 隔离凭据 + 非只读 → 拒绝
//  4. 只读 → 放行
//  5. 其他 → 拒绝
//
// 第 1 道在最前且不区分角色：离线模式下任何连接都无意义。
//
// 第 2 道的位置很关键：**broker 在离线检查之后、凭据检查之前
// 放行**。它是受控的服务端进程，不需要「只读」声明；但它在
// 离线模式下同样不能连。
//
// 第 3 道的语义：隔离凭据模式下，只有**声明了只读**的服务器
// 才能连。因为写操作可能把凭据带到 Agent 可及的地方。
//
// 第 5 道的消息最长也最具体——它要教会用户怎么改配置。
func AssertServerConnectable(server ServerDef, role string,
	policy MCPPolicy) error {

	if policy.Offline {
		return fmt.Errorf(
			"MCP server '%s' is blocked because the session network policy is %s "+
				"(source=%s)", server.Name, policy.Network, policy.SourceNetwork)
	}

	if role == MCPRoleBroker {
		return nil
	}

	if policy.IsolatedCredentials && !server.ReadOnly {
		return fmt.Errorf(
			"MCP server '%s' is not declared read-only — blocked because the session "+
				"credential policy is %s (source=%s)",
			server.Name, policy.Credentials, policy.SourceCredentials)
	}

	if server.ReadOnly {
		return nil
	}

	return fmt.Errorf(
		"MCP server '%s' is not declared read-only — refusing to connect from the "+
			"engine. Credentials for write/external tools must not live in agent reach; "+
			"declare \"read_only\": true in the plugin config if this server only reads.",
		server.Name)
}

// ---------- 资源与工具 ----------

// MCPResource 是一个资源。
type MCPResource struct {
	ServerName  string
	URI         string
	Name        string
	Description string
	MIMEType    string
}

// MCPResourceTemplate 是一个资源模板。
type MCPResourceTemplate struct {
	ServerName  string
	URITemplate string
	Name        string
	Description string
	MIMEType    string
}

// MCPPrompt 是一个提示模板。
type MCPPrompt struct {
	Name        string
	ServerName  string
	LocalName   string
	Description string
	Arguments   []map[string]any
}

// MCPTool 是一个工具。
type MCPTool struct {
	Name        string
	Description string
	InputSchema map[string]any
	ServerName  string
	LocalName   string
	Annotations map[string]any
}

// IsToolDenied 判断一个工具是否被服务器配置禁止。
//
// 对应 `is_tool_denied`。**两种名字都查**：
//
//	带前缀的 `{server.name}_{tool}`（服务端形式）
//	裸名 `{tool}`（配置里常用的形式）
//
// 只查一种的话，用户在配置里写裸名而运行时装上前缀，禁用
// 就静默失效了。
func IsToolDenied(server ServerDef, localName string) bool {
	if len(server.DenyTools) == 0 {
		return false
	}
	if _, denied := server.DenyTools[localName]; denied {
		return true
	}
	prefix := server.Name + "_"
	if strings.HasPrefix(localName, prefix) {
		bare := localName[len(prefix):]
		if _, denied := server.DenyTools[bare]; denied {
			return true
		}
	}
	return false
}

// IsToolDestructive 判断一个工具是否具有破坏性。
//
// 对应 `is_tool_destructive`。**三支，最后那支是保守默认**：
//
//	`destructiveHint` 为 true  → 破坏性
//	`readOnlyHint` 为 true     → 非破坏性
//	**都没有                    → 破坏性**
//
// 默认「破坏性」而不是「安全」：一个没写注解的工具可能是
// 删除操作。把它当只读会让它在只读模式下被放行，而**只读
// 模式的存在理由就是防止这件事**。
//
// 注意两个 hint 的判定顺序：`destructiveHint` 优先。两者
// 冲突时（都写了 true）以「危险」为准。
func IsToolDestructive(tool MCPTool) bool {
	if token, ok := tool.Annotations["destructiveHint"]; ok {
		if asBool, isBool := token.(bool); isBool && asBool {
			return true
		}
	}
	if token, ok := tool.Annotations["readOnlyHint"]; ok {
		if asBool, isBool := token.(bool); isBool && asBool {
			return false
		}
	}
	return true
}

// ---------- 能力 ----------

// ClientCapabilities 返回本客户端声明给服务端的能力。
//
// 对应 `client_capabilities`。**只有非 SSE 且注册了请求处理器
// 才有采样与征询能力**：
//
//	SSE 连接是单向的流——服务端无法反向发请求过来
//	没有 request_handler 就没人处理，声明了也是假的
//
// 声明一个做不到的能力比不声明更糟：服务端会发请求过来然后
// 等到超时。
func ClientCapabilities(isSSE bool, hasRequestHandler bool) map[string]any {
	capabilities := map[string]any{}
	if isSSE || !hasRequestHandler {
		return capabilities
	}
	capabilities["sampling"] = map[string]any{}
	capabilities["elicitation"] = map[string]any{"form": map[string]any{}}
	return capabilities
}

// ServerCapabilities 归一服务端声明的能力。
//
// 对应 `_server_capabilities`。**非对象 → 空；只保留字符串键**。
//
// 保留非字符串键会让下游的类型断言到处出错——JSON 的键必然
// 是字符串，出现其他类型说明对端有问题，丢掉比带着走安全。
func ServerCapabilities(raw any) map[string]any {
	dict, ok := raw.(map[string]any)
	if !ok {
		return map[string]any{}
	}
	out := make(map[string]any, len(dict))
	for key, value := range dict {
		if !isStringKey(key) {
			continue
		}
		out[key] = value
	}
	return out
}

// isStringKey 判断一个键是否是字符串。
//
// Go 的 `map[string]any` 的键天然是字符串，所以这个判断在
// Go 里恒真。它存在是为了在从 `map[string]any` 之外的来源
// （比如 JSON 解码成 `map[any]any` 之后）构造时保持与源实现
// 一致的语义。
func isStringKey(_ string) bool { return true }

// ---------- 配置加载 ----------

// MCPServerConfig 是配置文件里的一条服务器条目。
type MCPServerConfig struct {
	Name      string
	Command   string
	Args      []string
	Env       map[string]string
	Transport string
	URL       string
	ReadOnly  bool
}

// BuildServerDefs 把配置条目转成服务器定义。
//
// 对应 `load_mcp_config` 的循环体。**两处默认值**：
// `transport` 缺省 `stdio`，其余字段缺省零值。
//
// `builtin` 与 `deny_tools` **不从配置里读**：前者是代码里的
// 标记，后者来自插件配置的另一个分支。从用户配置读 `builtin`
// 会让用户能把一个自建服务器标成内置而绕过某些检查。
func BuildServerDefs(configs []MCPServerConfig) []ServerDef {
	out := make([]ServerDef, 0, len(configs))
	for _, config := range configs {
		transport := config.Transport
		if transport == "" {
			transport = MCPTransportStdio
		}
		args := make([]string, len(config.Args))
		copy(args, config.Args)
		env := make(map[string]string, len(config.Env))
		for key, value := range config.Env {
			env[key] = value
		}
		out = append(out, ServerDef{
			Name:      config.Name,
			Command:   config.Command,
			Args:      args,
			Env:       env,
			Transport: transport,
			URL:       config.URL,
			ReadOnly:  config.ReadOnly,
		})
	}
	return out
}

// ---------- 描述 ----------

// DescribeServerDef 返回一个服务器定义的一行描述。
func DescribeServerDef(server ServerDef) string {
	readOnly := "write"
	if server.ReadOnly {
		readOnly = "read-only"
	}
	builtin := ""
	if server.Builtin {
		builtin = ", builtin"
	}
	return fmt.Sprintf("mcp server %q: transport=%s %s, %d denied tool(s)%s",
		server.Name, server.Transport, readOnly, len(server.DenyTools), builtin)
}

// DescribeCapabilities 返回能力声明的一行描述。
func DescribeCapabilities(capabilities map[string]any) string {
	if len(capabilities) == 0 {
		return "mcp capabilities: none"
	}
	names := make([]string, 0, len(capabilities))
	for name := range capabilities {
		names = append(names, name)
	}
	return fmt.Sprintf("mcp capabilities: %d [%s]",
		len(names), strings.Join(names, ", "))
}
