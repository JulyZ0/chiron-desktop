package oauth

import (
	"strings"
	"testing"
)

func TestLoadEmbedded(t *testing.T) {
	profiles, err := Load()
	if err != nil {
		t.Fatalf("加载内嵌数据失败：%v", err)
	}
	if len(profiles) < 7 {
		t.Fatalf("profile 数量 = %d，明显偏少", len(profiles))
	}
	for id, profile := range profiles {
		if profile.Type != id {
			t.Fatalf("%s 的 Type = %q", id, profile.Type)
		}
		if profile.Protocol != ProtocolOIDC && profile.Protocol != ProtocolOAuth2 {
			t.Fatalf("%s 的 protocol = %q", id, profile.Protocol)
		}
	}
}

// 关键端点必须与既有实现一致：这些地址改动会直接让登录失效。
func TestEndpointsMatchKnownValues(t *testing.T) {
	profiles, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	github, ok := profiles["github"]
	if !ok {
		t.Fatal("缺少 github")
	}
	if github.AuthURL != "https://github.com/login/oauth/authorize" {
		t.Fatalf("github auth_url = %q", github.AuthURL)
	}
	if github.UserinfoURL != "https://api.github.com/user" {
		t.Fatalf("github userinfo_url = %q", github.UserinfoURL)
	}
	if len(github.Scopes) != 2 || github.Scopes[0] != "read:user" {
		t.Fatalf("github scopes = %v", github.Scopes)
	}

	google, ok := profiles["google"]
	if !ok {
		t.Fatal("缺少 google")
	}
	if google.Protocol != ProtocolOIDC || google.Issuer != "https://accounts.google.com" {
		t.Fatalf("google = %+v", google)
	}
}

// custom 允许没有固定端点（用户自填 IdP）。
func TestCustomMayHaveNoEndpoints(t *testing.T) {
	profiles, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	custom, ok := profiles["custom"]
	if !ok {
		t.Fatal("缺少 custom")
	}
	if custom.Issuer != "" || custom.AuthURL != "" {
		t.Fatalf("custom 不该预置端点：%+v", custom)
	}
}

func TestParseRejectsInvalid(t *testing.T) {
	cases := map[string]string{
		"没有 profiles":        "[other]\nx = 1\n",
		"非法 protocol":        "[profiles.x]\nprotocol = \"saml\"\n",
		"oidc 缺 issuer":      "[profiles.x]\nprotocol = \"oidc\"\n",
		"oauth2 缺 token_url": "[profiles.x]\nprotocol = \"oauth2\"\nauth_url = \"https://a/b\"\n",
		"端点不是绝对地址":           "[profiles.x]\nprotocol = \"oauth2\"\nauth_url = \"/relative\"\ntoken_url = \"https://a/t\"\n",
	}
	for name, data := range cases {
		if _, err := Parse([]byte(data)); err == nil {
			t.Fatalf("%s 应当报错", name)
		}
	}
}

// 中文/特殊字符不应出现在 id 里（id 会被当成 key 使用）。
func TestProfileIDsAreSlugs(t *testing.T) {
	profiles, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for id := range profiles {
		if strings.TrimSpace(id) != id || strings.ContainsAny(id, " \t()[]") {
			t.Fatalf("非法 profile id：%q", id)
		}
	}
}
