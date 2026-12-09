package mcp

import (
	"strings"
	"testing"
)

func TestOAuthConstants(t *testing.T) {
	if OAuthRefreshSkewSeconds != 60 {
		t.Fatalf("提前量不对：%d", OAuthRefreshSkewSeconds)
	}
	if OAuthHTTPTimeoutSeconds != 15.0 {
		t.Fatalf("超时不对：%v", OAuthHTTPTimeoutSeconds)
	}
	if OAuthVerifierBytes != 48 {
		t.Fatalf("校验器字节数不对：%d", OAuthVerifierBytes)
	}
	if OAuthFileName != "mcp_oauth.json" {
		t.Fatalf("令牌文件名不对：%q", OAuthFileName)
	}
	if OAuthPendingFileName != "mcp_oauth_pending.json" {
		t.Fatalf("待授权文件名不对：%q", OAuthPendingFileName)
	}
	// **600 秒**
	if OAuthPendingTTLSeconds != 600 {
		t.Fatalf("待授权 TTL 不对：%d", OAuthPendingTTLSeconds)
	}
	if OAuthGrantAuthorizationCode != "authorization_code" {
		t.Fatalf("grant 不对：%q", OAuthGrantAuthorizationCode)
	}
	if OAuthGrantRefreshToken != "refresh_token" {
		t.Fatalf("grant 不对：%q", OAuthGrantRefreshToken)
	}
	// **三个秘密字段**
	if len(OAuthSecretFields) != 3 {
		t.Fatalf("应有 3 个：%v", OAuthSecretFields)
	}
}

// ---------- 令牌过期 ----------

// **两处与直觉相反**。
func TestOAuthTokenIsExpired(t *testing.T) {
	now := 1000000.0

	// 1. **`ExpiresAt <= 0` 永不过期**
	for _, expiresAt := range []float64{0, -1, -1000} {
		token := OAuthToken{ExpiresAt: expiresAt}
		if token.IsExpired(now) {
			t.Errorf("ExpiresAt=%v 不该过期", expiresAt)
		}
	}

	// 2. **带 60 秒提前量**
	token := OAuthToken{ExpiresAt: now + 30} // 还剩 30 秒
	if !token.IsExpired(now) {
		t.Fatal("剩 30 秒应判需要刷新")
	}

	// 还剩 90 秒 → 还不该刷新（90 - 60 = 30 > 0）
	token = OAuthToken{ExpiresAt: now + 90}
	if token.IsExpired(now) {
		t.Fatal("剩 90 秒不该判刷新")
	}

	// **恰好提前量边界**：剩 60 秒 → `now >= expires_at - 60` 成立
	token = OAuthToken{ExpiresAt: now + OAuthRefreshSkewSeconds}
	if !token.IsExpired(now) {
		t.Fatal("恰好 60 秒应判刷新")
	}

	// 已过期
	token = OAuthToken{ExpiresAt: now - 100}
	if !token.IsExpired(now) {
		t.Fatal("已过期应判刷新")
	}
}

// 自定义提前量。
func TestOAuthTokenIsExpiredWithSkew(t *testing.T) {
	now := 1000.0
	token := OAuthToken{ExpiresAt: now + 50}

	// 提前量 0 → 还没过期
	if token.IsExpiredWithSkew(now, 0) {
		t.Fatal("提前量 0 不该判刷新")
	}
	// 提前量 60 → 判刷新
	if !token.IsExpiredWithSkew(now, 60) {
		t.Fatal("提前量 60 应判刷新")
	}
}

// **与 PendingAuth 的判据不同**。
func TestOAuthExpiryDiffersFromPending(t *testing.T) {
	now := 1000.0

	// 同样剩 30 秒
	token := OAuthToken{ExpiresAt: now + 30}
	pending := OAuthPendingAuth{ExpiresAt: now + 30}

	// **token 判刷新，pending 判未过期**
	if !token.IsExpired(now) {
		t.Fatal("token 应判刷新")
	}
	if pending.IsExpired(now) {
		t.Fatal("pending 不该判过期")
	}

	// 都过期之后一致
	token = OAuthToken{ExpiresAt: now - 1}
	pending = OAuthPendingAuth{ExpiresAt: now - 1}
	if !token.IsExpired(now) || !pending.IsExpired(now) {
		t.Fatal("都该判过期")
	}
}

// PendingAuth 的边界。
func TestOAuthPendingAuthIsExpired(t *testing.T) {
	now := 1000.0

	// 恰好到点 → 过期
	if !(OAuthPendingAuth{ExpiresAt: now}).IsExpired(now) {
		t.Fatal("恰好到点应过期")
	}
	// 还差一点
	if (OAuthPendingAuth{ExpiresAt: now + 1}).IsExpired(now) {
		t.Fatal("不该过期")
	}
	// **ExpiresAt 为 0 → 立即过期**（与 token 相反）
	if !(OAuthPendingAuth{}).IsExpired(now) {
		t.Fatal("0 应判立即过期")
	}
}

// ---------- 归一 ----------

func TestOAuthTokenNormalize(t *testing.T) {
	token := OAuthToken{Server: "s"}.Normalize()

	if token.TokenType != OAuthDefaultTokenType {
		t.Fatalf("应补 Bearer：%q", token.TokenType)
	}
	if token.Extra == nil {
		t.Fatal("Extra 不该是 nil")
	}

	// 已有的不覆盖
	token = OAuthToken{TokenType: "MAC"}.Normalize()
	if token.TokenType != "MAC" {
		t.Fatalf("不该覆盖：%q", token.TokenType)
	}
}

// ---------- 认证头 ----------

// **令牌为空时不返回头**。
func TestAuthorizationHeader(t *testing.T) {
	header := AuthorizationHeader("abc123")

	if header["Authorization"] != "Bearer abc123" {
		t.Fatalf("头不对：%v", header)
	}

	// **空令牌 → 空头**
	if got := AuthorizationHeader(""); len(got) != 0 {
		t.Fatalf("空令牌不该有头：%v", got)
	}
}

// ---------- 待授权记录序列化 ----------

// **十个键**。
func TestPendingAuthDict(t *testing.T) {
	pending := OAuthPendingAuth{
		Server: "srv", CodeVerifier: "verifier1", RedirectURI: "http://localhost/cb",
		ClientID: "cid", TokenEndpoint: "https://t/token", Resource: "res",
		Scope: "read write", ClientSecret: "sec", RevocationEndpoint: "https://t/revoke",
		ExpiresAt: 12345,
	}

	dict := PendingAuthDict(pending)

	if len(dict) != 10 {
		t.Fatalf("应有 10 个键：%d", len(dict))
	}
	if dict["server"] != "srv" {
		t.Fatalf("server 不对：%v", dict["server"])
	}
	if dict["expires_at"] != 12345.0 {
		t.Fatalf("expires_at 不对：%v", dict["expires_at"])
	}
}

// **往返一致**。
func TestPendingAuthRoundTrip(t *testing.T) {
	original := OAuthPendingAuth{
		Server: "srv", CodeVerifier: "v1", RedirectURI: "http://x/cb",
		ClientID: "cid", TokenEndpoint: "https://t", Scope: "s",
		ExpiresAt: 999,
	}

	restored, ok := PendingAuthFromDict(PendingAuthDict(original))
	if !ok {
		t.Fatal("应可还原")
	}
	if restored != original {
		t.Fatalf("往返不一致：%+v vs %+v", restored, original)
	}
}

// **非映射 → 无记录**。
func TestPendingAuthFromDictNonDict(t *testing.T) {
	for _, raw := range []any{nil, "text", 42, []int{1}} {
		if _, ok := PendingAuthFromDict(raw); ok {
			t.Errorf("%v 不该可还原", raw)
		}
	}
}

// **字段缺失用零值**。
func TestPendingAuthFromDictMissingFields(t *testing.T) {
	pending, ok := PendingAuthFromDict(map[string]any{})

	if !ok {
		t.Fatal("应是有效记录")
	}
	if pending.Server != "" || pending.ExpiresAt != 0 {
		t.Fatalf("应用零值：%+v", pending)
	}
}

// **`expires_at` 转换失败 → 整条作废**。
func TestPendingAuthFromDictBadExpires(t *testing.T) {
	for _, bad := range []any{"abc", []int{1}, map[string]any{}} {
		if _, ok := PendingAuthFromDict(map[string]any{"expires_at": bad}); ok {
			t.Errorf("expires_at=%v 应作废整条", bad)
		}
	}

	// **nil 与空串当 0**
	for _, zero := range []any{nil, ""} {
		pending, ok := PendingAuthFromDict(map[string]any{"expires_at": zero})
		if !ok {
			t.Errorf("expires_at=%v 应可还原", zero)
		}
		if pending.ExpiresAt != 0 {
			t.Errorf("应是 0：%v", pending.ExpiresAt)
		}
	}
}

// 非字符串字段被字符串化。
func TestPendingAuthFromDictCoerce(t *testing.T) {
	pending, ok := PendingAuthFromDict(map[string]any{
		"server": 123, "scope": true,
	})

	if !ok {
		t.Fatal("应可还原")
	}
	if pending.Server != "123" {
		t.Fatalf("应字符串化：%q", pending.Server)
	}
	if pending.Scope != "true" {
		t.Fatalf("应字符串化：%q", pending.Scope)
	}
}

// ---------- PKCE ----------

// **32 字节熵**。
func TestNewOAuthState(t *testing.T) {
	first, err := NewOAuthState()
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	second, err := NewOAuthState()
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// **两次不同**
	if first == second {
		t.Fatal("两次应不同")
	}
	// **无填充**
	if strings.Contains(first, "=") {
		t.Fatalf("不该有填充：%q", first)
	}
	// 32 字节 base64url ≈ 43 字符
	if len(first) < 40 {
		t.Fatalf("长度不对：%d", len(first))
	}
}

// **48 字节 → 64 字符**。
func TestNewCodeVerifier(t *testing.T) {
	verifier, err := NewCodeVerifier()
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// **48 字节 base64url 无填充 = 64 字符**
	if len(verifier) != 64 {
		t.Fatalf("应是 64 字符：%d", len(verifier))
	}
	// **RFC 7636 的 43–128 范围**
	if len(verifier) < 43 || len(verifier) > 128 {
		t.Fatalf("超出 RFC 范围：%d", len(verifier))
	}
	if strings.Contains(verifier, "=") {
		t.Fatalf("不该有填充：%q", verifier)
	}
}

// **确定性**。
func TestCodeChallenge(t *testing.T) {
	// **同一校验器总得到同一挑战**
	first := CodeChallenge("myverifier123")
	second := CodeChallenge("myverifier123")
	if first != second {
		t.Fatalf("应确定性：%q vs %q", first, second)
	}

	// 不同校验器不同挑战
	if first == CodeChallenge("other") {
		t.Fatal("不同输入应不同")
	}

	// **SHA256 → base64url 无填充 = 43 字符**
	if len(first) != 43 {
		t.Fatalf("应是 43 字符：%d", len(first))
	}
	if strings.Contains(first, "=") {
		t.Fatalf("不该有填充：%q", first)
	}
}

// **已知向量**（RFC 7636 附录 B）。
func TestCodeChallengeKnownVector(t *testing.T) {
	// RFC 7636 的示例：verifier → challenge
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	expected := "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"

	if got := CodeChallenge(verifier); got != expected {
		t.Fatalf("RFC 向量不符：%q vs %q", got, expected)
	}
}

// ---------- 端点校验 ----------

// **三道**。
func TestAssertPublicHTTPS(t *testing.T) {
	neverPrivate := func(string) bool { return false }

	// 1. **非 https**
	for _, rawURL := range []string{"http://example.com", "ftp://x", "example.com"} {
		if err := AssertPublicHTTPS(rawURL, neverPrivate); err == nil {
			t.Errorf("%q 应被拒", rawURL)
		}
	}

	// 2. **无 host**
	if err := AssertPublicHTTPS("https:///path", neverPrivate); err == nil {
		t.Fatal("无 host 应被拒")
	}

	// 3. **私有地址**
	private := func(host string) bool { return host == "internal.local" }
	if err := AssertPublicHTTPS("https://internal.local/token", private); err == nil {
		t.Fatal("私有地址应被拒")
	}

	// 通过
	if err := AssertPublicHTTPS("https://auth.example.com/token", neverPrivate); err != nil {
		t.Fatalf("应通过：%v", err)
	}
}

// 错误消息。
func TestAssertPublicHTTPSMessages(t *testing.T) {
	neverPrivate := func(string) bool { return false }

	err := AssertPublicHTTPS("http://x.com", neverPrivate)
	if !strings.Contains(err.Error(), "must be https") {
		t.Fatalf("消息不对：%v", err)
	}
	if !strings.Contains(err.Error(), "http") {
		t.Fatalf("应含实际 scheme：%v", err)
	}

	// 无 scheme 时说 none
	err = AssertPublicHTTPS("x.com", neverPrivate)
	if !strings.Contains(err.Error(), "none") {
		t.Fatalf("应说 none：%v", err)
	}

	// 私有
	private := func(host string) bool { return true }
	err = AssertPublicHTTPS("https://x.com", private)
	if !strings.Contains(err.Error(), "private") {
		t.Fatalf("应说私有：%v", err)
	}
}

// nil 校验器不检查私有。
func TestAssertPublicHTTPSNilChecker(t *testing.T) {
	if err := AssertPublicHTTPS("https://x.com/token", nil); err != nil {
		t.Fatalf("应通过：%v", err)
	}
}

// ---------- Metadata URL ----------

// **保留原路径**。
func TestMetadataURL(t *testing.T) {
	// 无路径
	got, err := MetadataURL("https://auth.example.com", OAuthMetadataSuffix)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if got != "https://auth.example.com/.well-known/oauth-authorization-server" {
		t.Fatalf("不对：%q", got)
	}

	// **带路径**
	got, err = MetadataURL("https://auth.example.com/tenant1", OAuthMetadataSuffix)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if got != "https://auth.example.com/.well-known/oauth-authorization-server/tenant1" {
		t.Fatalf("应保留租户路径：%q", got)
	}

	// **尾部斜杠被去掉**
	got, _ = MetadataURL("https://auth.example.com/tenant1/", OAuthMetadataSuffix)
	if strings.HasSuffix(got, "/") {
		t.Fatalf("不该留尾斜杠：%q", got)
	}
}

// 保留端口。
func TestMetadataURLPort(t *testing.T) {
	got, err := MetadataURL("https://auth.example.com:8443/", OAuthMetadataSuffix)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !strings.Contains(got, ":8443") {
		t.Fatalf("应保留端口：%q", got)
	}
}

// 畸形输入。
func TestMetadataURLInvalid(t *testing.T) {
	if _, err := MetadataURL("://bad url", OAuthMetadataSuffix); err == nil {
		t.Fatal("应报错")
	}
}

// ---------- 待授权清理 ----------

// **两个条件**。
func TestPrunePendingEntries(t *testing.T) {
	now := 1000.0

	entries := []PendingStoreEntry{
		{State: "fresh", ExpiresAt: 2000},
		{State: "stale", ExpiresAt: 500},
		{State: "boundary", ExpiresAt: 1000}, // **恰好等于 now → 丢弃**
		{State: "zero", ExpiresAt: 0},
	}

	kept := PrunePendingEntries(entries, now)

	if len(kept) != 1 {
		t.Fatalf("应保留 1 条：%v", kept)
	}
	if kept[0].State != "fresh" {
		t.Fatalf("保留错了：%v", kept)
	}
}

// 空输入。
func TestPrunePendingEntriesEmpty(t *testing.T) {
	if got := PrunePendingEntries(nil, 100); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// ---------- 描述 ----------

// **绝不输出令牌内容**。
func TestDescribeOAuthToken(t *testing.T) {
	now := 1000.0

	// 有效 + 可刷新
	desc := DescribeOAuthToken(OAuthToken{
		Server: "srv", AccessToken: "supersecret123", RefreshToken: "refresh456",
		ExpiresAt: now + 3600,
	}, now)

	if !strings.Contains(desc, "valid") {
		t.Fatalf("应说有效：%q", desc)
	}
	if !strings.Contains(desc, "refreshable") {
		t.Fatalf("应说可刷新：%q", desc)
	}
	// **绝不泄露内容**
	if strings.Contains(desc, "supersecret123") {
		t.Fatalf("不该泄露令牌：%q", desc)
	}
	if strings.Contains(desc, "refresh456") {
		t.Fatalf("不该泄露刷新令牌：%q", desc)
	}

	// 过期
	desc = DescribeOAuthToken(OAuthToken{Server: "s", ExpiresAt: now - 100}, now)
	if !strings.Contains(desc, "expired") {
		t.Fatalf("应说过期：%q", desc)
	}

	// 无刷新令牌
	desc = DescribeOAuthToken(OAuthToken{Server: "s", ExpiresAt: now + 9999}, now)
	if !strings.Contains(desc, "no-refresh") {
		t.Fatalf("应说不可刷新：%q", desc)
	}
}

func TestDescribePendingAuth(t *testing.T) {
	now := 1000.0

	desc := DescribePendingAuth(OAuthPendingAuth{Server: "s", ExpiresAt: now + 100, Scope: "read"}, now)
	if !strings.Contains(desc, "active") {
		t.Fatalf("应说活跃：%q", desc)
	}
	if !strings.Contains(desc, "read") {
		t.Fatalf("应含 scope：%q", desc)
	}

	desc = DescribePendingAuth(OAuthPendingAuth{Server: "s", ExpiresAt: now - 1}, now)
	if !strings.Contains(desc, "expired") {
		t.Fatalf("应说过期：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次授权流程的完整链。
func TestOAuthFlowEndToEnd(t *testing.T) {
	now := 1000000.0

	// 1. **生成 state 与校验器**
	state, err := NewOAuthState()
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	verifier, err := NewCodeVerifier()
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	challenge := CodeChallenge(verifier)

	if state == "" || verifier == "" || challenge == "" {
		t.Fatal("三项都该非空")
	}

	// 2. **校验端点**
	neverPrivate := func(string) bool { return false }
	if err := AssertPublicHTTPS("https://auth.example.com/token", neverPrivate); err != nil {
		t.Fatalf("端点应通过：%v", err)
	}

	// 3. **发现元数据**
	metadata, err := MetadataURL("https://auth.example.com", OAuthMetadataSuffix)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !strings.Contains(metadata, "/.well-known/") {
		t.Fatalf("元数据地址不对：%q", metadata)
	}

	// 4. **存待授权记录**
	pending := OAuthPendingAuth{
		Server: "srv", CodeVerifier: verifier,
		RedirectURI: "http://localhost:8080/cb", ClientID: "cid",
		TokenEndpoint: "https://auth.example.com/token",
		Scope:         "read", ExpiresAt: now + OAuthPendingTTLSeconds,
	}
	if pending.IsExpired(now) {
		t.Fatal("不该过期")
	}

	// 5. **序列化往返**
	restored, ok := PendingAuthFromDict(PendingAuthDict(pending))
	if !ok || restored.CodeVerifier != verifier {
		t.Fatalf("往返失败：%+v", restored)
	}

	// 6. **拿到令牌**
	token := OAuthToken{
		Server: "srv", AccessToken: "at123456", RefreshToken: "rt123456",
		ExpiresAt: now + 3600,
	}.Normalize()

	if token.IsExpired(now) {
		t.Fatal("新令牌不该判刷新")
	}

	// 7. **认证头**
	header := AuthorizationHeader(token.AccessToken)
	if header["Authorization"] != "Bearer at123456" {
		t.Fatalf("头不对：%v", header)
	}

	// 8. **描述安全**
	desc := DescribeOAuthToken(token, now)
	if strings.Contains(desc, "at123456") {
		t.Fatalf("描述泄露：%q", desc)
	}
}

// 待授权过期的完整链。
func TestOAuthPendingExpiryEndToEnd(t *testing.T) {
	now := 1000.0

	entries := []PendingStoreEntry{
		{State: "old", ExpiresAt: now - 1},
		{State: "current", ExpiresAt: now + 300},
	}

	// 1. **清理**
	kept := PrunePendingEntries(entries, now)
	if len(kept) != 1 || kept[0].State != "current" {
		t.Fatalf("清理不对：%v", kept)
	}

	// 2. **超时之后它自己也会过期**
	later := now + 400
	pending := OAuthPendingAuth{Server: "s", ExpiresAt: now + 300}
	if !pending.IsExpired(later) {
		t.Fatal("应判过期")
	}

	// 3. **清理也会丢掉它**
	kept = PrunePendingEntries(kept, later)
	if len(kept) != 0 {
		t.Fatalf("应全清：%v", kept)
	}
}

// SSRF 防护的完整链。
func TestOAuthSSRFEndToEnd(t *testing.T) {
	// 攻击者控制的 URL
	attackerURL := "https://internal.metadata.local/latest/meta-data"

	isPrivate := func(host string) bool {
		return strings.Contains(host, "internal") || strings.Contains(host, "local")
	}

	// **被拒**
	if err := AssertPublicHTTPS(attackerURL, isPrivate); err == nil {
		t.Fatal("应被拒")
	}

	// 公网端点通过
	if err := AssertPublicHTTPS("https://auth.example.com/token", isPrivate); err != nil {
		t.Fatalf("应通过：%v", err)
	}

	// **http 也被拒**（即使不是私有地址）
	isPublic := func(string) bool { return false }
	if err := AssertPublicHTTPS("http://auth.example.com/token", isPublic); err == nil {
		t.Fatal("http 应被拒")
	}
}
