//go:build !windows

// autolock_other.go：非 Windows 没有输入桌面/开机计时这套语义，
// 自动锁定探测不支持（Start 返回 false），也就不会推半条事件。
package secure

type unsupportedSessionProbe struct{}

// newSessionProbe 返回平台默认的会话探测器（不支持）。
func newSessionProbe() sessionProbe { return unsupportedSessionProbe{} }

func (unsupportedSessionProbe) Supported() bool { return false }

func (unsupportedSessionProbe) Snapshot() (sessionSnapshot, error) {
	return sessionSnapshot{}, nil
}
