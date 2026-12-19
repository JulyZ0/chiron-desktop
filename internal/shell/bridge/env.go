package bridge

// env.go 收拢注入脚本要用的启动常量。
//
// Electron 时代这些东西来自 main.cjs 的 additionalArguments（--chiron-api-url= 等），
// Wails 下渲染端没有 argv，所以 env 是等价入口 —— 与 window/app.go:35 的
// CHIRON_TITLEBAR 取同一个约定。apiUrl / mode / version 不在这里：它们由 P1 的
// assets.go 注入，本包不复制一份。

import (
	"os"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/shell/window"
)

const (
	envDeviceToken   = "CHIRON_DEVICE_TOKEN"
	envAllowInsecure = "CHIRON_DESKTOP_ALLOW_INSECURE"
	envTitleBar      = "CHIRON_TITLEBAR"

	titleBarArgPrefix = "--chiron-titlebar="
)

func env(name string) string { return strings.TrimSpace(os.Getenv(name)) }

func envFlag(name string) bool {
	switch strings.ToLower(env(name)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// titleBarMode 解析 titleBar.mode，取值域与 window.TitleBarMode 一致。
//
// 兜底直接问 window.EffectiveTitleBarMode()，不再自己写死 "custom"：两处各自推导
// 平台默认值时，darwin 会出现「前端按 custom 画自绘顶栏、窗口却带系统标题栏」的
// 双标题栏。registry.go 已经 import 了 window 包，这里复用同一个解析器不会引入环。
//
// 正常路径上这个函数用不到：cmd/chiron-desktop/assets.go 注入时会显式带上
// window.EffectiveTitleBarMode()，只有 Snippet(Config{}) 这种裸调用才落到这里。
func titleBarMode() string {
	for _, arg := range os.Args[1:] {
		if strings.HasPrefix(arg, titleBarArgPrefix) {
			return normalizeTitleBar(strings.TrimPrefix(arg, titleBarArgPrefix))
		}
	}
	if raw := env(envTitleBar); raw != "" {
		return normalizeTitleBar(raw)
	}
	return window.EffectiveTitleBarMode()
}

func normalizeTitleBar(raw string) string {
	switch raw {
	case "custom", "inset", "native":
		return raw
	}
	return "native"
}
