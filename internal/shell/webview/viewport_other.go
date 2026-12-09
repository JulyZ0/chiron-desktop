//go:build !windows

package webview

// 非 Windows：没有内嵌视图后端。
//
// Wails v3.1.0 没有子视图 API（G5），而本组采用的替代路径是 Win32 的 SetParent + WS_CHILD
// 重挂，只在 Windows 后端成立。macOS 侧要等价得用 NSView 重挂（私有/半私有 API），
// Linux 侧要 GTK socket/plug —— 两者都不在 P2 的范围（plans.md：「非 Windows 分支未编译」）。
//
// 因此这里显式返回不可用：Attach 会让前端拿到错误并在面板里显示原因，
// 而不是给出一个看起来能用的空壳。

import (
	_ "errors"
)

// newViewportFactory 返回一个总是失败的工厂。
func newViewportFactory(_ Deps) ViewportFactory {
	return func(string) (Viewport, error) {
		return nil, ErrViewportUnavailable
	}
}
