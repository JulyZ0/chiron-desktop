//go:build windows

package isolation

import "golang.org/x/sys/windows"

// processAlive 判断进程是否还活着。
//
// 用 SYNCHRONIZE + 0 超时等待：句柄可打开且未 signaled 说明进程还在。
// 打开失败也当作「已退出」——父进程被杀后句柄不可得，这正是要检测的情形。
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(handle) }()

	event, err := windows.WaitForSingleObject(handle, 0)
	return err == nil && event == uint32(windows.WAIT_TIMEOUT)
}
