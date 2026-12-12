//go:build windows

// autolock_windows.go 用两个 Win32 事实替代 powerMonitor：
//
//	OpenInputDesktop  —— 会话被锁时打不开输入桌面（ACCESS_DENIED）
//	GetTickCount64    —— 开机计时（不含睡眠），与墙钟差值即睡眠时长
//
// 两个调用都不需要消息循环，也就不需要伪造窗口句柄。
package secure

import (
	"syscall"
	"time"
)

const (
	desktopReadObjects   = 0x0001
	desktopSwitchDesktop = 0x0100
	errorAccessDenied    = 5
)

var (
	user32DLL            = syscall.NewLazyDLL("user32.dll")
	procOpenInputDesktop = user32DLL.NewProc("OpenInputDesktop")
	procCloseDesktop     = user32DLL.NewProc("CloseDesktop")
	kernel32ProcTick     = kernel32DLL.NewProc("GetTickCount64")
)

// winSessionProbe 是 sessionProbe 的 Windows 实现。
type winSessionProbe struct{}

// newSessionProbe 返回平台默认的会话探测器。
func newSessionProbe() sessionProbe { return winSessionProbe{} }

func (winSessionProbe) Supported() bool { return true }

func (winSessionProbe) Snapshot() (sessionSnapshot, error) {
	locked, known := inputDesktopLocked()
	var uptime uint64
	if value, _, _ := kernel32ProcTick.Call(); value != 0 {
		uptime = uint64(value)
	}
	return sessionSnapshot{
		Locked:       locked,
		LockedKnown:  known,
		UptimeMillis: uptime,
		Wall:         time.Now(),
	}, nil
}

// inputDesktopLocked 判断当前会话是否处于锁屏。
//
// 只有 ACCESS_DENIED 才当作「锁了」：其它失败（例如没有交互式桌面、
// 会话 0 里跑）语义不明确，报 unknown 让上层保持沉默，避免误锁。
func inputDesktopLocked() (locked bool, known bool) {
	handle, _, callErr := procOpenInputDesktop.Call(
		0,
		0,
		uintptr(desktopReadObjects|desktopSwitchDesktop),
	)
	if handle != 0 {
		_, _, _ = procCloseDesktop.Call(handle)
		return false, true
	}
	if errno, ok := callErr.(syscall.Errno); ok && errno == errorAccessDenied {
		return true, true
	}
	return false, false
}
