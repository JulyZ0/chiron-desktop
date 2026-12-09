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
// 镜像 window.resolveTitleBarMode 的「主窗口」分支（对方未导出）：argv 优先、其次
// 环境变量、兜底 custom。目标值其实由 window.MainWindowOptions() 的 Frameless 决定
// （Frameless ⇔ custom），这里只提供前端渲染标题栏所需的字符串；两处不一致时以
// MainWindowOptions 为准，改这里之前先看 window/app.go:98。
func titleBarMode() string {
	for _, arg := range os.Args[1:] {
		if strings.HasPrefix(arg, titleBarArgPrefix) {
			return normalizeTitleBar(strings.TrimPrefix(arg, titleBarArgPrefix))
		}
	}
	if raw := env(envTitleBar); raw != "" {
		return normalizeTitleBar(raw)
	}
	return "custom"
}

func normalizeTitleBar(raw string) string {
	switch raw {
	case "custom", "inset", "native":
		return raw
	}
	return "native"
}
