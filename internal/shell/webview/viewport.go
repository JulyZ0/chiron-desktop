package webview

// 视图后端的平台无关装配点。真正的实现在 viewport_windows.go / viewport_other.go，
// 两者签名必须一致（用文件后缀区分平台，不用运行时 if —— 见 02-shell.md 通用规则）。

import (
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	// windowNamePrefix 是本组创建的浏览器视图窗口的名字前缀。
	windowNamePrefix = "chiron-browser-"

	// mainWindowName 与 cmd/chiron-desktop/window.go、internal/shell/window/app.go 一致。
	// 2a 组没导出这个常量，这里复制字面量，不做跨组 import（02-shell.md 通用规则）。
	mainWindowName = "main"

	// sentinelTimeout 是哨兵页握手的最长等待。
	sentinelTimeout = 5000 * time.Millisecond

	// navigationTimeout 是单次导航等待 WebViewNavigationCompleted 的上限。
	navigationTimeout = 20000 * time.Millisecond
)

// Deps 是构造视图后端需要的外部依赖。
type Deps struct {
	// App 是 Wails 应用（nil 时用 application.Get()）。
	App *application.App
	// Bridge 是 JS 往返桥（必须非 nil）。
	Bridge *jsBridge
	// MainWindowName 是承载视图的父窗口名，空则用 "main"。
	MainWindowName string
}

func (d Deps) app() *application.App {
	if d.App != nil {
		return d.App
	}
	return application.Get()
}

func (d Deps) mainName() string {
	if d.MainWindowName != "" {
		return d.MainWindowName
	}
	return mainWindowName
}

// ViewWindowName 返回某个宿主对应的窗口名。
func ViewWindowName(hostID string) string {
	return windowNamePrefix + hostKey(hostID)
}
