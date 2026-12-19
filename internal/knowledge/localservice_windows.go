//go:build windows

package knowledge

// localservice_windows.go：本地知识库服务的 Windows 进程控制。
//
// 与 internal/shell/stack/proctree_windows.go 同语义：隐藏窗口 + taskkill /T /F。
// 不直接复用那个包——它会带进 Wails 依赖，而 internal/knowledge 要保持纯粹。

import (
	"context"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

// hideChildWindow 让子进程不出黑框（等价 node spawn 的 windowsHide: true）。
func hideChildWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
}

// killChildTree 树杀：pageindex-service 自己可能再拉子进程（uvicorn reload 等）。
func killChildTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	taskkill := exec.CommandContext(ctx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	taskkill.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := taskkill.Run(); err != nil {
		// taskkill 不可用时退回直接 Kill：至少不要留下孤儿进程。
		_ = cmd.Process.Kill()
	}
}
