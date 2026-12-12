//go:build windows

package device

// open_windows.go 是「打开路径 / 在资源管理器里定位」的 Windows 实现。
//
// Electron 用 shell.openPath / shell.showItemInFolder；Wails v3.1.0 没有等价的
// 系统外壳 API（pkg/application 里没有 openPath / showItemInFolder），
// 所以这里用系统 API 的等价物：
//
//	open   → ShellExecuteW("open", <path>)
//	reveal → explorer.exe /select,<path>
//
// 只接受已经过 authorizeOpenPath 判定的绝对路径；open 直接走 ShellExecuteW，
// 不再经过 rundll32 的命令行/协议处理器，避免路径被解释成 URL 或额外参数。

import (
	"errors"
	"os/exec"

	"golang.org/x/sys/windows"
)

func openPathDefault(path string, reveal bool) error {
	if path == "" {
		return errors.New("empty-path")
	}
	if reveal {
		// #nosec G204 —— 参数是已判定过的绝对路径，不经 shell。
		return exec.Command("explorer.exe", "/select,"+path).Start()
	}
	target, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	operation, _ := windows.UTF16PtrFromString("open")
	return windows.ShellExecute(0, operation, target, nil, nil, windows.SW_SHOWNORMAL)
}
