package auth

import (
	"net/url"
	"strings"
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

var providerProfiles = map[string]ProviderProfile{
	ProviderGoogle: {
		Type:     ProviderGoogle,
		Protocol: ProtocolOIDC,
		Issuer:   "https://accounts.google.com",
		Scopes:   []string{"openid", "email", "profile"},
	},
	ProviderGitHub: {
		Type:        ProviderGitHub,
		Protocol:    ProtocolOAuth2,
		AuthURL:     "https://github.com/login/oauth/authorize",
		TokenURL:    "https://github.com/login/oauth/access_token",
		UserinfoURL: "https://api.github.com/user",
		Scopes:      []string{"read:user", "user:email"},
	},
	ProviderWeChat: {
		Type:        ProviderWeChat,
		Protocol:    ProtocolOAuth2,
		AuthURL:     "https://open.weixin.qq.com/connect/qrconnect",
		TokenURL:    "https://api.weixin.qq.com/sns/oauth2/access_token",
		UserinfoURL: "https://api.weixin.qq.com/sns/userinfo",
		Scopes:      []string{"snsapi_login"},
	},
	ProviderDingTalk: {
		Type:        ProviderDingTalk,
		Protocol:    ProtocolOAuth2,
		AuthURL:     "https://login.dingtalk.com/oauth2/auth",
		TokenURL:    "https://api.dingtalk.com/v1.0/oauth2/userAccessToken",
		UserinfoURL: "https://api.dingtalk.com/contact/users/me",
		Scopes:      []string{"openid"},
	},
	ProviderFeishu: {
		Type:        ProviderFeishu,
		Protocol:    ProtocolOAuth2,
		AuthURL:     "https://passport.feishu.cn/suite/passport/oauth/v2/authorize",
		TokenURL:    "https://passport.feishu.cn/suite/passport/oauth/v2/token",
		UserinfoURL: "https://passport.feishu.cn/suite/passport/oauth/v2/userinfo",
		Scopes:      []string{"user_info"},
	},
	ProviderQQ: {
		Type:        ProviderQQ,
		Protocol:    ProtocolOAuth2,
		AuthURL:     "https://graph.qq.com/oauth2.0/authorize",
		TokenURL:    "https://graph.qq.com/oauth2.0/token",
		UserinfoURL: "https://graph.qq.com/user/get_user_info",
		Scopes:      []string{"get_user_info"},
	},
	ProviderCustom: {
		Type:     ProviderCustom,
		Protocol: ProtocolOIDC,
		Scopes:   []string{"openid", "email", "profile"},
	},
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

const wechatMPAuthURL = "https://open.weixin.qq.com/connect/oauth2/authorize"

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
