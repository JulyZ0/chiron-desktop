// Package oauth 从数据文件加载第三方登录方（OAuth2 / OIDC）的端点定义。
//
// 为什么搬出 Go：这些是**外部契约数据**（7 个平台的授权/令牌/用户信息地址）。
// 放在 auth 包的 map 字面量里意味着"加一个登录方要改代码并重新编译"，
// 也无法让内网部署替换成自己的 IdP。
//
// 本包只依赖标准库与仓库内 TOML 子集解析器。
package oauth

import (
	_ "embed"
	"fmt"
	"net/url"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/config/toml"
)

//go:embed oauth.toml
var defaultData []byte

// 协议取值。
const (
	ProtocolOIDC   = "oidc"
	ProtocolOAuth2 = "oauth2"
)

// Profile 是一个登录方的端点定义。
type Profile struct {
	Type        string
	Protocol    string
	Issuer      string
	AuthURL     string
	TokenURL    string
	UserinfoURL string
	Scopes      []string
}

// Load 解析内嵌的 oauth.toml。
func Load() (map[string]Profile, error) { return Parse(defaultData) }

// Parse 解析给定内容（便于测试与外部覆盖）。
func Parse(data []byte) (map[string]Profile, error) {
	root, err := toml.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("oauth: 解析失败：%w", err)
	}
	table, ok := root["profiles"].(map[string]any)
	if !ok || len(table) == 0 {
		return nil, fmt.Errorf("oauth: 数据里没有 [profiles.<id>] 段")
	}

	profiles := make(map[string]Profile, len(table))
	for id, raw := range table {
		fields, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("oauth: %s 不是表", id)
		}
		profile, err := build(id, fields)
		if err != nil {
			return nil, err
		}
		profiles[id] = profile
	}
	return profiles, nil
}

func build(id string, raw map[string]any) (Profile, error) {
	profile := Profile{
		Type:        id,
		Protocol:    stringField(raw, "protocol"),
		Issuer:      stringField(raw, "issuer"),
		AuthURL:     stringField(raw, "auth_url"),
		TokenURL:    stringField(raw, "token_url"),
		UserinfoURL: stringField(raw, "userinfo_url"),
		Scopes:      stringSlice(raw, "scopes"),
	}
	if profile.Protocol == "" {
		profile.Protocol = ProtocolOAuth2
	}
	if profile.Protocol != ProtocolOIDC && profile.Protocol != ProtocolOAuth2 {
		return Profile{}, fmt.Errorf("oauth: %s 的 protocol 非法：%s", id, profile.Protocol)
	}
	// 端点必须可用：给了就必须是绝对 http(s) 地址，避免运行到一半才发现拼错。
	for name, value := range map[string]string{
		"issuer":       profile.Issuer,
		"auth_url":     profile.AuthURL,
		"token_url":    profile.TokenURL,
		"userinfo_url": profile.UserinfoURL,
	} {
		if value == "" {
			continue
		}
		parsed, err := url.Parse(value)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			return Profile{}, fmt.Errorf("oauth: %s 的 %s 不是绝对地址：%s", id, name, value)
		}
	}
	// custom 允许全空（由用户在界面里填自己的 IdP）。
	if id != "custom" {
		if profile.Protocol == ProtocolOIDC && profile.Issuer == "" {
			return Profile{}, fmt.Errorf("oauth: %s 是 oidc 但没有 issuer", id)
		}
		if profile.Protocol == ProtocolOAuth2 && (profile.AuthURL == "" || profile.TokenURL == "") {
			return Profile{}, fmt.Errorf("oauth: %s 是 oauth2 但缺少 auth_url 或 token_url", id)
		}
	}
	return profile, nil
}

func stringField(raw map[string]any, key string) string {
	value, _ := raw[key].(string)
	return strings.TrimSpace(value)
}

func stringSlice(raw map[string]any, key string) []string {
	items, ok := raw[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			out = append(out, text)
		}
	}
	return out
}
