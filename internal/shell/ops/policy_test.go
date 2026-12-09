package ops

// policy_test.go：服务地址分级与验证码 CSP 来源表。

import (
	"strings"
	"testing"
)

func TestClassifyAPIURL(t *testing.T) {
	cases := []struct {
		name          string
		raw           string
		allowInsecure bool
		wantOK        bool
		wantReason    string
		wantURL       string
		wantLoopback  bool
	}{
		{name: "空串", raw: "", wantReason: "empty"},
		{name: "无法解析", raw: "127.0.0.1:8080", wantReason: "unparsable"},
		{name: "协议不支持", raw: "ftp://example.com", wantReason: "scheme"},
		{name: "内嵌凭据", raw: "https://user:pass@example.com", wantReason: "credentials-in-url"},
		{name: "远程明文默认拒绝", raw: "http://api.example.com", wantReason: "insecure-scheme"},
		{
			name: "远程明文允许", raw: "http://api.example.com", allowInsecure: true,
			wantOK: true, wantURL: "http://api.example.com",
		},
		{
			name: "回环明文放行", raw: "http://127.0.0.1:8080", wantOK: true,
			wantURL: "http://127.0.0.1:8080", wantLoopback: true,
		},
		{
			name: "localhost 明文放行", raw: "http://localhost:3000/api", wantOK: true,
			wantURL: "http://localhost:3000", wantLoopback: true,
		},
		{
			name: "IPv6 回环", raw: "http://[::1]:9000", wantOK: true, wantURL: "http://[::1]:9000",
			wantLoopback: true,
		},
		{
			name: "默认端口被省略", raw: "https://api.example.com:443/base", wantOK: true,
			wantURL: "https://api.example.com",
		},
		{
			name: "非默认端口保留", raw: "https://api.example.com:8443/base", wantOK: true,
			wantURL: "https://api.example.com:8443",
		},
		{
			name: "主机大小写归一", raw: "HTTPS://API.Example.COM", wantOK: true,
			wantURL: "https://api.example.com",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			verdict := classifyAPIURL(testCase.raw, testCase.allowInsecure)
			if verdict.OK != testCase.wantOK {
				t.Fatalf("ok 期望 %v，得到 %+v", testCase.wantOK, verdict)
			}
			if !testCase.wantOK {
				if verdict.Reason != testCase.wantReason {
					t.Fatalf("reason 期望 %q，得到 %q", testCase.wantReason, verdict.Reason)
				}
				if verdict.Message == "" {
					t.Fatal("拒绝时必须给用户可见的 message")
				}
				return
			}
			if verdict.URL != testCase.wantURL {
				t.Fatalf("origin 期望 %q，得到 %q", testCase.wantURL, verdict.URL)
			}
			if verdict.IsLoopback != testCase.wantLoopback {
				t.Fatalf("isLoopback 期望 %v，得到 %v", testCase.wantLoopback, verdict.IsLoopback)
			}
		})
	}
}

func TestIsLoopbackHost(t *testing.T) {
	loopback := []string{"localhost", "LOCALHOST", "127.0.0.1", "127.9.9.9", "::1", "[::1]"}
	for _, host := range loopback {
		if !isLoopbackHost(host) {
			t.Fatalf("%q 应判为回环", host)
		}
	}
	for _, host := range []string{"example.com", "10.0.0.1", "128.0.0.1", ""} {
		if isLoopbackHost(host) {
			t.Fatalf("%q 不该判为回环", host)
		}
	}
}

func TestCanSendCredentials(t *testing.T) {
	cases := []struct {
		raw           string
		allowInsecure bool
		wantOK        bool
		wantReason    string
	}{
		{raw: "https://api.example.com", wantOK: true},
		{raw: "http://127.0.0.1:8080", wantOK: true},
		{raw: "http://api.example.com", wantReason: "plaintext-non-loopback"},
		{raw: "http://api.example.com", allowInsecure: true, wantOK: true},
		{raw: "", wantReason: "empty"},
	}
	for _, testCase := range cases {
		ok, reason := CanSendCredentials(testCase.raw, testCase.allowInsecure)
		if ok != testCase.wantOK {
			t.Fatalf("%q: ok 期望 %v，得到 %v（reason=%q）", testCase.raw, testCase.wantOK, ok, reason)
		}
		if !testCase.wantOK && reason != testCase.wantReason {
			t.Fatalf("%q: reason 期望 %q，得到 %q", testCase.raw, testCase.wantReason, reason)
		}
	}
}

func TestParseProviderList(t *testing.T) {
	// 未设置 → 默认表。
	if got := ParseProviderList(nil, DefaultEnabledProviders); len(got) != 1 || got[0] != "turnstile" {
		t.Fatalf("未设置应回落默认表：%v", got)
	}
	// 设置了但为空 → 空表（源实现的关键分支：不是回落默认）。
	empty := ""
	if got := ParseProviderList(&empty, DefaultEnabledProviders); len(got) != 0 {
		t.Fatalf("空串应得到空表：%v", got)
	}
	ok := "Turnstile, hcaptcha , turnstile,TENCENT,"
	got := ParseProviderList(&ok, DefaultEnabledProviders)
	want := []string{"turnstile", "hcaptcha", "tencent"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("解析/去重/小写不对：%v", got)
	}
}

func TestEnabledProvidersFromEnv(t *testing.T) {
	t.Setenv(envCaptchaProviders, "recaptcha")
	if got := EnabledProviders(); len(got) != 1 || got[0] != "recaptcha" {
		t.Fatalf("环境变量未生效：%v", got)
	}
	t.Setenv(envCaptchaProviders, "")
	if got := EnabledProviders(); len(got) != 0 {
		t.Fatalf("空环境变量应得到空表：%v", got)
	}
}

func TestBuildCaptchaCSP(t *testing.T) {
	turnstile := BuildCaptchaCSP([]string{"turnstile"})
	if strings.Join(turnstile.Script, ",") != "https://challenges.cloudflare.com" {
		t.Fatalf("turnstile script 来源不对：%v", turnstile.Script)
	}
	if strings.Join(turnstile.Frame, ",") != "https://challenges.cloudflare.com" {
		t.Fatalf("turnstile frame 来源不对：%v", turnstile.Frame)
	}

	mixed := BuildCaptchaCSP([]string{"turnstile", "tencent"})
	if len(mixed.Frame) != 3 {
		t.Fatalf("两家厂商的 frame 来源应有 3 条：%v", mixed.Frame)
	}
	// 顺序：先 turnstile，再 tencent 的 ssl 与 turing。
	if mixed.Frame[1] != "https://ssl.captcha.qq.com" || mixed.Frame[2] != "https://turing.captcha.qcloud.com" {
		t.Fatalf("frame 顺序不对：%v", mixed.Frame)
	}

	// 未知厂商被忽略；重复不会重复添加。
	deduped := BuildCaptchaCSP([]string{"turnstile", "unknown", "turnstile"})
	if len(deduped.Script) != 1 {
		t.Fatalf("重复厂商应去重：%v", deduped.Script)
	}

	empty := BuildCaptchaCSP(nil)
	if empty.Script == nil || len(empty.Script) != 0 {
		t.Fatalf("空启用表应得到空切片（不是 nil）：%+v", empty)
	}
}
