//go:build !windows

package stack

// proctree_other.go：非 Windows 的进程终止与「打开文件」。
// 对应 proc-tree.cjs 的 `process.kill(-pid, 'SIGKILL')` 分支与 killOptions() 的 detached: true。

import (
	"os/exec"
	"syscall"
)

// hideWindow 在非 Windows 上没有对应概念。
func hideWindow(cmd *exec.Cmd) {}

func terminateProcess(p *process) error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Process.Signal(syscall.SIGTERM)
}

func killProcess(p *process) error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Process.Kill()
}

// killTree 对齐 proc-tree.cjs 的 posix 分支：先杀进程组，再杀进程本身。
func killTree(p *process) bool {
	pid := p.pid()
	if pid <= 0 {
		return false
	}
	acted := killTreePID(pid)
	if err := killProcess(p); err == nil {
		acted = true
	}
	return acted
}

// killTreePID 只拿到 pid 时的树杀入口（这条分支没有进程句柄可用）。
func killTreePID(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(-pid, syscall.SIGKILL) == nil
}

func openPath(path string) error {
	return exec.Command("xdg-open", path).Start()
}
