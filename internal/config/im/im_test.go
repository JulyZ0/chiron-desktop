package im

import "testing"

func TestDefaults(t *testing.T) {
	endpoints := Default()
	cases := map[string]string{
		"dingtalk api":  endpoints.DingTalkAPI,
		"dingtalk oapi": endpoints.DingTalkOAPI,
		"qq api":        endpoints.QQAPI,
		"qq sandbox":    endpoints.QQSandbox,
		"qq token":      endpoints.QQToken,
		"weixin api":    endpoints.WeixinAPI,
	}
	want := map[string]string{
		"dingtalk api":  "https://api.dingtalk.com",
		"dingtalk oapi": "https://oapi.dingtalk.com",
		"qq api":        "https://api.sgroup.qq.com",
		"qq sandbox":    "https://sandbox.api.sgroup.qq.com",
		"qq token":      "https://bots.qq.com",
		"weixin api":    "https://ilinkai.weixin.qq.com",
	}
	for name, got := range cases {
		if got != want[name] {
			t.Fatalf("%s = %q，期望 %q", name, got, want[name])
		}
	}
}

// 环境变量必须能替换基址（内网代理/私有网关）。
func TestEnvOverrides(t *testing.T) {
	env := func(key string) string {
		switch key {
		case EnvDingTalkAPI:
			return "https://proxy.internal/dingtalk"
		case EnvQQAPI:
			return "https://proxy.internal/qq"
		}
		return ""
	}
	endpoints := Load(env)
	if endpoints.DingTalkAPI != "https://proxy.internal/dingtalk" {
		t.Fatalf("dingtalk 未被覆盖：%q", endpoints.DingTalkAPI)
	}
	if endpoints.QQAPI != "https://proxy.internal/qq" {
		t.Fatalf("qq 未被覆盖：%q", endpoints.QQAPI)
	}
	// 没设的项必须保持默认，不能被清空。
	if endpoints.DingTalkOAPI != Default().DingTalkOAPI {
		t.Fatalf("未设的项被改动了：%q", endpoints.DingTalkOAPI)
	}
}

// 空白值视为"没设置"：一次误设不该让 IM 全部指向空地址。
func TestBlankEnvKeepsDefault(t *testing.T) {
	env := func(string) string { return "   " }
	if got := Load(env).DingTalkAPI; got != Default().DingTalkAPI {
		t.Fatalf("空白覆盖应当被忽略，实际 %q", got)
	}
}

// 基址应当是可拼接的（不带尾斜杠），否则 path 拼出来会出现双斜杠。
func TestDefaultsHaveNoTrailingSlash(t *testing.T) {
	endpoints := Default()
	for name, value := range map[string]string{
		"DingTalkAPI":  endpoints.DingTalkAPI,
		"DingTalkOAPI": endpoints.DingTalkOAPI,
		"QQAPI":        endpoints.QQAPI,
		"QQSandbox":    endpoints.QQSandbox,
		"QQToken":      endpoints.QQToken,
		"WeixinAPI":    endpoints.WeixinAPI,
	} {
		if value == "" || value[len(value)-1] == '/' {
			t.Fatalf("%s = %q，不应为空或以斜杠结尾", name, value)
		}
	}
}
