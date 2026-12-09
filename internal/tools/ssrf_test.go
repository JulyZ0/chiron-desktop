package tools

import (
	"errors"
	"net"
	"strings"
	"testing"
)

func TestSSRFConstants(t *testing.T) {
	// 两个协议
	if len(AllowedSchemes) != 2 {
		t.Fatalf("应允许 2 个协议，实际 %d", len(AllowedSchemes))
	}
	for _, scheme := range []string{"http", "https"} {
		if _, ok := AllowedSchemes[scheme]; !ok {
			t.Errorf("%q 应被允许", scheme)
		}
	}
	// 危险协议不该允许
	for _, scheme := range []string{"file", "ftp", "gopher", "dict", "ldap"} {
		if _, ok := AllowedSchemes[scheme]; ok {
			t.Errorf("%q 不该被允许", scheme)
		}
	}

	// 7 个端口
	if len(AllowedPorts) != 7 {
		t.Fatalf("应允许 7 个端口，实际 %d", len(AllowedPorts))
	}
	for _, port := range []int{80, 443, 3000, 5000, 8080, 8443, 9000} {
		if _, ok := AllowedPorts[port]; !ok {
			t.Errorf("端口 %d 应被允许", port)
		}
	}
	// 危险端口不该允许
	for _, port := range []int{22, 3306, 6379, 27017, 9200} {
		if _, ok := AllowedPorts[port]; ok {
			t.Errorf("端口 %d 不该被允许", port)
		}
	}

	// 网段数量
	if len(BlockedIPv4CIDRs) != 14 {
		t.Fatalf("应阻止 14 个 IPv4 网段，实际 %d", len(BlockedIPv4CIDRs))
	}
	// 源实现 7 个 + Teredo 1 个
	if len(BlockedIPv6CIDRs) != 8 {
		t.Fatalf("应阻止 8 个 IPv6 网段，实际 %d", len(BlockedIPv6CIDRs))
	}
}

// 所有网段都能解析。
func TestCIDRsParse(t *testing.T) {
	if len(blockedIPv4Nets) != len(BlockedIPv4CIDRs) {
		t.Fatalf("IPv4 有 %d 个解析失败",
			len(BlockedIPv4CIDRs)-len(blockedIPv4Nets))
	}
	if len(blockedIPv6Nets) != len(BlockedIPv6CIDRs) {
		t.Fatalf("IPv6 有 %d 个解析失败",
			len(BlockedIPv6CIDRs)-len(blockedIPv6Nets))
	}
}

// ---------- IP 检查 ----------

func TestIsBlockedIPPrivate(t *testing.T) {
	blocked := []string{
		"10.0.0.1",
		"10.255.255.255",
		"172.16.0.1",
		"172.31.255.255",
		"192.168.1.1",
		"192.168.0.1",
		"127.0.0.1",
		"127.1.2.3",
		"0.0.0.0",
		"169.254.169.254", // 云元数据
		"100.64.0.1",      // CGNAT
		"224.0.0.1",       // 组播
		"240.0.0.1",       // 保留
	}

	for _, raw := range blocked {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("测试数据有问题：%q", raw)
		}
		if !IsBlockedIP(ip) {
			t.Errorf("%q 应被阻止", raw)
		}
	}
}

func TestIsBlockedIPPublic(t *testing.T) {
	allowed := []string{
		"8.8.8.8",
		"1.1.1.1",
		"93.184.216.34", // example.com
		"142.250.185.78",
	}

	for _, raw := range allowed {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("测试数据有问题：%q", raw)
		}
		if IsBlockedIP(ip) {
			t.Errorf("%q 不该被阻止", raw)
		}
	}
}

func TestIsBlockedIPv6(t *testing.T) {
	blocked := []string{
		"::1",         // 环回
		"::",          // 未指定
		"fe80::1",     // 链路本地
		"fc00::1",     // 唯一本地
		"fd00::1",     // 唯一本地
		"2001:db8::1", // 文档示例
		"2001::1",     // Teredo
	}

	for _, raw := range blocked {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("测试数据有问题：%q", raw)
		}
		if !IsBlockedIP(ip) {
			t.Errorf("%q 应被阻止", raw)
		}
	}

	// 公网 IPv6
	allowed := []string{"2606:4700:4700::1111", "2001:4860:4860::8888"}
	for _, raw := range allowed {
		ip := net.ParseIP(raw)
		if IsBlockedIP(ip) {
			t.Errorf("%q 不该被阻止", raw)
		}
	}
}

// **IPv6 内嵌的 IPv4 要单独查**：`::ffff:127.0.0.1` 能绕过纯 IPv4 检查。
func TestIsBlockedIPEmbeddedV4(t *testing.T) {
	// IPv4-mapped IPv6
	raw := "::ffff:127.0.0.1"
	ip := net.ParseIP(raw)
	if ip == nil {
		t.Fatalf("测试数据有问题：%q", raw)
	}
	if !IsBlockedIP(ip) {
		t.Fatalf("%q 应被阻止（内嵌环回）", raw)
	}

	// 内嵌私有地址
	raw = "::ffff:192.168.1.1"
	ip = net.ParseIP(raw)
	if !IsBlockedIP(ip) {
		t.Fatalf("%q 应被阻止（内嵌私有）", raw)
	}
}

func TestIsBlockedIPNil(t *testing.T) {
	if !IsBlockedIP(nil) {
		t.Fatal("nil 应被阻止")
	}
}

// ---------- URL 校验 ----------

func TestValidateURLAllowed(t *testing.T) {
	allowed := []string{
		"https://example.com",
		"https://example.com/path?q=1",
		"http://example.com:8080/",
		"https://api.github.com",
		"http://localhost:3000", // 端口允许，但 localhost 解析后会被拦（这里只查 URL 形态）
		"https://example.com:8443",
	}

	for _, raw := range allowed {
		// localhost 是域名，URL 校验阶段不解析
		if reason := ValidateURL(raw); reason != "" && !strings.Contains(raw, "localhost") {
			t.Errorf("%q 应通过，实际拒绝：%q", raw, reason)
		}
	}
}

// **协议白名单**。
func TestValidateURLBlockedScheme(t *testing.T) {
	blocked := []string{
		"file:///etc/passwd",
		"ftp://example.com",
		"gopher://example.com",
		"dict://example.com:11211",
		"ldap://example.com",
	}

	for _, raw := range blocked {
		reason := ValidateURL(raw)
		if reason == "" {
			t.Errorf("%q 应被拒绝", raw)
		}
		if !strings.Contains(reason, "blocked scheme") {
			t.Errorf("%q 的原因应说明协议：%q", raw, reason)
		}
	}
}

// **端口白名单**。
func TestValidateURLBlockedPort(t *testing.T) {
	blocked := []string{
		"http://example.com:22",
		"http://example.com:3306",
		"http://example.com:6379",
		"https://example.com:27017",
	}

	for _, raw := range blocked {
		reason := ValidateURL(raw)
		if reason == "" {
			t.Errorf("%q 应被拒绝", raw)
		}
		if !strings.Contains(reason, "blocked port") {
			t.Errorf("%q 的原因应说明端口：%q", raw, reason)
		}
	}
}

// IP 字面量直接检查。
func TestValidateURLIPLiteral(t *testing.T) {
	blocked := []string{
		"http://127.0.0.1/",
		"http://192.168.1.1/",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1:8080/",
	}

	for _, raw := range blocked {
		reason := ValidateURL(raw)
		if reason == "" {
			t.Errorf("%q 应被拒绝", raw)
		}
		if !strings.Contains(reason, "blocked address") {
			t.Errorf("%q 的原因应说明地址：%q", raw, reason)
		}
	}

	// 公网 IP 应通过
	if reason := ValidateURL("http://8.8.8.8/"); reason != "" {
		t.Fatalf("公网 IP 应通过：%q", reason)
	}
}

func TestValidateURLInvalid(t *testing.T) {
	for _, raw := range []string{"", "not a url", "://missing"} {
		if reason := ValidateURL(raw); reason == "" {
			t.Errorf("%q 应被拒绝", raw)
		}
	}
}

// 环境变量里显式放行的主机直接通过。
func TestValidateURLAllowedPrivateHosts(t *testing.T) {
	t.Setenv(AllowPrivateHostsEnv, "127.0.0.1, internal.local")

	if reason := ValidateURL("http://127.0.0.1/"); reason != "" {
		t.Fatalf("放行的主机应通过：%q", reason)
	}
	if reason := ValidateURL("http://internal.local/"); reason != "" {
		t.Fatalf("放行的域名应通过：%q", reason)
	}

	// 未放行的仍被拒
	if reason := ValidateURL("http://10.0.0.1/"); reason == "" {
		t.Fatal("未放行的应被拒")
	}
}

// 默认端口按协议推断。
func TestValidateURLDefaultPort(t *testing.T) {
	// https 无端口 → 443（允许）
	if reason := ValidateURL("https://example.com/"); reason != "" {
		t.Fatalf("https 默认端口应通过：%q", reason)
	}
	// http 无端口 → 80（允许）
	if reason := ValidateURL("http://example.com/"); reason != "" {
		t.Fatalf("http 默认端口应通过：%q", reason)
	}
}

// ---------- IP 断言 ----------

func TestAssertSafeIP(t *testing.T) {
	// 安全
	for _, raw := range []string{"8.8.8.8", "1.1.1.1"} {
		if reason := AssertSafeIP(raw); reason != "" {
			t.Errorf("%q 应通过：%q", raw, reason)
		}
	}

	// 阻止
	for _, raw := range []string{"127.0.0.1", "10.0.0.1", "::1"} {
		reason := AssertSafeIP(raw)
		if reason == "" {
			t.Errorf("%q 应被阻止", raw)
		}
		if !strings.Contains(reason, "rebinding") {
			t.Errorf("原因应提 rebinding：%q", reason)
		}
	}

	// 非法
	if reason := AssertSafeIP("not an ip"); reason == "" {
		t.Fatal("非法 IP 应被拒")
	}
}

// ---------- DNS 解析校验 ----------

func TestResolveValidatedIPsLiteral(t *testing.T) {
	// IP 字面量不走 DNS
	addresses, reason := ResolveValidatedIPs("8.8.8.8", 0, nil)
	if reason != "" {
		t.Fatalf("应通过：%q", reason)
	}
	if len(addresses) != 1 || addresses[0] != "8.8.8.8" {
		t.Fatalf("应返回原地址：%v", addresses)
	}

	// 被阻止的字面量
	_, reason = ResolveValidatedIPs("127.0.0.1", 0, nil)
	if reason == "" {
		t.Fatal("环回应被拒")
	}
}

// **任何一个 IP 被阻止就整个拒绝**：只拦一部分等于没拦。
func TestResolveValidatedIPsMixed(t *testing.T) {
	resolver := func(string, int) ([]string, error) {
		return []string{"93.184.216.34", "127.0.0.1"}, nil
	}

	_, reason := ResolveValidatedIPs("evil.example.com", 0, resolver)
	if reason == "" {
		t.Fatal("含私有 IP 应整体拒绝")
	}
	if !strings.Contains(reason, "blocked address") {
		t.Fatalf("原因应说明：%q", reason)
	}
}

func TestResolveValidatedIPsAllSafe(t *testing.T) {
	resolver := func(string, int) ([]string, error) {
		return []string{"93.184.216.34", "93.184.216.35"}, nil
	}

	addresses, reason := ResolveValidatedIPs("example.com", 0, resolver)
	if reason != "" {
		t.Fatalf("应通过：%q", reason)
	}
	if len(addresses) != 2 {
		t.Fatalf("应返回 2 个：%v", addresses)
	}
}

// 重复的 IP 要去重。
func TestResolveValidatedIPsDedup(t *testing.T) {
	resolver := func(string, int) ([]string, error) {
		return []string{"93.184.216.34", "93.184.216.34"}, nil
	}

	addresses, _ := ResolveValidatedIPs("example.com", 0, resolver)
	if len(addresses) != 1 {
		t.Fatalf("应去重：%v", addresses)
	}
}

func TestResolveValidatedIPsError(t *testing.T) {
	resolver := func(string, int) ([]string, error) {
		return nil, errors.New("DNS 失败")
	}

	_, reason := ResolveValidatedIPs("nonexistent.example", 0, resolver)
	if reason == "" {
		t.Fatal("应报错")
	}
	if !strings.Contains(reason, "cannot resolve") {
		t.Fatalf("原因应说明：%q", reason)
	}
}

// 解析结果为空时也报错。
func TestResolveValidatedIPsEmpty(t *testing.T) {
	resolver := func(string, int) ([]string, error) {
		return nil, nil
	}

	_, reason := ResolveValidatedIPs("empty.example", 0, resolver)
	if reason == "" {
		t.Fatal("空结果应报错")
	}
}

// ---------- 命令路径检查 ----------

func TestCommandPathOK(t *testing.T) {
	ok := []string{
		"ls",
		"git",
		"/usr/bin/ls",
		`C:\Windows\System32\cmd.exe`,
		// 注意 "a/b" 不在此列：多段相对路径会被拒绝，
		// 因为它的解析结果取决于当前目录
	}

	for _, command := range ok {
		if !CommandPathOK(command) {
			t.Errorf("%q 应可接受", command)
		}
	}
}

func TestCommandPathBlocked(t *testing.T) {
	blocked := []string{
		"",
		`\\server\share\cmd.exe`, // UNC
		"//server/share/cmd.exe", // UNC
		"../evil",
		"a/../../b",
		"/usr/../bin/ls",
		"rel/path", // 多段相对路径
	}

	for _, command := range blocked {
		if CommandPathOK(command) {
			t.Errorf("%q 应被拒绝", command)
		}
	}
}

// ---------- 白名单解析 ----------

func TestParseCommandAllowlist(t *testing.T) {
	doc := `{"commands":["npm","go","  git  ",42,"",".","..","../evil","a/b"]}`
	commands := ParseCommandAllowlist([]byte(doc))

	// 只应保留 npm、go、git
	if len(commands) != 3 {
		t.Fatalf("应保留 3 个，实际 %v", commands)
	}
	if commands[0] != "npm" || commands[1] != "go" || commands[2] != "git" {
		t.Fatalf("内容不对：%v", commands)
	}
}

func TestParseCommandAllowlistBadJSON(t *testing.T) {
	for _, raw := range []string{"not json", "[]", `{"commands":"npm"}`} {
		if commands := ParseCommandAllowlist([]byte(raw)); len(commands) != 0 {
			t.Errorf("%q 应返回空：%v", raw, commands)
		}
	}
}

// ---------- 命令白名单判定 ----------

// **空白名单 = 全部拒绝**，不是全部放行。
func TestCommandAllowedEmptyAllowlist(t *testing.T) {
	if CommandAllowed("ls", map[string]struct{}{}) {
		t.Fatal("空白名单应拒绝")
	}
	if CommandAllowed("ls", nil) {
		t.Fatal("nil 白名单应拒绝")
	}
}

func TestCommandAllowed(t *testing.T) {
	allowed := map[string]struct{}{"ls": {}, "git": {}}

	if !CommandAllowed("ls", allowed) {
		t.Fatal("ls 在白名单里应放行")
	}
	if !CommandAllowed("git", allowed) {
		t.Fatal("git 在白名单里应放行")
	}
	if CommandAllowed("rm", allowed) {
		t.Fatal("rm 不在白名单应拒绝")
	}
}

// 带路径的命令只看基名。
func TestCommandAllowedWithPath(t *testing.T) {
	allowed := map[string]struct{}{"ls": {}}

	// 绝对路径可接受
	if !CommandAllowed("/usr/bin/ls", allowed) {
		t.Fatal("/usr/bin/ls 应放行")
	}
	// Windows 路径：基名是 ls.exe，不在白名单，应拒绝
	if CommandAllowed(`C:\Windows\ls.exe`, allowed) {
		t.Fatal("ls.exe 不在白名单，应拒绝")
	}
	// 但如果白名单里有 ls.exe 就该放行
	withExe := map[string]struct{}{"ls.exe": {}}
	if !CommandAllowed(`C:\Windows\ls.exe`, withExe) {
		t.Fatal("ls.exe 在白名单里应放行")
	}
}

// **路径逃逸要拒绝**。
func TestCommandAllowedPathEscape(t *testing.T) {
	allowed := map[string]struct{}{"ls": {}}

	if CommandAllowed("../bin/ls", allowed) {
		t.Fatal("路径逃逸应拒绝")
	}
	if CommandAllowed(`\\server\share\ls`, allowed) {
		t.Fatal("UNC 应拒绝")
	}
}

// ---------- 白名单合并 ----------

func TestAllowlistFromEnv(t *testing.T) {
	t.Setenv("PLUGIN_COMMAND_ALLOWLIST", " npm , go ,,git ,")

	allowed := AllowlistFromEnv()
	if len(allowed) != 3 {
		t.Fatalf("应有 3 个，实际 %v", allowed)
	}
	for _, name := range []string{"npm", "go", "git"} {
		if _, ok := allowed[name]; !ok {
			t.Errorf("%q 应在白名单里", name)
		}
	}

	// 未设置
	t.Setenv("PLUGIN_COMMAND_ALLOWLIST", "")
	if got := AllowlistFromEnv(); len(got) != 0 {
		t.Fatalf("空环境变量应返回空：%v", got)
	}
}

func TestMergeAllowlists(t *testing.T) {
	first := map[string]struct{}{"a": {}, "b": {}}
	second := map[string]struct{}{"b": {}, "c": {}}

	merged := MergeAllowlists(first, second)
	if len(merged) != 3 {
		t.Fatalf("应合并去重后 3 个，实际 %v", merged)
	}
	for _, name := range []string{"a", "b", "c"} {
		if _, ok := merged[name]; !ok {
			t.Errorf("%q 应存在", name)
		}
	}

	// 空输入
	if got := MergeAllowlists(); len(got) != 0 {
		t.Fatalf("空输入应返回空：%v", got)
	}
}
