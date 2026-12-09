//go:build !windows

package isolation

import "syscall"

// processAlive 判断进程是否还活着（POSIX 用信号 0 探测）。
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
