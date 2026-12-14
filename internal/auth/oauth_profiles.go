package auth

import (
	"net/url"
	"strings"

	endpoints "github.com/JulyZ0/chiron-desktop/internal/config/endpoints"
	configoauth "github.com/JulyZ0/chiron-desktop/internal/config/oauth"
)

type ProviderProfile struct {
	Type        string
	Protocol    string
	Issuer      string
	AuthURL     string
	TokenURL    string
	UserinfoURL string
	Scopes      []string
}

const (
	ProtocolOIDC   = "oidc"
	ProtocolOAuth2 = "oauth2"
)

const (
	ProviderGoogle   = "google"
	ProviderGitHub   = "github"
	ProviderWeChat   = "wechat"
	ProviderDingTalk = "dingtalk"
	ProviderFeishu   = "feishu"
	ProviderQQ       = "qq"
	ProviderCustom   = "custom"
)

// providerProfiles 来自**唯一数据源** internal/config/oauth/oauth.toml。
//
// 迁移说明：此前这里是 map 字面量，7 个登录方的 16 个端点硬编码在本文件里，
// 加一个登录方要改代码。现在增删改只需编辑数据文件。
var providerProfiles = mustLoadProfiles()

// mustLoadProfiles 把数据文件映射成本包的类型。
//
// 数据文件损坏属于构建事故：启动即 panic，避免"某些登录方忽然消失"且无迹可循。
func mustLoadProfiles() map[string]ProviderProfile {
	profiles, err := configoauth.Load()
	if err != nil {
		panic("auth: 加载 OAuth provider profile 失败（internal/config/oauth/oauth.toml）：" + err.Error())
	}
	out := make(map[string]ProviderProfile, len(profiles))
	for id, profile := range profiles {
		out[id] = ProviderProfile{
			Type:        profile.Type,
			Protocol:    profile.Protocol,
			Issuer:      profile.Issuer,
			AuthURL:     profile.AuthURL,
			TokenURL:    profile.TokenURL,
			UserinfoURL: profile.UserinfoURL,
			Scopes:      profile.Scopes,
		}
	}
	return out
}

func GetProviderProfile(providerType string) (ProviderProfile, bool) {
	p, ok := providerProfiles[providerType]
	return p, ok
}

func KnownProviderTypes() []string {
	return []string{ProviderGoogle, ProviderGitHub, ProviderWeChat, ProviderDingTalk, ProviderFeishu, ProviderQQ, ProviderCustom}
}

func IsKnownProviderType(t string) bool {
	_, ok := providerProfiles[t]
	return ok
}

func ValidProtocol(p string) bool {
	return p == ProtocolOIDC || p == ProtocolOAuth2
}

func ResolveEndpoints(providerType string, issuer, authURL, tokenURL, userinfoURL string) (string, string, string, string) {
	profile, ok := providerProfiles[providerType]
	if !ok {
		return issuer, authURL, tokenURL, userinfoURL
	}
	if issuer == "" {
		issuer = profile.Issuer
	}
	if authURL == "" {
		authURL = profile.AuthURL
	}
	if tokenURL == "" {
		tokenURL = profile.TokenURL
	}
	if userinfoURL == "" {
		userinfoURL = profile.UserinfoURL
	}
	return issuer, authURL, tokenURL, userinfoURL
}

func DefaultScopes(providerType string) []string {
	if profile, ok := providerProfiles[providerType]; ok && len(profile.Scopes) > 0 {
		return profile.Scopes
	}
	return []string{"openid", "email", "profile"}
}

const wechatMPAuthURL = endpoints.WeixinOpenAuth + "/connect/oauth2/authorize"

func wechatEffectiveAuthURL(authURL string, extra map[string]string) string {
	if extra["mode"] == "mp" {
		return wechatMPAuthURL
	}
	return authURL
}

// buildAuthURL 拼一个 OAuth 授权地址。
//
// 固定四个参数（`client_id` / `redirect_uri` / `response_type=code` /
// `scope`）加上一个 `state`，再合并 `extraParams`。
//
// **当前状态：实现完整、未接线。** 整个 OAuth 授权码流程
// （发起授权 → 回调→ 换 token）尚未迁移，而这个函数是第一步。
//
//nolint:unused // 保留：OAuth 授权 URL 拼接，见上方说明（待授权码流程接线）
func buildAuthURL(base, clientID, redirectURL string, scopes []string, state string, extraParams url.Values) string {
	q := url.Values{}
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURL)
	q.Set("response_type", "code")
	if len(scopes) > 0 {
		q.Set("scope", strings.Join(scopes, " "))
	}
	q.Set("state", state)
	for k, vs := range extraParams {
		for _, v := range vs {
			q.Set(k, v)
		}
	}
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	return base + sep + q.Encode()
}
