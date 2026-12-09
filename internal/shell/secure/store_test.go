package secure

import (
	"runtime"
	"strings"
	"testing"
)

// TestNormalizeOrigin 钉死 origin 归一化：协议白名单、主机小写、默认端口补齐。
func TestNormalizeOrigin(t *testing.T) {
	cases := []struct{ in, want string }{
		{"http://example.com", "http://example.com:80"},
		{"https://Example.COM/api", "https://example.com:443"},
		{"https://example.com:8443/x", "https://example.com:8443"},
		{"http://example.com:80", "http://example.com:80"},
		{"ftp://example.com", ""},
		{"file:///etc/passwd", ""},
		{"example.com", ""},
		{"", ""},
		{"   ", ""},
		{"http://[::1]:8080", "http://[::1]:8080"},
	}
	for _, tc := range cases {
		if got := normalizeOrigin(tc.in); got != tc.want {
			t.Fatalf("normalizeOrigin(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestTokenEnvelopeRoundTrip 覆盖信封编码/解码与版本、字段校验。
func TestTokenEnvelopeRoundTrip(t *testing.T) {
	envelope, err := encodeTokenEnvelope("device-token-abc", "https://api.example.com", "")
	if err != nil {
		t.Fatalf("encode 失败: %v", err)
	}
	decoded := decodeTokenEnvelope(envelope)
	if !decoded.OK || decoded.Token != "device-token-abc" || decoded.Origin != "https://api.example.com:443" {
		t.Fatalf("decode 结果不对: %+v", decoded)
	}
	if decoded.SavedAt == "" {
		t.Fatal("savedAt 应自动补齐")
	}

	// 缺 origin 必须拒绝保存（源实现 throw）。
	if _, err := encodeTokenEnvelope("t", "", ""); err == nil {
		t.Fatal("缺少 origin 时必须报错")
	}
	if _, err := encodeTokenEnvelope("", "https://api.example.com", ""); err == nil {
		t.Fatal("空 token 时必须报错")
	}

	// 旧格式（裸 token）→ legacy；版本不符 → version；JSON 但字段缺失 → malformed。
	if got := decodeTokenEnvelope("plain-legacy-token"); got.Reason != "legacy" {
		t.Fatalf("裸 token 应判定 legacy，实际 %q", got.Reason)
	}
	if got := decodeTokenEnvelope(`{"v":1,"origin":"https://a.com:443","token":"x"}`); got.Reason != "version" {
		t.Fatalf("版本不符应判定 version，实际 %q", got.Reason)
	}
	if got := decodeTokenEnvelope(`{"v":2,"origin":"","token":"x"}`); got.Reason != "malformed" {
		t.Fatalf("字段缺失应判定 malformed，实际 %q", got.Reason)
	}
	if got := decodeTokenEnvelope("   "); got.Reason != "empty" {
		t.Fatalf("空白应判定 empty，实际 %q", got.Reason)
	}
}

// TestEvaluateStoredToken 覆盖 origin 绑定策略：不匹配就清、没期望 origin 就不给 token。
func TestEvaluateStoredToken(t *testing.T) {
	envelope, _ := encodeTokenEnvelope("tok", "https://api.example.com", "")

	if verdict := evaluateStoredToken(envelope, "https://api.example.com"); verdict.Token != "tok" || verdict.Clear {
		t.Fatalf("origin 匹配应返回 token: %+v", verdict)
	}
	mismatch := evaluateStoredToken(envelope, "https://evil.example.com")
	if mismatch.Token != "" || !mismatch.Clear || mismatch.Reason != "origin-mismatch" {
		t.Fatalf("origin 不匹配必须清除: %+v", mismatch)
	}
	noExpected := evaluateStoredToken(envelope, "")
	if noExpected.Token != "" || noExpected.Clear || noExpected.Reason != "no-expected-origin" {
		t.Fatalf("没有期望 origin 时不能给出 token: %+v", noExpected)
	}
	empty := evaluateStoredToken("", "https://api.example.com")
	if empty.Clear {
		t.Fatal("空内容不应触发清除")
	}
}

// TestTokenStoreRoundTrip 覆盖 token 落盘往返：文件名不变、内容是密文、读回一致。
func TestTokenStoreRoundTrip(t *testing.T) {
	harness := newTestEnv(t)
	harness.writeConfig(t, `{"mode":"cloud","apiUrl":"https://api.example.com"}`)
	service := NewTokenService(harness.env)

	if !service.SaveToken("cloud-device-token") {
		t.Fatal("cloud 模式下保存 token 应成功")
	}
	if !harness.exists(tokenFileName) {
		t.Fatalf("凭据文件必须是 %s（位置不能变）", tokenFileName)
	}
	raw := harness.readFile(t, tokenFileName)
	if strings.Contains(string(raw), "cloud-device-token") {
		t.Fatal("落盘内容里出现了明文 token")
	}
	if runtime.GOOS != "windows" {
		info, err := statFile(harness, tokenFileName)
		if err != nil {
			t.Fatalf("stat 失败: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("凭据文件权限位必须仍是 0600，实际 %o", info.Mode().Perm())
		}
	}
	token, err := service.GetToken()
	if err != nil {
		t.Fatalf("GetToken 失败: %v", err)
	}
	if token != "cloud-device-token" {
		t.Fatalf("读回的 token 不一致: %q", token)
	}

	// 空 token 等价于清除（源实现 writeToken('') → removeStoredToken）。
	if !service.SaveToken("") {
		t.Fatal("保存空 token 应走清除并返回成功")
	}
	if harness.exists(tokenFileName) {
		t.Fatal("空 token 应删除凭据文件")
	}
}

// TestTokenStoreClearsOnOriginMismatch 覆盖「服务地址变了」时的强制清除。
func TestTokenStoreClearsOnOriginMismatch(t *testing.T) {
	harness := newTestEnv(t)
	harness.writeConfig(t, `{"mode":"cloud","apiUrl":"https://api.example.com"}`)
	store := &tokenStore{env: harness.env}
	if !store.writeToken("tok-a", "https://api.example.com") {
		t.Fatal("写入失败")
	}
	result, err := store.readTokenResult("https://other.example.com")
	if err != nil {
		t.Fatalf("读取不应报错: %v", err)
	}
	if !result.Cleared || result.Reason != "origin-mismatch" || result.Token != "" {
		t.Fatalf("origin 变化必须清除并返回空 token: %+v", result)
	}
	if harness.exists(tokenFileName) {
		t.Fatal("origin 不匹配时应删除凭据文件")
	}
}

// TestTokenStoreNeverWritesWithoutOrigin 覆盖 local 模式：没有期望 origin 就不落盘。
//
// 这是源实现的既有行为（main.cjs:2467 在 local 模式下 origin 为空 → encodeEnvelope
// throw → 返回 false），迁移不改语义，只把它记录成已知现象。
func TestTokenStoreNeverWritesWithoutOrigin(t *testing.T) {
	harness := newTestEnv(t)
	harness.writeConfig(t, `{"mode":"local"}`)
	service := NewTokenService(harness.env)
	if service.SaveToken("local-token") {
		t.Fatal("local 模式没有可信 origin，不应保存成功")
	}
	if harness.exists(tokenFileName) {
		t.Fatal("local 模式不应写出凭据文件")
	}
	if token, err := service.GetToken(); err != nil || token != "" {
		t.Fatalf("local 模式 GetToken 应为空且无错误，实际 %q / %v", token, err)
	}
}

// TestTokenStoreGateRefusal 覆盖「目录加固未通过就拒绝写 token」。
func TestTokenStoreGateRefusal(t *testing.T) {
	harness := newTestEnv(t)
	harness.writeConfig(t, `{"mode":"cloud","apiUrl":"https://api.example.com"}`)
	harness.env.gate.applyHardenResult(false, "acl-deny", false)
	service := NewTokenService(harness.env)
	if service.SaveToken("should-not-write") {
		t.Fatal("闸门关闭时必须拒绝保存 token")
	}
	if harness.exists(tokenFileName) {
		t.Fatal("闸门关闭时不应写出凭据文件")
	}
	// 清空 token 不受闸门限制（源实现同样先判断 next 非空）。
	if !service.ClearToken() {
		t.Fatal("清除 token 应始终可用")
	}
}

// TestTokenStoreEncryptionUnavailable 覆盖「系统加密不可用」的降级：不写、不读、不报错误。
func TestTokenStoreEncryptionUnavailable(t *testing.T) {
	harness := newTestEnv(t, func(env *secureEnv) {
		env.box = fakeBox{available: false}
	})
	harness.writeConfig(t, `{"mode":"cloud","apiUrl":"https://api.example.com"}`)
	service := NewTokenService(harness.env)
	if service.SaveToken("nope") {
		t.Fatal("加密不可用时不能保存 token")
	}
	if harness.exists(tokenFileName) {
		t.Fatal("加密不可用时不能落盘")
	}
	token, err := service.GetToken()
	if err != nil || token != "" {
		t.Fatalf("加密不可用时 GetToken 应返回空且无错误，实际 %q / %v", token, err)
	}
}

// TestTokenStoreDecryptFailureIsError 覆盖「密文解不开」：必须报错而不是当空 token 混过去。
func TestTokenStoreDecryptFailureIsError(t *testing.T) {
	harness := newTestEnv(t)
	harness.writeConfig(t, `{"mode":"cloud","apiUrl":"https://api.example.com"}`)
	// 加密后端本身可用（自探针能过），但磁盘上的内容是坏的。
	if err := writeFileForTest(harness, tokenFileName, []byte("garbage-not-a-ciphertext")); err != nil {
		t.Fatalf("准备损坏文件失败: %v", err)
	}
	service := NewTokenService(harness.env)
	if _, err := service.GetToken(); err == nil {
		t.Fatal("解密失败必须返回错误，不能静默返回空 token")
	}
}

// TestSameOrigin 覆盖 token-origin.cjs 的 sameOrigin（源实现导出，Go 侧保留同语义）。
func TestSameOrigin(t *testing.T) {
	if !sameOrigin("https://api.example.com/x", "https://API.example.com:443/") {
		t.Fatal("同源应判定为 true（大小写与路径不影响）")
	}
	if sameOrigin("https://api.example.com", "http://api.example.com") {
		t.Fatal("协议不同不应判定同源")
	}
	if sameOrigin("", "") {
		t.Fatal("空 origin 不应判定同源")
	}
	if sameOrigin("https://a.example.com", "https://b.example.com") {
		t.Fatal("主机不同不应判定同源")
	}
}

// TestSecretsNormalize 覆盖 secrets.bin 的归一化规则。
func TestSecretsNormalize(t *testing.T) {
	doc := parseSecrets(`{
		"version": 1,
		"active": "  OpenAI-Compatible ",
		"providers": {
			"ollama": {"baseUrl": " http://127.0.0.1:11434 ", "model": "  ", "apiKey": ""},
			"openai-compatible": {"apiKey": " sk-xxx ", "baseUrl": "https://api.example.com"},
			"empty": {"baseUrl": ""},
			"junk": "not-an-object"
		}
	}`)
	if doc.Active != "openai-compatible" {
		t.Fatalf("active 应小写去空白，实际 %q", doc.Active)
	}
	if got := doc.Providers["ollama"].BaseURL; got != "http://127.0.0.1:11434" {
		t.Fatalf("baseUrl 应 trim，实际 %q", got)
	}
	if doc.Providers["ollama"].Model != "" || doc.Providers["ollama"].APIKey != "" {
		t.Fatal("空字段不应保留")
	}
	if doc.Providers["openai-compatible"].APIKey != "sk-xxx" {
		t.Fatal("apiKey 应 trim 保留")
	}
	if _, ok := doc.Providers["empty"]; ok {
		t.Fatal("全空 provider 应被丢弃")
	}
	if _, ok := doc.Providers["junk"]; ok {
		t.Fatal("非对象 provider 应被丢弃")
	}
	// 坏 JSON 退化成空文档（源实现 catch 后 return {}）。
	if broken := parseSecrets("{not json"); len(broken.Providers) != 0 || broken.Active != "" {
		t.Fatal("坏 JSON 应退化成空配置")
	}
}

// TestModelConfigSaveAndRead 覆盖模型配置往返 + 公开面不泄露 apiKey 原文。
func TestModelConfigSaveAndRead(t *testing.T) {
	harness := newTestEnv(t)
	service := NewModelConfigService(harness.env)

	empty := service.Get()
	if !empty.OK || empty.Config == nil {
		t.Fatalf("空配置也应返回 ok: %+v", empty)
	}
	if _, ok := empty.Config.Providers["ollama"]; !ok {
		t.Fatal("公开面必须包含 ollama 占位条目")
	}

	baseURL := "https://api.example.com"
	modelName := "gpt-x"
	apiKey := "  sk-secret-value  "
	saved := service.Save(ModelConfigPatch{
		Active: strPtr("OpenAI-Compatible"),
		Providers: map[string]ModelConfigProviderPatch{
			"openai-compatible": {BaseURL: &baseURL, Model: &modelName, APIKey: &apiKey},
		},
	})
	if !saved.OK {
		t.Fatalf("保存失败: %+v", saved)
	}
	if saved.Config.Active != "openai-compatible" {
		t.Fatalf("active 应小写去空白，实际 %q", saved.Config.Active)
	}
	entry := saved.Config.Providers["openai-compatible"]
	if !entry.HasKey || entry.BaseURL != baseURL || entry.Model != modelName {
		t.Fatalf("公开条目不对: %+v", entry)
	}
	raw := string(harness.readFile(t, secretsFileName))
	if strings.Contains(raw, "sk-secret-value") {
		t.Fatal("secrets.bin 里出现了明文 apiKey")
	}

	// clearApiKey 语义：清掉之后 hasKey 变 false，但 baseUrl/model 保留。
	cleared := service.Save(ModelConfigPatch{
		Providers: map[string]ModelConfigProviderPatch{
			"openai-compatible": {ClearAPIKey: true},
		},
	})
	if !cleared.OK {
		t.Fatalf("清除 apiKey 失败: %+v", cleared)
	}
	if cleared.Config.Providers["openai-compatible"].HasKey {
		t.Fatal("clearApiKey 后 hasKey 应为 false")
	}
	if cleared.Config.Providers["openai-compatible"].BaseURL != baseURL {
		t.Fatal("clearApiKey 不应清掉 baseUrl")
	}

	// 未知 provider 必须拒绝（源实现同样报 unknown-provider）。
	unknown := service.Save(ModelConfigPatch{
		Providers: map[string]ModelConfigProviderPatch{"anthropic": {}},
	})
	if unknown.OK || unknown.Reason != "unknown-provider" {
		t.Fatalf("未知 provider 必须拒绝: %+v", unknown)
	}
}

// TestModelConfigGateRefusal 覆盖闸门关闭时的拒绝返回面。
func TestModelConfigGateRefusal(t *testing.T) {
	harness := newTestEnv(t)
	harness.env.gate.applyHardenResult(false, "not-evaluated", true)
	service := NewModelConfigService(harness.env)
	result := service.Save(ModelConfigPatch{})
	if result.OK || result.Reason != gateReason {
		t.Fatalf("闸门关闭必须拒绝保存模型密钥: %+v", result)
	}
	if harness.exists(secretsFileName) {
		t.Fatal("闸门关闭时不应写出 secrets.bin")
	}
}

// TestMaskKey 对齐 secrets.cjs maskKey（≤12 全遮，否则留首尾 4 位）。
func TestMaskKey(t *testing.T) {
	if maskKey("") != "" {
		t.Fatal("空 key 应返回空串")
	}
	if maskKey("short") != "••••••••" {
		t.Fatalf("短 key 应全遮，实际 %q", maskKey("short"))
	}
	if got := maskKey("sk-1234567890abcdef"); got != "sk-1••••••cdef" {
		t.Fatalf("长 key 掩码不对: %q", got)
	}
}
