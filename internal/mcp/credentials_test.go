package mcp

import (
	"strings"
	"sync"
	"testing"
)

func TestCredentialConstants(t *testing.T) {
	if MCPCredentialPlaceholder != "[redacted]" {
		t.Fatalf("占位符不对：%q", MCPCredentialPlaceholder)
	}
	if MCPMinSecretLen != 6 {
		t.Fatalf("最短长度不对：%d", MCPMinSecretLen)
	}
	// **10 个环境变量标记**
	if len(MCPSensitiveEnvMarkers) != 10 {
		t.Fatalf("应有 10 个：%v", MCPSensitiveEnvMarkers)
	}
	// **9 个查询键**
	if len(MCPSensitiveQueryKeys) != 9 {
		t.Fatalf("应有 9 个：%d", len(MCPSensitiveQueryKeys))
	}
	// **7 个开关**
	if len(MCPSensitiveFlags) != 7 {
		t.Fatalf("应有 7 个：%v", MCPSensitiveFlags)
	}
}

// ---------- 环境变量名 ----------

// **子串匹配而不是前缀**。
func TestIsSensitiveEnvName(t *testing.T) {
	sensitive := []string{
		"TOKEN", "GITHUB_TOKEN", "MY_API_KEY", "api_key", "APIKEY",
		"AWS_SECRET_ACCESS_KEY", "DB_PASSWORD", "db_passwd",
		"SSH_PRIVATE_KEY", "CREDENTIAL_PATH", "AUTH_HEADER",
		"github_token", // 大小写不敏感
	}
	for _, name := range sensitive {
		if !IsSensitiveEnvName(name) {
			t.Errorf("%q 应敏感", name)
		}
	}

	// 不敏感
	for _, name := range []string{"PATH", "HOME", "LANG", "", "KEYBOARD"} {
		if IsSensitiveEnvName(name) {
			t.Errorf("%q 不该敏感", name)
		}
	}
}

// ---------- 秘密收集 ----------

// **四个来源**。
func TestCollectSecrets(t *testing.T) {
	server := NewServerDef("s", "cmd")
	server.Env = map[string]string{
		"GITHUB_TOKEN": "ghp_abcdef123456",
		"PATH":         "/usr/bin", // 不敏感
		"EMPTY_TOKEN":  "",         // 空值跳过
	}
	// **用户名要够长才会被收集**（>= 6 字符）
	server.URL = "https://longuser:pass1234@example.com/path?token=querytoken&other=x"
	server.Args = []string{"--api-key=argsecret1", "--token", "argsecret2"}

	secrets := CollectSecrets(server)

	// **全部命中**
	expected := []string{
		"ghp_abcdef123456", "pass1234", "longuser",
		"querytoken", "argsecret1", "argsecret2",
	}
	for _, want := range expected {
		found := false
		for _, got := range secrets {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("应含 %q：%v", want, secrets)
		}
	}

	// **不含非敏感项**
	for _, secret := range secrets {
		if secret == "/usr/bin" || secret == "x" {
			t.Errorf("不该含 %q", secret)
		}
	}
}

// **短用户名也被过滤**。
//
// URL 里的用户名参与收集，但同样要过 `MCPMinSecretLen`。
// 这条用例说明「收集」与「保留」是两个步骤。
func TestCollectSecretsShortUsername(t *testing.T) {
	server := NewServerDef("s", "cmd")
	server.URL = "https://user1:pass1234@example.com/"

	secrets := CollectSecrets(server)

	// **口令留下，用户名被过滤**
	if len(secrets) != 1 {
		t.Fatalf("应只 1 个：%v", secrets)
	}
	if secrets[0] != "pass1234" {
		t.Fatalf("应保留口令：%v", secrets)
	}
}

// **按长度降序**。
func TestCollectSecretsSortedByLength(t *testing.T) {
	server := NewServerDef("s", "cmd")
	server.Env = map[string]string{
		"SHORT_TOKEN": "abcdef",
		"LONG_TOKEN":  "abcdef1234567890",
		"MID_TOKEN":   "abcdef1234",
	}

	secrets := CollectSecrets(server)

	if len(secrets) != 3 {
		t.Fatalf("应有 3 个：%v", secrets)
	}
	// **降序**
	if len(secrets[0]) < len(secrets[1]) || len(secrets[1]) < len(secrets[2]) {
		t.Fatalf("应按长度降序：%v", secrets)
	}
	if secrets[0] != "abcdef1234567890" {
		t.Fatalf("最长的应在前：%v", secrets)
	}
}

// **短值被过滤**。
func TestCollectSecretsMinLength(t *testing.T) {
	server := NewServerDef("s", "cmd")
	server.Env = map[string]string{
		"SHORT_TOKEN": "abc",    // 3 字符，太短
		"OK_TOKEN":    "abcdef", // 恰好 6
	}

	secrets := CollectSecrets(server)

	if len(secrets) != 1 {
		t.Fatalf("应只 1 个：%v", secrets)
	}
	if secrets[0] != "abcdef" {
		t.Fatalf("应保留恰好 6 字符的：%v", secrets)
	}
}

// **去重**。
func TestCollectSecretsDedupe(t *testing.T) {
	server := NewServerDef("s", "cmd")
	server.Env = map[string]string{
		"A_TOKEN": "samevalue123",
		"B_TOKEN": "samevalue123",
	}

	secrets := CollectSecrets(server)

	if len(secrets) != 1 {
		t.Fatalf("应去重成 1 个：%v", secrets)
	}
}

// **args 的两种形式**。
func TestCollectSecretsArgForms(t *testing.T) {
	// 等号形式
	server := NewServerDef("s", "cmd")
	server.Args = []string{"--token=equalform1"}
	if got := CollectSecrets(server); len(got) != 1 || got[0] != "equalform1" {
		t.Fatalf("等号形式不对：%v", got)
	}

	// 下一项形式
	server = NewServerDef("s", "cmd")
	server.Args = []string{"--token", "nextform12"}
	if got := CollectSecrets(server); len(got) != 1 || got[0] != "nextform12" {
		t.Fatalf("下一项形式不对：%v", got)
	}

	// **flag 在末尾没有值**
	server = NewServerDef("s", "cmd")
	server.Args = []string{"--token"}
	if got := CollectSecrets(server); len(got) != 0 {
		t.Fatalf("末尾 flag 不该取值：%v", got)
	}

	// **大小写不敏感**
	server = NewServerDef("s", "cmd")
	server.Args = []string{"--TOKEN=Upper123"}
	if got := CollectSecrets(server); len(got) != 1 {
		t.Fatalf("大写 flag 应命中：%v", got)
	}
}

// **畸形 URL 不阻断收集**。
func TestCollectSecretsMalformedURL(t *testing.T) {
	server := NewServerDef("s", "cmd")
	server.URL = "://bad url"
	server.Env = map[string]string{"GITHUB_TOKEN": "stillfound1"}

	secrets := CollectSecrets(server)

	// **env 的部分仍然收**
	if len(secrets) != 1 || secrets[0] != "stillfound1" {
		t.Fatalf("env 应仍被收集：%v", secrets)
	}
}

// 空服务器。
func TestCollectSecretsEmpty(t *testing.T) {
	if got := CollectSecrets(NewServerDef("s", "cmd")); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// ---------- 脱敏 ----------

// **逐个替换**。
func TestRedactSecrets(t *testing.T) {
	secrets := []string{"secret123", "another456"}

	got := RedactSecrets("token=secret123 other=another456", secrets)

	if strings.Contains(got, "secret123") {
		t.Fatalf("应脱敏：%q", got)
	}
	if strings.Contains(got, "another456") {
		t.Fatalf("应脱敏：%q", got)
	}
	if strings.Count(got, MCPCredentialPlaceholder) != 2 {
		t.Fatalf("应有两个占位符：%q", got)
	}

	// 空文本 / 空列表
	if got := RedactSecrets("", secrets); got != "" {
		t.Fatalf("空文本应原样：%q", got)
	}
	if got := RedactSecrets("text", nil); got != "text" {
		t.Fatalf("空列表应原样：%q", got)
	}

	// 无命中
	if got := RedactSecrets("nothing here", secrets); got != "nothing here" {
		t.Fatalf("无命中应原样：%q", got)
	}
}

// **降序保证长秘密先替换**。
//
// 这是本轮最重要的一条：顺序错了，长秘密的尾部会残留在文本里。
func TestRedactSecretsOrderMatters(t *testing.T) {
	// **降序（正确）**
	descending := []string{"abc123xyz789", "abc123"}
	got := RedactSecrets("value=abc123xyz789", descending)

	if strings.Contains(got, "xyz789") {
		t.Fatalf("降序应完全脱敏：%q", got)
	}
	if got != "value="+MCPCredentialPlaceholder {
		t.Fatalf("应只一个占位符：%q", got)
	}

	// **升序（错误示范）**
	ascending := []string{"abc123", "abc123xyz789"}
	got = RedactSecrets("value=abc123xyz789", ascending)

	// 短秘密先替换 → 长秘密的尾部残留
	if !strings.Contains(got, "xyz789") {
		t.Fatalf("升序会残留尾部（这是要避免的）：%q", got)
	}
}

// 空秘密跳过。
func TestRedactSecretsEmptyEntry(t *testing.T) {
	got := RedactSecrets("text", []string{"", "secret123"})

	if got != "text" {
		t.Fatalf("空秘密不该影响：%q", got)
	}
}

// ---------- 安全标签 ----------

// **去掉 userinfo 与 query**。
func TestSafeServerLabel(t *testing.T) {
	// 带凭据与查询串
	server := NewServerDef("api", "cmd")
	server.URL = "https://user:pw@example.com:8080/path?token=secret123"

	label := SafeServerLabel(server)

	if strings.Contains(label, "user") {
		t.Fatalf("不该含用户名：%q", label)
	}
	if strings.Contains(label, "pw") {
		t.Fatalf("不该含口令：%q", label)
	}
	if strings.Contains(label, "token") {
		t.Fatalf("不该含查询串：%q", label)
	}
	// **保留可辨识的部分**
	for _, expected := range []string{"api", "example.com", "8080", "path"} {
		if !strings.Contains(label, expected) {
			t.Errorf("应含 %q：%q", expected, label)
		}
	}
}

// 无 URL / 无名。
func TestSafeServerLabelEdge(t *testing.T) {
	// 无 URL
	server := NewServerDef("plain", "cmd")
	if got := SafeServerLabel(server); got != "plain" {
		t.Fatalf("应只有名字：%q", got)
	}

	// 无名
	server = NewServerDef("", "cmd")
	if got := SafeServerLabel(server); got != "<unnamed>" {
		t.Fatalf("应用占位：%q", got)
	}

	// **Docker 特殊主机名**：`%2F` 这类非法字符会让解析失败
	server = NewServerDef("docker", "cmd")
	server.URL = "unix://%zz/bad"
	if got := SafeServerLabel(server); got != "docker" {
		t.Logf("解析失败退回名字：%q", got)
	}
}

// ---------- 环境投影 ----------

// **声明的覆盖基线的**。
func TestProjectStdioEnv(t *testing.T) {
	server := NewServerDef("s", "cmd")
	server.Env = map[string]string{"SHARED": "from-server", "ONLY_SERVER": "s"}

	base := map[string]string{"SHARED": "from-base", "ONLY_BASE": "b"}

	env := ProjectStdioEnv(server, base)

	if env["SHARED"] != "from-server" {
		t.Fatalf("声明的应覆盖：%q", env["SHARED"])
	}
	if env["ONLY_BASE"] != "b" {
		t.Fatalf("基线的应保留：%q", env["ONLY_BASE"])
	}
	if env["ONLY_SERVER"] != "s" {
		t.Fatalf("声明的应加入：%q", env["ONLY_SERVER"])
	}

	// **不改原 map**
	if base["SHARED"] != "from-base" {
		t.Fatal("不该改基线的值")
	}
}

// 空基线。
func TestProjectStdioEnvEmptyBase(t *testing.T) {
	server := NewServerDef("s", "cmd")
	server.Env = map[string]string{"A": "1"}

	env := ProjectStdioEnv(server, nil)

	if env["A"] != "1" {
		t.Fatalf("应有声明的值：%v", env)
	}
}

// ---------- 注册表 ----------

// **返回新增条数**。
func TestRegisterMCPSecrets(t *testing.T) {
	ResetRegisteredMCPSecrets()
	defer ResetRegisteredMCPSecrets()

	// 单个字符串
	if added := RegisterMCPSecrets("secret123"); added != 1 {
		t.Fatalf("应新增 1：%d", added)
	}

	// **重复不计数**
	if added := RegisterMCPSecrets("secret123"); added != 0 {
		t.Fatalf("重复不该计数：%d", added)
	}

	// 切片
	if added := RegisterMCPSecrets([]string{"other456", "secret123", "third789"}); added != 2 {
		t.Fatalf("应新增 2：%d", added)
	}

	// **短值丢弃**
	if added := RegisterMCPSecrets([]string{"abc", "valid123"}); added != 1 {
		t.Fatalf("短值应丢弃：%d", added)
	}

	// nil 与空
	if added := RegisterMCPSecrets(nil); added != 0 {
		t.Fatalf("nil 应 0：%d", added)
	}
	if added := RegisterMCPSecrets(map[string]string{"a": "b"}); added != 0 {
		t.Fatalf("不支持的类型应 0：%d", added)
	}

	// **总数**
	if got := len(RegisteredMCPSecrets()); got != 4 {
		t.Fatalf("应有 4 个：%d", got)
	}
}

// **按长度降序**。
func TestRegisteredMCPSecretsSorted(t *testing.T) {
	ResetRegisteredMCPSecrets()
	defer ResetRegisteredMCPSecrets()

	RegisterMCPSecrets([]string{"abcdef", "abcdef12345678", "abcdef12"})

	secrets := RegisteredMCPSecrets()

	if len(secrets) != 3 {
		t.Fatalf("应有 3 个：%v", secrets)
	}
	if len(secrets[0]) < len(secrets[1]) || len(secrets[1]) < len(secrets[2]) {
		t.Fatalf("应降序：%v", secrets)
	}
}

// **并发安全**。
func TestRegisterMCPSecretsConcurrent(t *testing.T) {
	ResetRegisteredMCPSecrets()
	defer ResetRegisteredMCPSecrets()

	var waitGroup sync.WaitGroup
	for index := 0; index < 10; index++ {
		waitGroup.Add(1)
		go func(worker int) {
			defer waitGroup.Done()
			RegisterMCPSecrets([]string{"concurrent" + strings.Repeat("x", worker+1)})
		}(index)
	}
	waitGroup.Wait()

	// **10 个不同的值全部登记**
	if got := len(RegisteredMCPSecrets()); got != 10 {
		t.Fatalf("应有 10 个：%d", got)
	}
}

// `RedactRegistered` 用注册表。
func TestRedactRegistered(t *testing.T) {
	ResetRegisteredMCPSecrets()
	defer ResetRegisteredMCPSecrets()

	RegisterMCPSecrets([]string{"runtimeToken123"})

	got := RedactRegistered("using runtimeToken123 now")

	if strings.Contains(got, "runtimeToken123") {
		t.Fatalf("应脱敏：%q", got)
	}
}

// 重置。
func TestResetRegisteredMCPSecrets(t *testing.T) {
	RegisterMCPSecrets("shouldvanish1")
	ResetRegisteredMCPSecrets()

	if got := len(RegisteredMCPSecrets()); got != 0 {
		t.Fatalf("清空后应是空：%d", got)
	}
}

// ---------- 描述 ----------

// **只报条数与总字符，不报内容**。
func TestDescribeSecretCollection(t *testing.T) {
	if got := DescribeSecretCollection(nil); !strings.Contains(got, "none") {
		t.Fatalf("应说无：%q", got)
	}

	desc := DescribeSecretCollection([]string{"abcdef", "abcdef12"})

	if !strings.Contains(desc, "2 found") {
		t.Fatalf("应含条数：%q", desc)
	}
	if !strings.Contains(desc, "14 chars") {
		t.Fatalf("应含总字符：%q", desc)
	}
	// **绝不能含秘密本身**
	if strings.Contains(desc, "abcdef") {
		t.Fatalf("不该泄露秘密：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一条错误消息从收集到脱敏的完整链。
func TestCredentialProjectionEndToEnd(t *testing.T) {
	server := NewServerDef("github", "npx")
	server.Env = map[string]string{"GITHUB_TOKEN": "ghp_verylongtoken123"}
	server.URL = "https://api.github.com/mcp?access_token=urltoken456"
	server.Args = []string{"--api-key", "argsecret789"}

	// 1. 收集
	secrets := CollectSecrets(server)
	if len(secrets) < 3 {
		t.Fatalf("应至少 3 个：%v", secrets)
	}

	// 2. 模拟一条把配置原样打出来的错误消息
	message := "failed to start npx --api-key argsecret789 " +
		"env GITHUB_TOKEN=ghp_verylongtoken123 " +
		"url https://api.github.com/mcp?access_token=urltoken456"

	// 3. **脱敏**
	redacted := RedactSecrets(message, secrets)

	for _, secret := range secrets {
		if strings.Contains(redacted, secret) {
			t.Errorf("仍有残留 %q：%q", secret, redacted)
		}
	}

	// 4. **安全标签**
	label := SafeServerLabel(server)
	if strings.Contains(label, "urltoken456") {
		t.Fatalf("标签不该含令牌：%q", label)
	}

	// 5. 描述不含秘密
	desc := DescribeSecretCollection(secrets)
	for _, secret := range secrets {
		if strings.Contains(desc, secret) {
			t.Errorf("描述泄露 %q", secret)
		}
	}
}

// 运行期秘密的完整链。
func TestRuntimeSecretEndToEnd(t *testing.T) {
	ResetRegisteredMCPSecrets()
	defer ResetRegisteredMCPSecrets()

	// 1. **配置里的秘密**
	server := NewServerDef("s", "cmd")
	server.Env = map[string]string{"CLIENT_SECRET": "configsecret1"}

	// 2. **运行期拿到的令牌**（不在 ServerDef 里）
	added := RegisterMCPSecrets([]string{"oauthTokenFromServer"})
	if added != 1 {
		t.Fatalf("应新增 1：%d", added)
	}

	// 3. 合并脱敏：配置的 + 注册的
	combined := append(CollectSecrets(server), RegisteredMCPSecrets()...)

	message := "configsecret1 and oauthTokenFromServer both leaked"
	redacted := RedactSecrets(message, combined)

	if strings.Contains(redacted, "configsecret1") {
		t.Fatalf("配置秘密应脱敏：%q", redacted)
	}
	if strings.Contains(redacted, "oauthTokenFromServer") {
		t.Fatalf("运行期秘密应脱敏：%q", redacted)
	}

	// 4. 便捷封装
	if got := RedactRegistered("oauthTokenFromServer leaked"); strings.Contains(got, "oauthToken") {
		t.Fatalf("便捷封装应生效：%q", got)
	}
}
