package main

import "testing"

// 注入给前端的 apiUrl 必须是**实际在监听**的地址。
//
// 这条断言守的是一个真实故障：这里曾写死 http://127.0.0.1:8080，而网关在 18600，
// 前端 axios 的 baseURL 取这个值 → 桥接不可用时所有请求打到空端口，
// 表现为会话列表、项目列表、组件健康面板全部为空。
func TestDesktopConfigUsesLiveAPIURL(t *testing.T) {
	t.Setenv("CHIRON_DESKTOP_API_URL", "")
	t.Cleanup(func() { setLiveAPIURL("") })

	setLiveAPIURL("http://127.0.0.1:18600")
	config := loadDesktopConfig()
	if config.APIURL != "http://127.0.0.1:18600" {
		t.Fatalf("apiUrl = %q，期望实时监听地址", config.APIURL)
	}
	if config.APIURL == "http://127.0.0.1:8080" {
		t.Fatal("不得回落到写死的默认端口")
	}
}

// 端口还没确定时给空串，让前端走进程内桥接，而不是编造地址。
func TestDesktopConfigEmptyBeforePortKnown(t *testing.T) {
	t.Setenv("CHIRON_DESKTOP_API_URL", "")
	t.Cleanup(func() { setLiveAPIURL("") })
	setLiveAPIURL("")

	if config := loadDesktopConfig(); config.APIURL != "" {
		t.Fatalf("端口未就绪时 apiUrl 应为空，实际 %q", config.APIURL)
	}
}

// 环境变量仍要能覆盖（运维/演练用）。
func TestDesktopConfigEnvOverridesLive(t *testing.T) {
	t.Setenv("CHIRON_DESKTOP_API_URL", "http://127.0.0.1:19999")
	t.Cleanup(func() { setLiveAPIURL("") })
	setLiveAPIURL("http://127.0.0.1:18600")

	if config := loadDesktopConfig(); config.APIURL != "http://127.0.0.1:19999" {
		t.Fatalf("环境变量应优先，实际 %q", config.APIURL)
	}
}
