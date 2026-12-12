//go:build windows

package stack

import (
	"context"
	"os"
	"testing"
	"time"
)

// 父进程崩溃时 Stop 不会执行；租约（KILL_ON_JOB_CLOSE）必须保证子进程退出。
func TestStartManagedInstallsKillOnCloseLease(t *testing.T) {
	comspec := os.Getenv("COMSPEC")
	if comspec == "" {
		t.Skip("COMSPEC 不可用")
	}

	proc, err := startManaged(context.Background(), "lease-test", comspec,
		[]string{"/c", "ping", "-n", "30", "127.0.0.1"}, nil, "")
	if err != nil {
		t.Fatalf("启动测试进程失败：%v", err)
	}
	if proc.lease == nil {
		t.Fatal("Windows 上应当挂上 kill-on-close 租约")
	}

	// 关闭作业句柄等价于父进程退出：作业内进程必须被杀。
	proc.closeLease()
	select {
	case <-proc.done:
	case <-time.After(5 * time.Second):
		_ = proc.cmd.Process.Kill()
		t.Fatal("关闭租约后子进程仍在运行")
	}
}
