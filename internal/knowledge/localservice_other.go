//go:build !windows

package knowledge

// localservice_other.go：非 Windows 平台的进程控制。
//
// 只需要 kill 当前进程：pageindex-service 是单进程 uvicorn，
// 没有 reload / worker 子进程。

import "os/exec"

// hideChildWindow 在非 Windows 上没有意义。
func hideChildWindow(_ *exec.Cmd) {}

// killChildTree 杀掉子进程。
func killChildTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}
