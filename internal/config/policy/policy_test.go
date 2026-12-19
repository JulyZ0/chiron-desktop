package policy

import (
	"reflect"
	"testing"
)

func TestLoadCaptchaEmbedded(t *testing.T) {
	specs, err := LoadCaptcha()
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	if len(specs) < 4 {
		t.Fatalf("厂商数量 = %d，明显偏少", len(specs))
	}
}

// 放行的来源必须与既有实现完全一致——多一条是放宽安全边界，
// 少一条就是"验证码永远加载不出来"。
func TestCaptchaSourcesMatchKnownValues(t *testing.T) {
	specs, err := LoadCaptcha()
	if err != nil {
		t.Fatal(err)
	}

	cases := map[string]CaptchaSpec{
		"turnstile": {
			Script:    []string{"https://challenges.cloudflare.com"},
			Frame:     []string{"https://challenges.cloudflare.com"},
			Connect:   []string{"https://challenges.cloudflare.com"},
			VerifyURL: "https://challenges.cloudflare.com/turnstile/v0/siteverify",
		},
		"recaptcha": {
			Script:    []string{"https://www.google.com", "https://www.gstatic.com"},
			Frame:     []string{"https://www.google.com", "https://www.gstatic.com"},
			Connect:   []string{"https://www.google.com", "https://www.gstatic.com"},
			VerifyURL: "https://www.google.com/recaptcha/api/siteverify",
		},
		"hcaptcha": {
			Script:    []string{"https://js.hcaptcha.com"},
			Frame:     []string{"https://js.hcaptcha.com", "https://newassets.hcaptcha.com"},
			Connect:   []string{"https://js.hcaptcha.com", "https://newassets.hcaptcha.com"},
			VerifyURL: "https://api.hcaptcha.com/siteverify",
		},
		"tencent": {
			Script:    []string{"https://ssl.captcha.qq.com"},
			Frame:     []string{"https://ssl.captcha.qq.com", "https://turing.captcha.qcloud.com"},
			Connect:   []string{"https://ssl.captcha.qq.com", "https://turing.captcha.qcloud.com"},
			VerifyURL: "https://ssl.captcha.qq.com/ticket/verify",
		},
	}

	for id, want := range cases {
		got, ok := specs[id]
		if !ok {
			t.Fatalf("缺少 %s", id)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s 来源不一致：\n loaded=%v\n want  =%v", id, got, want)
		}
	}
}

func TestParseCaptchaRejectsInvalid(t *testing.T) {
	cases := map[string]string{
		"没有 providers": "[other]\nx = 1\n",
		"来源不是绝对地址":     "[providers.x]\nscript = [\"/relative\"]\n",
		"没有任何来源":       "[providers.x]\n",
	}
	for name, data := range cases {
		if _, err := ParseCaptcha([]byte(data)); err == nil {
			t.Fatalf("%s 应当报错", name)
		}
	}
}
