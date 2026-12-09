package isolation

import (
	"strings"
	"testing"
)

func TestIsolationPolicyConstants(t *testing.T) {
	if NetworkEnvKey != "isolation_network_policy" {
		t.Fatalf("网络键不对：%q", NetworkEnvKey)
	}
	if CredentialEnvKey != "isolation_credential_policy" {
		t.Fatalf("凭证键不对：%q", CredentialEnvKey)
	}
	if GitNetworkEnvKey != "isolation_git_network_policy" {
		t.Fatalf("git 键不对：%q", GitNetworkEnvKey)
	}

	// 八个 git 网络子命令
	if len(GitNetworkSubcommands) != 8 {
		t.Fatalf("应有 8 个：%d", len(GitNetworkSubcommands))
	}
	// 14 个联网工具
	if len(NetworkToolNames) != 14 {
		t.Fatalf("应有 14 个：%d", len(NetworkToolNames))
	}
	// 八个本地浏览器工具
	if len(BrowserLocalTools) != 8 {
		t.Fatalf("应有 8 个：%d", len(BrowserLocalTools))
	}
}

// ---------- 策略结构 ----------

// **三个默认值方向不同：默认是宽松的**。
func TestDefaultIsolationPolicy(t *testing.T) {
	policy := DefaultIsolationPolicy

	if policy.Network != NetworkPolicyDefault {
		t.Fatalf("网络应默认 default：%q", policy.Network)
	}
	if policy.Credentials != CredentialPolicyStandard {
		t.Fatalf("凭证应默认 standard：%q", policy.Credentials)
	}
	if policy.GitNetwork != GitNetworkPolicyAllow {
		t.Fatalf("git 应默认 allow：%q", policy.GitNetwork)
	}

	// 三个判定
	if policy.Offline() {
		t.Fatal("默认不该离线")
	}
	if policy.IsolatedCredentials() {
		t.Fatal("默认不该隔离凭证")
	}
	if !policy.GitOnline() {
		t.Fatal("默认应允许 git")
	}
}

func TestIsolationPolicyDict(t *testing.T) {
	dict := DefaultIsolationPolicy.Dict()

	if dict["network"] != "default" {
		t.Fatalf("network 不对：%v", dict)
	}
	if dict["source_network"] != "default" {
		t.Fatalf("source 不对：%v", dict)
	}
}

// ---------- 上下文解析 ----------

func TestPolicyFromContextNil(t *testing.T) {
	policy := PolicyFromContext(PolicyContext{})

	if policy.Network != NetworkPolicyDefault {
		t.Fatalf("应是默认：%q", policy.Network)
	}
}

func TestPolicyFromContext(t *testing.T) {
	policy := PolicyFromContext(PolicyContext{
		Raw: map[string]any{
			"network":            "offline",
			"credentials":        "standard",
			"git_network":        "deny",
			"source_network":     "project",
			"source_credentials": "session",
		},
		ShadowRoot: "/tmp/shadow",
	})

	if policy.Network != NetworkPolicyOffline {
		t.Fatalf("网络不对：%q", policy.Network)
	}
	if policy.GitNetwork != GitNetworkPolicyDeny {
		t.Fatalf("git 不对：%q", policy.GitNetwork)
	}
	if policy.SourceNetwork != "project" {
		t.Fatalf("来源不对：%q", policy.SourceNetwork)
	}
	// 未给的来源用 default
	if policy.SourceGitNetwork != "default" {
		t.Fatalf("git 来源应用默认：%q", policy.SourceGitNetwork)
	}
}

// **凭证隔离只在有影子时生效**。
func TestPolicyFromContextCredentialDowngrade(t *testing.T) {
	// 有影子 → 隔离保留
	policy := PolicyFromContext(PolicyContext{
		Raw:        map[string]any{"credentials": "isolated"},
		ShadowRoot: "/tmp/shadow",
	})
	if !policy.IsolatedCredentials() {
		t.Fatal("有影子应保留隔离")
	}

	// **没有影子 → 降级为 standard**
	policy = PolicyFromContext(PolicyContext{
		Raw: map[string]any{"credentials": "isolated"},
	})
	if policy.IsolatedCredentials() {
		t.Fatal("无影子应降级")
	}
	if policy.Credentials != CredentialPolicyStandard {
		t.Fatalf("应降级为 standard：%q", policy.Credentials)
	}
}

// **非法值静默回落**。
func TestPolicyFromContextInvalidValues(t *testing.T) {
	policy := PolicyFromContext(PolicyContext{
		Raw: map[string]any{
			"network":     "bogus",
			"credentials": "weird",
			"git_network": "maybe",
		},
	})

	if policy.Network != NetworkPolicyDefault {
		t.Fatalf("应回落：%q", policy.Network)
	}
	if policy.Credentials != CredentialPolicyStandard {
		t.Fatalf("应回落：%q", policy.Credentials)
	}
	if policy.GitNetwork != GitNetworkPolicyAllow {
		t.Fatalf("应回落：%q", policy.GitNetwork)
	}
}

// 大小写与空白归一。
func TestPolicyFromContextNormalize(t *testing.T) {
	policy := PolicyFromContext(PolicyContext{
		Raw: map[string]any{"network": "  OFFLINE  "},
	})

	if policy.Network != NetworkPolicyOffline {
		t.Fatalf("应归一：%q", policy.Network)
	}
}

// ---------- 密钥路径 ----------

func TestIsSecretPath(t *testing.T) {
	// 密钥目录
	for _, p := range []string{
		".ssh/id_rsa", "home/user/.aws/credentials", "/root/.gnupg/key",
		"config/.ssh/config",
	} {
		if !IsSecretPath(p) {
			t.Errorf("%q 应是密钥路径", p)
		}
	}

	// 密钥文件名
	for _, p := range []string{
		".env", "project/.env", ".npmrc", ".netrc",
		"credentials", "credentials.json",
	} {
		if !IsSecretPath(p) {
			t.Errorf("%q 应是密钥路径", p)
		}
	}

	// `.env.*` 与 `*.env`
	//
	// **`.env.md.bak` 也算密钥**：只要以 `.env.` 开头就得拦。
	// 备份文件里往往就有真实密钥。
	for _, p := range []string{
		".env.local", ".env.production", "prod.env", ".env.md.bak",
	} {
		if !IsSecretPath(p) {
			t.Errorf("%q 应是密钥路径", p)
		}
	}

	// 密钥前缀
	for _, p := range []string{"id_rsa", "id_rsa.pub", "id_ed25519"} {
		if !IsSecretPath(p) {
			t.Errorf("%q 应是密钥路径", p)
		}
	}

	// 密钥后缀
	for _, p := range []string{"server.pem", "private.key", "cert.p12", "store.kdbx"} {
		if !IsSecretPath(p) {
			t.Errorf("%q 应是密钥路径", p)
		}
	}

	// credentials.* 通配
	for _, p := range []string{"credentials.yaml", "credentials.backup"} {
		if !IsSecretPath(p) {
			t.Errorf("%q 应是密钥路径", p)
		}
	}
}

// **模板名不算密钥**。
func TestIsSecretPathTemplates(t *testing.T) {
	for _, p := range []string{
		".env.example", ".env.sample", ".env.template",
		".env.dist", ".env.defaults", ".env.example.local",
		"project/.env.example",
	} {
		if IsSecretPath(p) {
			t.Errorf("%q 不该是密钥路径", p)
		}
	}
}

// 普通文件不算。
func TestIsSecretPathNormal(t *testing.T) {
	for _, p := range []string{
		"main.go", "src/app.py", "README.md", "config.yaml",
		"environment.txt", "notes/config.env.bak2.md",
	} {
		if IsSecretPath(p) {
			t.Errorf("%q 不该是密钥路径", p)
		}
	}
}

// 空路径。
func TestIsSecretPathEmpty(t *testing.T) {
	for _, p := range []string{"", "   "} {
		if IsSecretPath(p) {
			t.Errorf("%q 不该是密钥路径", p)
		}
	}
}

// 反斜杠归一。
func TestIsSecretPathBackslash(t *testing.T) {
	if !IsSecretPath(`C:\Users\me\.ssh\id_rsa`) {
		t.Fatal("应处理反斜杠")
	}
	if !IsSecretPath(`project\.env`) {
		t.Fatal("应处理反斜杠")
	}
}

// **模板判断先于 `.env.` 前缀判断**。
func TestIsSecretPathTemplateOrder(t *testing.T) {
	// `.env.example` 同时满足「模板」与「.env. 前缀」
	if IsSecretPath(".env.example") {
		t.Fatal("模板应优先判定为非密钥")
	}
	// 但 `.env.example.local` 也在模板表里
	if IsSecretPath(".env.example.local") {
		t.Fatal("复合模板名也应优先")
	}
	// 不在模板表里的 `.env.xxx` 是密钥
	if !IsSecretPath(".env.staging") {
		t.Fatal(".env.staging 应是密钥")
	}
}

// ---------- 网络工具拒绝 ----------

// **浏览器工具在离线时仍允许**。
func TestNetworkToolDenialBrowserExempt(t *testing.T) {
	policy := IsolationPolicy{Network: NetworkPolicyOffline, SourceNetwork: "s"}

	for _, tool := range []string{"browser_navigate", "browser_click", "browser_read"} {
		if got := NetworkToolDenial(policy, tool, "builtin"); got != "" {
			t.Errorf("%q 不该被拒：%q", tool, got)
		}
	}
}

// 联网工具被拒。
func TestNetworkToolDenial(t *testing.T) {
	policy := IsolationPolicy{Network: NetworkPolicyOffline, SourceNetwork: "project"}

	for _, tool := range []string{"web_search", "web_fetch", "use_capability"} {
		got := NetworkToolDenial(policy, tool, "builtin")
		if got == "" {
			t.Errorf("%q 应被拒", tool)
		}
		if !strings.Contains(got, "isolation_network_denied") {
			t.Errorf("应含前缀：%q", got)
		}
		if !strings.Contains(got, "offline") {
			t.Errorf("应含策略：%q", got)
		}
		if !strings.Contains(got, "project") {
			t.Errorf("应含来源：%q", got)
		}
	}
}

// 管理工具与桌面控制也被拒。
func TestNetworkToolDenialAdminAndComputer(t *testing.T) {
	policy := IsolationPolicy{Network: NetworkPolicyOffline}

	if got := NetworkToolDenial(policy, "skill_install", "builtin"); got == "" {
		t.Fatal("管理工具应被拒")
	}
	if got := NetworkToolDenial(policy, "computer_click", "builtin"); got == "" {
		t.Fatal("桌面控制应被拒")
	}
}

// **MCP 来源一律被拒**。
func TestNetworkToolDenialMCP(t *testing.T) {
	policy := IsolationPolicy{Network: NetworkPolicyOffline}

	got := NetworkToolDenial(policy, "some_mcp_tool", "mcp")
	if got == "" {
		t.Fatal("MCP 工具应被拒")
	}
}

// 本地工具不被拒。
func TestNetworkToolDenialLocalTools(t *testing.T) {
	policy := IsolationPolicy{Network: NetworkPolicyOffline}

	for _, tool := range []string{"read_file", "write_file", "grep_files", "ls"} {
		if got := NetworkToolDenial(policy, tool, "builtin"); got != "" {
			t.Errorf("%q 不该被拒：%q", tool, got)
		}
	}
}

// 非离线时不拒。
func TestNetworkToolDenialOnline(t *testing.T) {
	policy := DefaultIsolationPolicy

	if got := NetworkToolDenial(policy, "web_fetch", "builtin"); got != "" {
		t.Fatalf("在线不该拒：%q", got)
	}
}

// ---------- 凭证工具拒绝 ----------

// **浏览器工具在凭证隔离下被拒**（与网络策略相反）。
func TestCredentialToolDenialBrowser(t *testing.T) {
	policy := IsolationPolicy{
		Credentials: CredentialPolicyIsolated, SourceCredentials: "session",
	}

	got := CredentialToolDenial(policy, "browser_navigate", "builtin", false)
	if got == "" {
		t.Fatal("应被拒")
	}
	if !strings.Contains(got, "CDP") {
		t.Fatalf("应说明原因：%q", got)
	}
	if !strings.Contains(got, "switch this session to 'standard'") {
		t.Fatalf("应给出出路：%q", got)
	}
}

func TestCredentialToolDenialComputerAndProxy(t *testing.T) {
	policy := IsolationPolicy{Credentials: CredentialPolicyIsolated}

	if got := CredentialToolDenial(policy, "computer_click", "builtin", false); got == "" {
		t.Fatal("桌面控制应被拒")
	}
	if got := CredentialToolDenial(policy, "use_capability", "builtin", false); got == "" {
		t.Fatal("代理工具应被拒")
	}
}

// **MCP 未声明只读时被拒**。
func TestCredentialToolDenialMCP(t *testing.T) {
	policy := IsolationPolicy{Credentials: CredentialPolicyIsolated}

	// 未声明只读
	if got := CredentialToolDenial(policy, "mcp_tool", "mcp", false); got == "" {
		t.Fatal("应被拒")
	}
	// **声明只读则放行**
	if got := CredentialToolDenial(policy, "mcp_tool", "mcp", true); got != "" {
		t.Fatalf("只读应放行：%q", got)
	}
}

// 非隔离时不拒。
func TestCredentialToolDenialStandard(t *testing.T) {
	policy := DefaultIsolationPolicy

	if got := CredentialToolDenial(policy, "browser_navigate", "builtin", false); got != "" {
		t.Fatalf("不该拒：%q", got)
	}
}

// ---------- 凭证写入拒绝 ----------

func TestCredentialWriteDenial(t *testing.T) {
	isolated := IsolationPolicy{
		Credentials: CredentialPolicyIsolated, SourceCredentials: "project",
	}

	// 密钥路径被拒
	got := CredentialWriteDenial(isolated, ".env")
	if got == "" {
		t.Fatal("应被拒")
	}
	if !strings.Contains(got, "masked") {
		t.Fatalf("应说明遮蔽：%q", got)
	}

	// 普通路径放行
	if got := CredentialWriteDenial(isolated, "main.go"); got != "" {
		t.Fatalf("不该拒：%q", got)
	}

	// 标准策略下不拒
	if got := CredentialWriteDenial(DefaultIsolationPolicy, ".env"); got != "" {
		t.Fatalf("标准策略不该拒：%q", got)
	}
}

// ---------- git 网络拒绝 ----------

func TestGitNetworkDenial(t *testing.T) {
	denied := IsolationPolicy{GitNetwork: GitNetworkPolicyDeny, SourceGitNetwork: "project"}

	// 八个联网子命令都被拒
	for sub := range GitNetworkSubcommands {
		got := GitNetworkDenial(denied, sub)
		if got == "" {
			t.Errorf("%q 应被拒", sub)
		}
		if !strings.Contains(got, "git_network_denied") {
			t.Errorf("应含前缀：%q", got)
		}
	}

	// **本地子命令放行**
	for _, sub := range []string{"status", "add", "commit", "log", "diff"} {
		if got := GitNetworkDenial(denied, sub); got != "" {
			t.Errorf("%q 不该被拒：%q", sub, got)
		}
	}

	// 允许时不拒
	if got := GitNetworkDenial(DefaultIsolationPolicy, "clone"); got != "" {
		t.Fatalf("允许时不该拒：%q", got)
	}
}

// 大小写归一。
func TestGitNetworkDenialCase(t *testing.T) {
	denied := IsolationPolicy{GitNetwork: GitNetworkPolicyDeny}

	if got := GitNetworkDenial(denied, "  CLONE  "); got == "" {
		t.Fatal("应归一后拒绝")
	}
}

// ---------- 主机判断 ----------

func TestIsLoopbackHost(t *testing.T) {
	for _, host := range []string{"localhost", "127.0.0.1", "::1", "app.localhost"} {
		if !IsLoopbackHost(host) {
			t.Errorf("%q 应是回环", host)
		}
	}
	for _, host := range []string{"example.com", "10.0.0.1", ""} {
		if IsLoopbackHost(host) {
			t.Errorf("%q 不该是回环", host)
		}
	}
}

// **全部解析结果都是私网才算本地**。
func TestHostIsLocal(t *testing.T) {
	// 字面回环
	if !HostIsLocal("127.0.0.1", nil) {
		t.Fatal("应本地")
	}
	if !HostIsLocal("localhost", nil) {
		t.Fatal("应本地")
	}
	// 字面私网
	if !HostIsLocal("192.168.1.1", nil) {
		t.Fatal("私网应本地")
	}
	if !HostIsLocal("10.0.0.5", nil) {
		t.Fatal("私网应本地")
	}

	// DNS 解析全部私网
	resolver := func(string) []string { return []string{"192.168.1.1", "10.0.0.1"} }
	if !HostIsLocal("internal.corp", resolver) {
		t.Fatal("全部私网应本地")
	}

	// **有一个公网就不是本地**（防 DNS 重绑定）
	mixed := func(string) []string { return []string{"127.0.0.1", "8.8.8.8"} }
	if HostIsLocal("evil.example", mixed) {
		t.Fatal("混合地址该判为非本地")
	}

	// **解析失败按外网对待**
	empty := func(string) []string { return nil }
	if HostIsLocal("unknown", empty) {
		t.Fatal("解析失败应判非本地")
	}
}

// IPv6 与方括号。
func TestHostIsLocalIPv6(t *testing.T) {
	if !HostIsLocal("[::1]", nil) {
		t.Fatal("IPv6 回环应本地")
	}
	if !HostIsLocal("::1", nil) {
		t.Fatal("应本地")
	}
	if !HostIsLocal("fe80::1", nil) {
		t.Fatal("链路本地应本地")
	}
}

// ---------- 浏览器 URL ----------

func TestBrowserURLDenial(t *testing.T) {
	offline := IsolationPolicy{Network: NetworkPolicyOffline, SourceNetwork: "s"}

	// 本地放行
	if got := BrowserURLDenial(offline, "http://localhost:3000/x", "", nil); got != "" {
		t.Fatalf("本地应放行：%q", got)
	}
	if got := BrowserURLDenial(offline, "http://127.0.0.1/x", "", nil); got != "" {
		t.Fatalf("回环应放行：%q", got)
	}

	// **非 http/https 拒绝**
	got := BrowserURLDenial(offline, "ftp://localhost/x", "", nil)
	if got == "" {
		t.Fatal("ftp 应被拒")
	}
	if !strings.Contains(got, "only allows http/https") {
		t.Fatalf("应说明：%q", got)
	}

	// 公网拒绝
	got = BrowserURLDenial(offline, "https://example.com", "", nil)
	if got == "" {
		t.Fatal("公网应被拒")
	}
	if !strings.Contains(got, "only local/private") {
		t.Fatalf("应说明：%q", got)
	}

	// 空 URL 放行
	if got := BrowserURLDenial(offline, "", "", nil); got != "" {
		t.Fatalf("空应放行：%q", got)
	}

	// 非离线放行
	if got := BrowserURLDenial(DefaultIsolationPolicy, "https://example.com", "", nil); got != "" {
		t.Fatalf("非离线应放行：%q", got)
	}
}

func TestURLHostIsLocalLiteral(t *testing.T) {
	// **不解析 DNS**
	called := false
	_ = called

	for _, host := range []string{"localhost", "127.0.0.1", "::1", "10.1.2.3", "app.localhost"} {
		if !URLHostIsLocalLiteral(host) {
			t.Errorf("%q 应是本地", host)
		}
	}
	for _, host := range []string{"example.com", "8.8.8.8", ""} {
		if URLHostIsLocalLiteral(host) {
			t.Errorf("%q 不该是本地", host)
		}
	}
}

// ---------- 子请求 ----------

func TestRequestURLDenial(t *testing.T) {
	// **不联网的 scheme 放行**
	for _, u := range []string{
		"data:text/plain,hi", "blob:http://x/y", "about:blank",
		"file:///etc/passwd", "chrome://settings", "devtools://x",
	} {
		if got := RequestURLDenial(u); got != "" {
			t.Errorf("%q 应放行：%q", u, got)
		}
	}

	// 本地网络 scheme 放行
	for _, u := range []string{
		"http://localhost/x", "https://127.0.0.1/x",
		"ws://localhost:8080/x", "wss://10.0.0.1/x",
	} {
		if got := RequestURLDenial(u); got != "" {
			t.Errorf("%q 应放行：%q", u, got)
		}
	}

	// 公网拒绝
	got := RequestURLDenial("http://example.com/x")
	if got == "" {
		t.Fatal("公网应被拒")
	}
	if !strings.Contains(got, "sub-requests") {
		t.Fatalf("应说明子请求：%q", got)
	}

	// **未知 scheme 拒绝**
	got = RequestURLDenial("ssh://localhost/x")
	if got == "" {
		t.Fatal("ssh 应被拒")
	}
	if !strings.Contains(got, "not allowed offline") {
		t.Fatalf("应说明：%q", got)
	}
}

// **解析失败不能放行**。
func TestRequestURLDenialMalformed(t *testing.T) {
	got := RequestURLDenial("http://[invalid")

	if got == "" {
		t.Fatal("解析失败应拒绝")
	}
	if !strings.Contains(got, "malformed") {
		t.Fatalf("应说明：%q", got)
	}

	// 空 URL 放行
	if got := RequestURLDenial(""); got != "" {
		t.Fatalf("空应放行：%q", got)
	}
}

// ---------- fail-closed ----------

// **区分 offline 与 undetermined**。
func TestFailClosedNetworkDenial(t *testing.T) {
	// 环境声明离线
	got := FailClosedNetworkDenial("web_fetch", "builtin", func(string) string {
		return "offline"
	})
	if got == "" {
		t.Fatal("应拒绝")
	}
	if !strings.Contains(got, "denied under offline") {
		t.Fatalf("应说明离线：%q", got)
	}
	if !strings.Contains(got, "fails closed") {
		t.Fatalf("应说明 fail closed：%q", got)
	}

	// 环境未声明 → undetermined
	got = FailClosedNetworkDenial("web_fetch", "builtin", func(string) string { return "" })
	if !strings.Contains(got, "undetermined") {
		t.Fatalf("应说明未定：%q", got)
	}

	// **浏览器工具排除**
	if got := FailClosedNetworkDenial("browser_navigate", "builtin", nil); got != "" {
		t.Fatalf("浏览器不该被拒：%q", got)
	}

	// 本地工具不拒
	if got := FailClosedNetworkDenial("read_file", "builtin", nil); got != "" {
		t.Fatalf("本地工具不该被拒：%q", got)
	}
}

func TestFailClosedCredentialDenial(t *testing.T) {
	// 四类
	for _, tool := range []string{"browser_navigate", "computer_click", "use_capability"} {
		got := FailClosedCredentialDenial(tool, "builtin", false)
		if got == "" {
			t.Errorf("%q 应被拒", tool)
		}
		if !strings.Contains(got, "fails closed") {
			t.Errorf("应说明：%q", got)
		}
	}

	// MCP 未只读
	if got := FailClosedCredentialDenial("mcp_tool", "mcp", false); got == "" {
		t.Fatal("应被拒")
	}
	// MCP 只读放行
	if got := FailClosedCredentialDenial("mcp_tool", "mcp", true); got != "" {
		t.Fatalf("只读应放行：%q", got)
	}

	// 本地工具放行
	if got := FailClosedCredentialDenial("read_file", "builtin", false); got != "" {
		t.Fatalf("本地工具不该被拒：%q", got)
	}
}

func TestFailClosedBrowserURLDenial(t *testing.T) {
	// 本地 http 放行
	if got := FailClosedBrowserURLDenial("http://localhost/x", "", nil); got != "" {
		t.Fatalf("本地应放行：%q", got)
	}

	// 公网拒绝
	got := FailClosedBrowserURLDenial("https://example.com/x", "", nil)
	if got == "" {
		t.Fatal("公网应被拒")
	}
	if !strings.Contains(got, "fails closed") {
		t.Fatalf("应说明：%q", got)
	}

	// 非 http scheme 拒绝
	if got := FailClosedBrowserURLDenial("ftp://localhost/x", "", nil); got == "" {
		t.Fatal("ftp 应被拒")
	}

	// 空 URL 放行
	if got := FailClosedBrowserURLDenial("", "", nil); got != "" {
		t.Fatalf("空应放行：%q", got)
	}
}

// **fail-closed 与正常路径的管辖范围一致**。
func TestFailClosedScopeConsistency(t *testing.T) {
	policy := IsolationPolicy{Network: NetworkPolicyOffline}

	for _, tool := range []string{
		"web_fetch", "web_search", "skill_install", "computer_click", "browser_navigate",
	} {
		normalDenial := NetworkToolDenial(policy, tool, "builtin") != ""
		closedDenial := FailClosedNetworkDenial(tool, "builtin", func(string) string {
			return "offline"
		}) != ""

		if normalDenial != closedDenial {
			t.Errorf("%q 两条路径结论不一致：normal=%v closed=%v",
				tool, normalDenial, closedDenial)
		}
	}
}

func TestEnvIsOffline(t *testing.T) {
	if !EnvIsOffline(func(string) string { return "offline" }) {
		t.Fatal("应判离线")
	}
	if !EnvIsOffline(func(string) string { return "  OFFLINE  " }) {
		t.Fatal("应归一")
	}
	if EnvIsOffline(func(string) string { return "default" }) {
		t.Fatal("不该判离线")
	}
	if EnvIsOffline(nil) {
		t.Fatal("nil 不该判离线")
	}
}

func TestDescribeIsolationPolicy(t *testing.T) {
	desc := DescribeIsolationPolicy(DefaultIsolationPolicy)

	if !strings.Contains(desc, "network=default") {
		t.Fatalf("应含网络：%q", desc)
	}
	if !strings.Contains(desc, "credentials=standard") {
		t.Fatalf("应含凭证：%q", desc)
	}
}

// ---------- 端到端 ----------

// 离线 + 隔离的完整判定链路。
func TestIsolationPolicyEndToEnd(t *testing.T) {
	// 1. 从上下文解析
	policy := PolicyFromContext(PolicyContext{
		Raw: map[string]any{
			"network":     "offline",
			"credentials": "isolated",
			"git_network": "deny",
		},
		ShadowRoot: "/tmp/shadow",
	})

	// 2. 三个策略都生效
	if !policy.Offline() || !policy.IsolatedCredentials() || policy.GitOnline() {
		t.Fatalf("策略不对：%+v", policy)
	}

	// 3. 网络：web_fetch 被拒，browser 放行（URL 层把关）
	if got := NetworkToolDenial(policy, "web_fetch", "builtin"); got == "" {
		t.Fatal("web_fetch 应被拒")
	}
	if got := NetworkToolDenial(policy, "browser_navigate", "builtin"); got != "" {
		t.Fatalf("browser 应放行：%q", got)
	}

	// 4. 凭证：browser 被拒
	if got := CredentialToolDenial(policy, "browser_navigate", "builtin", false); got == "" {
		t.Fatal("browser 应被凭证策略拒")
	}

	// 5. git：clone 被拒，status 放行
	if got := GitNetworkDenial(policy, "clone"); got == "" {
		t.Fatal("clone 应被拒")
	}
	if got := GitNetworkDenial(policy, "status"); got != "" {
		t.Fatalf("status 应放行：%q", got)
	}

	// 6. 密钥写入被拒
	if got := CredentialWriteDenial(policy, ".ssh/id_rsa"); got == "" {
		t.Fatal("密钥写入应被拒")
	}

	// 7. 模板可以读
	if got := CredentialWriteDenial(policy, ".env.example"); got != "" {
		t.Fatalf("模板不该被拒：%q", got)
	}
}

// 无影子时凭证隔离被降级，各类拒绝也随之失效。
func TestIsolationPolicyNoShadowEndToEnd(t *testing.T) {
	policy := PolicyFromContext(PolicyContext{
		Raw: map[string]any{"credentials": "isolated"},
		// 没有影子
	})

	// 降级后不隔离
	if policy.IsolatedCredentials() {
		t.Fatal("应降级")
	}
	// 于是浏览器工具不被凭证策略拒
	if got := CredentialToolDenial(policy, "browser_navigate", "builtin", false); got != "" {
		t.Fatalf("降级后不该拒：%q", got)
	}
	// 密钥写入也不拒
	if got := CredentialWriteDenial(policy, ".env"); got != "" {
		t.Fatalf("降级后不该拒：%q", got)
	}
}
