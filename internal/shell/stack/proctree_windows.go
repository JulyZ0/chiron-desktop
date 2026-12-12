package stack

// proctree_windows.go：Windows 下的进程终止与「打开文件」。

import (
	"context"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// killTimeout 对齐 defaults.cjs 的 CORE_KILL_TIMEOUT_MS。
const killTimeout = 2 * time.Second

// hideWindow 对齐 node spawn 的 windowsHide: true。
func hideWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
}

// terminateProcess 对齐 node 的 child.kill('SIGTERM')：Windows 上没有 SIGTERM，
// node 走的是 TerminateProcess，这里用 Kill 保持一致。
func terminateProcess(p *process) error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Process.Kill()
}

// killProcess 对齐 child.kill('SIGKILL')。
func killProcess(p *process) error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Process.Kill()
}

// killTree 对齐 proc-tree.cjs 的 win32 分支：taskkill /T /F /PID <pid>。
func killTree(p *process) bool { return killTreePID(p.pid()) }

// killTreePID 是只拿到 pid 时的树杀入口（components.killProcessTree 的等价物）。
func killTreePID(pid int) bool {
	if pid <= 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), killTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run() == nil
}

// openPath 对齐 electron shell.openPath：交给 ShellExecute 打开或安装。
//
// 不经过 `cmd /c start`：路径来自用户配置，经 cmd 重新解析会被 `&`、`|` 等
// 元字符注入。ShellExecuteW 直接接收路径，语义与 start 等价且无 shell 解析。
func openPath(path string) error {
	if path == "" {
		return syscall.EINVAL
	}
	target, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	operation, _ := windows.UTF16PtrFromString("open")
	return windows.ShellExecute(0, operation, target, nil, nil, windows.SW_SHOWNORMAL)
}
