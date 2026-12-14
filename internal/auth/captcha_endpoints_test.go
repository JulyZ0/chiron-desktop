package auth

import (
	"strings"
	"testing"
)

// 验证码校验端点来自 internal/config/policy/captcha.toml。
//
// 这条测试锁的是**接线**：数据文件里的 verify_url 必须真的被本包读到。
// 之前 auth 包没有测试，端点迁移只能靠编译通过来"验证"，这不够——
// 数据文件字段名写错时编译照样通过，但校验会在运行时报 unreachable。
func TestDefaultCaptchaEndpointsWired(t *testing.T) {
	want := map[string]string{
		CaptchaTurnstile: "https://challenges.cloudflare.com/turnstile/v0/siteverify",
		CaptchaRecaptcha: "https://www.google.com/recaptcha/api/siteverify",
		CaptchaHCaptcha:  "https://api.hcaptcha.com/siteverify",
		CaptchaTencent:   "https://ssl.captcha.qq.com/ticket/verify",
	}
	for provider, url := range want {
		got, ok := defaultCaptchaEndpoints[provider]
		if !ok {
			t.Fatalf("%s 缺少校验端点（数据文件未接线）", provider)
		}
		if got != url {
			t.Fatalf("%s 端点 = %q，期望 %q", provider, got, url)
		}
	}
}

// 端点必须是绝对地址，否则 HTTP 客户端会在运行时才报错。
func TestCaptchaEndpointsAreAbsolute(t *testing.T) {
	for provider, url := range defaultCaptchaEndpoints {
		if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
			t.Fatalf("%s 的端点不是绝对地址：%q", provider, url)
		}
	}
}
