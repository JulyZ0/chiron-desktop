//go:build windows

// Package execwin 统一决定「控制台子进程要不要显示窗口」。
//
// 桌面壳（cmd/chiron-desktop）是 windowsgui 子系统进程：它自己没有控制台。
// Windows 对这种进程拉起的**控制台子进程**（git、ssh-keyscan、rg、python、
// powershell……）会新建一个控制台窗口，所以每 spawn 一次就闪一个黑框 ——
// 时间线按钮一次点下去要跑好几趟 git，用户看到的就是「一堆终端窗口」。
//
// GUI 宿主下的正确写法是给子进程带 STARTF_USESHOWWINDOW(SW_HIDE) +
// CREATE_NO_WINDOW：
//
//	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: CREATE_NO_WINDOW}
//
// 子进程的 stdout/stderr 仍必须由调用方用管道/缓冲区收走（见各调用点），
// 隐藏窗口只是不显示，不会把输出接回宿主。
package execwin

import (
	"os/exec"
	"syscall"
)

// createNoWindow 是 Win32 的 CREATE_NO_WINDOW（winbase.h）。syscall 包没有导出它。
const createNoWindow = 0x08000000

// Hide 让 cmd 在 Windows 上不弹控制台窗口（等价 Node 的 windowsHide: true）。
//
// 返回同一个 cmd，方便 `cmd := execwin.Hide(exec.Command(...))` 这种写法。
// 只做「加标志」，不清空调用方已有的 SysProcAttr（例如 DETACHED_PROCESS）。
func Hide(cmd *exec.Cmd) *exec.Cmd {
	if cmd == nil {
		return nil
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow
	return cmd
}

// Hidden 报告 cmd 是否已经配置成「不显示控制台窗口」。测试与自检用。
func Hidden(cmd *exec.Cmd) bool {
	if cmd == nil || cmd.SysProcAttr == nil {
		return false
	}
	return cmd.SysProcAttr.HideWindow && cmd.SysProcAttr.CreationFlags&createNoWindow != 0
}
