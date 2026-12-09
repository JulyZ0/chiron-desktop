//go:build windows

package device

import (
	"os/exec"
	"syscall"
)

// hostWindows 供「只在 Windows 上有意义」的判定使用（可执行位、icacls、verbatim 路径）。
// 按 02-shell.md 通用规则，平台差异走构建标签，不在运行时 if。
const hostWindows = true

// hideConsoleWindow 对应 Node spawn 的 windowsHide:true：GUI 进程拉起 git 时不弹控制台。
func hideConsoleWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
}
