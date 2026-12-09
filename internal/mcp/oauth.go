package mcp

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"
)

// OAuth 的常量。对应 mcp/oauth.py:17-26 与 mcp/oauth_flow.py:16-18。
const (
	// OAuthRefreshSkewSeconds 是刷新令牌的提前量。
	//
	// **60 秒**：刷新要在过期**之前**做。等到真的过期了，
	// 用它的那个请求已经失败了，而失败之后再去刷新意味着
	// 用户的这次操作白做。
	OAuthRefreshSkewSeconds = 60
	// OAuthHTTPTimeoutSeconds 是 OAuth 请求的超时。
	OAuthHTTPTimeoutSeconds = 15.0
	// OAuthVerifierBytes 是 PKCE 校验器的随机字节数。
	OAuthVerifierBytes = 48
	// OAuthFileName 是令牌存储的文件名。
	OAuthFileName = "mcp_oauth.json"
	// OAuthPendingFileName 是待授权存储的文件名。
	OAuthPendingFileName = "mcp_oauth_pending.json"
	// OAuthPendingTTLSeconds 是待授权记录的存活时长。
	//
	// **600 秒**：用户点「授权」之后要去浏览器里登录、确认，
	// 十分钟足够。超时之后那条记录就失效了——留着它会让人
	// 拿着一个过期的 state 回来，然后拿到一个莫名其妙的错误。
	OAuthPendingTTLSeconds = 600
	// OAuthGrantAuthorizationCode 是授权码模式的 grant 类型。
	OAuthGrantAuthorizationCode = "authorization_code"
	// OAuthGrantRefreshToken 是刷新模式的 grant 类型。
	OAuthGrantRefreshToken = "refresh_token"
	// OAuthDefaultTokenType 是默认的令牌类型。
	OAuthDefaultTokenType = "Bearer"
)

// OAuthError 是 OAuth 流程的错误。
type OAuthError string

// Error 实现 error。
func (e OAuthError) Error() string { return string(e) }

// ---------- 令牌 ----------

// OAuthToken 是一条 OAuth 令牌记录。
type OAuthToken struct {
	Server             string
	AccessToken        string
	RefreshToken       string
	TokenType          string
	ExpiresAt          float64
	Scope              string
	ClientID           string
	ClientSecret       string
	TokenEndpoint      string
	RevocationEndpoint string
	Extra              map[string]any
}

// OAuthSecretFields 是需要加密存储的字段。
var OAuthSecretFields = []string{"access_token", "refresh_token", "client_secret"}

// IsExpired 判断令牌是否该刷新了。
//
// 对应 `OAuthToken.expired`。**两处与直觉相反**：
//
//  1. **`ExpiresAt <= 0` 返回 false**——那是「永不过期」而不是
//     「立刻过期」。有些服务端不发 `expires_in`，把 0 当过期会
//     导致**每次请求都去刷新**。
//  2. **带 60 秒提前量**——判据是 `now >= expires_at - 60`。
//     刷新要在过期之前做。
//
// 与 `PendingAuth.Expired` 的判据不同（那边没有提前量）：
// 待授权记录过期就是过期，早 60 秒丢弃它只会让用户重来一次。
func (t OAuthToken) IsExpired(now float64) bool {
	return t.IsExpiredWithSkew(now, OAuthRefreshSkewSeconds)
}

// IsExpiredWithSkew 用指定的提前量判断。
func (t OAuthToken) IsExpiredWithSkew(now, skew float64) bool {
	if t.ExpiresAt <= 0 {
		return false
	}
	return now >= t.ExpiresAt-skew
}

// Normalize 补上默认值。
//
// `TokenType` 缺省 `Bearer`：OAuth 的绝大多数服务端用它，
// 而空串会让 `Authorization: ` 头缺类型。
func (t OAuthToken) Normalize() OAuthToken {
	if t.TokenType == "" {
		t.TokenType = OAuthDefaultTokenType
	}
	if t.Extra == nil {
		t.Extra = map[string]any{}
	}
	return t
}

// AuthorizationHeader 构造认证请求头。
//
// 对应 `authorization_header`。**令牌为空时不返回头**：
// 发一个 `Authorization: Bearer ` 空的头会让服务端返回
// 401，而那个 401 看起来像「令牌无效」而不是「没有令牌」。
func AuthorizationHeader(token string) map[string]string {
	if token == "" {
		return map[string]string{}
	}
	return map[string]string{"Authorization": OAuthDefaultTokenType + " " + token}
}

// ---------- 待授权记录 ----------

// OAuthPendingAuth 是一条待授权记录。
//
// 对应 `PendingAuth`。**十个字段**，其中 `CodeVerifier` 是
// PKCE 的核心：它在发起授权时生成，在换令牌时提交，用来
// 证明「换令牌的就是发起授权的那个客户端」。
type OAuthPendingAuth struct {
	Server             string
	CodeVerifier       string
	RedirectURI        string
	ClientID           string
	TokenEndpoint      string
	Resource           string
	Scope              string
	ClientSecret       string
	RevocationEndpoint string
	ExpiresAt          float64
}

// IsExpired 判断待授权记录是否过期。
//
// 对应 `PendingAuth.expired`。**没有提前量**：过期就是过期。
func (p OAuthPendingAuth) IsExpired(now float64) bool {
	return now >= p.ExpiresAt
}

// PendingAuthDict 把待授权记录转成映射。
//
// 对应 `_pending_to_dict`。**十个键，顺序固定**——存储格式
// 一旦变化，已经写盘的记录就读不回来了。
func PendingAuthDict(pending OAuthPendingAuth) map[string]any {
	return map[string]any{
		"server":              pending.Server,
		"code_verifier":       pending.CodeVerifier,
		"redirect_uri":        pending.RedirectURI,
		"client_id":           pending.ClientID,
		"token_endpoint":      pending.TokenEndpoint,
		"resource":            pending.Resource,
		"scope":               pending.Scope,
		"client_secret":       pending.ClientSecret,
		"revocation_endpoint": pending.RevocationEndpoint,
		"expires_at":          pending.ExpiresAt,
	}
}

// PendingAuthFromDict 从映射还原待授权记录。
//
// 对应 `_dict_to_pending`。**非映射 → 无记录**；字段缺失用
// 零值；**`expires_at` 转换失败 → 整条作废**（返回失败）。
//
// 最后那条是保守选择：一个 `expires_at` 是 `"abc"` 的记录
// 说明文件被改坏了，用它去判断过期会得到错误结论。整条丢弃
// 让用户重新授权，比用一个可疑的时间戳安全。
func PendingAuthFromDict(raw any) (OAuthPendingAuth, bool) {
	dict, ok := raw.(map[string]any)
	if !ok {
		return OAuthPendingAuth{}, false
	}

	expiresAt, ok := coerceOAuthFloat(dict["expires_at"])
	if !ok {
		return OAuthPendingAuth{}, false
	}

	return OAuthPendingAuth{
		Server:             coerceOAuthString(dict["server"]),
		CodeVerifier:       coerceOAuthString(dict["code_verifier"]),
		RedirectURI:        coerceOAuthString(dict["redirect_uri"]),
		ClientID:           coerceOAuthString(dict["client_id"]),
		TokenEndpoint:      coerceOAuthString(dict["token_endpoint"]),
		Resource:           coerceOAuthString(dict["resource"]),
		Scope:              coerceOAuthString(dict["scope"]),
		ClientSecret:       coerceOAuthString(dict["client_secret"]),
		RevocationEndpoint: coerceOAuthString(dict["revocation_endpoint"]),
		ExpiresAt:          expiresAt,
	}, true
}

// coerceOAuthString 把值转成字符串。
//
// 对应 `str(raw.get(key, ""))`。**缺失与 nil 都是空串**。
func coerceOAuthString(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// coerceOAuthFloat 把值转成浮点。
//
// 对应 `float(raw.get(key, 0) or 0)`。**nil 与 0 都当 0**；
// 转换失败返回失败。
func coerceOAuthFloat(value any) (float64, bool) {
	switch typed := value.(type) {
	case nil:
		return 0, true
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case string:
		if typed == "" {
			return 0, true
		}
		var parsed float64
		if _, err := fmt.Sscanf(strings.TrimSpace(typed), "%g", &parsed); err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

// ---------- PKCE ----------

// NewOAuthState 生成一个 OAuth state 值。
//
// 对应 `secrets.token_urlsafe(32)`。**32 字节熵**：state 是
// CSRF 防护的核心，短了就能被猜。
func NewOAuthState() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", OAuthError("cannot generate OAuth state: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// NewCodeVerifier 生成一个 PKCE 校验器。
//
// 对应 `base64.urlsafe_b64encode(secrets.token_bytes(48)).rstrip("=")`。
// **48 字节 → 64 个 base64 字符**，在 RFC 7636 的 43–128 范围内。
func NewCodeVerifier() (string, error) {
	raw := make([]byte, OAuthVerifierBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", OAuthError("cannot generate PKCE verifier: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// CodeChallenge 从校验器算出 PKCE 挑战值。
//
// 对应 `code_challenge`。**三步**：
//
//	SHA256(verifier 的 ASCII 字节)
//	base64url 编码
//	**去掉 `=` 填充**
//
// 去填充是 RFC 7636 的要求：有些服务端会因为多余的 `=` 拒绝。
func CodeChallenge(verifier string) string {
	digest := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

// ---------- 端点校验 ----------

// AssertPublicHTTPS 校验一个 OAuth 端点地址。
//
// 对应 `_assert_public_https`。**三道**：
//
//  1. scheme 必须是 `https`
//  2. 必须有 host
//  3. **不能解析到私有地址**
//
// 第 3 道是 SSRF 防护：OAuth 端点解析到内网意味着攻击者可以
// 让服务端去请求内部服务。而 OAuth 的 discovery 是拿
// **用户提供的 URL** 去请求，所以这条路径完全可控。
//
// `isPrivate` 由调用方注入（`IsPrivateHost` 或测试替身）。
func AssertPublicHTTPS(rawURL string, isPrivate func(host string) bool) error {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return OAuthError("OAuth endpoint is not a valid URL: " + err.Error())
	}

	if parsed.Scheme != "https" {
		scheme := parsed.Scheme
		if scheme == "" {
			scheme = "none"
		}
		return OAuthError("OAuth endpoint must be https, got " + scheme)
	}

	host := parsed.Hostname()
	if host == "" {
		return OAuthError("OAuth endpoint has no host")
	}

	if isPrivate != nil && isPrivate(host) {
		return OAuthError("OAuth endpoint resolves to a private/restricted address")
	}
	return nil
}

// ---------- Discovery ----------

// AuthorizationServer 是一个授权服务器的元数据。
type AuthorizationServer struct {
	Issuer                string
	AuthorizationEndpoint string
	TokenEndpoint         string
	ScopesSupported       []string
	RevocationEndpoint    string
}

// MetadataURL 构造 well-known 元数据地址。
//
// 对应 `_metadata_url`。**保留原路径**：
//
//	https://host/tenant1
//	→ https://host/.well-known/oauth-authorization-server/tenant1
//
// 多租户部署把租户放在路径里，丢了它就查到别人的元数据。
func MetadataURL(base, suffix string) (string, error) {
	parsed, err := url.Parse(base)
	if err != nil {
		return "", OAuthError("invalid discovery base: " + err.Error())
	}

	path := strings.TrimRight(parsed.Path, "/")
	wellKnown := "/.well-known/" + suffix
	if path != "" {
		wellKnown = wellKnown + path
	}

	// `url.URL.String` 是指针方法，必须先落到变量上
	assembled := url.URL{
		Scheme: parsed.Scheme,
		Host:   parsed.Host,
		Path:   wellKnown,
	}
	return assembled.String(), nil
}

// OAuthMetadataSuffix 是 authorization server 元数据的后缀。
const OAuthMetadataSuffix = "oauth-authorization-server"

// ---------- 待授权存储的清理 ----------

// PendingStoreEntry 是待授权存储里的一条。
type PendingStoreEntry struct {
	State     string
	ExpiresAt float64
}

// PrunePendingEntries 挑出该保留的待授权条目。
//
// 对应 `PendingStore.put` 里的字典推导：
//
//	{k: v for k, v in data.items()
//	 if isinstance(v, dict) and float(v.get("expires_at", 0) or 0) > now}
//
// **两个条件**：必须是映射、`expires_at > now`。非映射的条目
// （文件被改坏）与已过期的都丢掉。
//
// 每次 `put` 都清一遍：待授权记录很小，但一个用户的流程
// 反复发起会积累一堆过期的 state。不清的话文件只增不减。
func PrunePendingEntries(entries []PendingStoreEntry, now float64) []PendingStoreEntry {
	kept := make([]PendingStoreEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.ExpiresAt > now {
			kept = append(kept, entry)
		}
	}
	return kept
}

// ---------- 描述 ----------

// DescribeOAuthToken 返回令牌状态的一行描述。
//
// **绝不输出令牌内容**——这个方法会出现在日志里。
func DescribeOAuthToken(token OAuthToken, now float64) string {
	state := "valid"
	if token.IsExpired(now) {
		state = "expired"
	}
	refresh := "no-refresh"
	if token.RefreshToken != "" {
		refresh = "refreshable"
	}
	accessLen := len([]rune(token.AccessToken))
	return fmt.Sprintf("oauth token for %q: %s, %s, access=%d chars",
		token.Server, state, refresh, accessLen)
}

// DescribePendingAuth 返回待授权记录的一行描述。
func DescribePendingAuth(pending OAuthPendingAuth, now float64) string {
	state := "active"
	if pending.IsExpired(now) {
		state = "expired"
	}
	return fmt.Sprintf("oauth pending for %q: %s, scope=%q",
		pending.Server, state, pending.Scope)
}
