//go:build windows

package device

// open_windows.go 是「打开路径 / 在资源管理器里定位」的 Windows 实现。
//
// Electron 用 shell.openPath / shell.showItemInFolder；Wails v3.1.0 没有等价的
// 系统外壳 API（pkg/application 里没有 openPath / showItemInFolder），
// 所以这里用系统自带的两条命令行等价物，并把它记进 gaps.md：
//
//	open   → rundll32.exe url.dll,FileProtocolHandler <path>
//	reveal → explorer.exe /select,<path>
//
// 只接受已经过 authorizeOpenPath 判定的绝对路径；参数直接进 argv，
// 不经过 cmd.exe 拼接，因此路径里的 & | ^ 之类不会变成命令。

import (
	"errors"
	"os/exec"
)

func openPathDefault(path string, reveal bool) error {
	if path == "" {
		return errors.New("empty-path")
	}
	if reveal {
		// #nosec G204 —— 参数是已判定过的绝对路径，不经 shell。
		return exec.Command("explorer.exe", "/select,"+path).Start()
	}
	// #nosec G204 —— 同上。
	return exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", path).Start()
}
