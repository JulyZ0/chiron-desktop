//go:build !windows

package isolation

import "errors"

// ResourceLimits 对应 win.py 的 ResourceLimits。非 Windows 平台上这些限制无法施加，
// 但类型要存在，让调用方的代码保持平台无关（与源实现的 IS_WINDOWS 分支同形）。
type ResourceLimits struct {
	MemoryBytes     uint64
	CPUSeconds      uint32
	ActiveProcesses uint32
}

// DefaultLimits 与 Windows 侧保持同一组默认值。
func DefaultLimits() ResourceLimits {
	return ResourceLimits{
		MemoryBytes:     512 * 1024 * 1024,
		CPUSeconds:      60,
		ActiveProcesses: 16,
	}
}

// Job 在非 Windows 平台上没有对应物。
type Job struct{}

// OpenJob 在非 Windows 平台上直接失败：沙箱能力不存在时不应假装成功。
func OpenJob(ResourceLimits) (*Job, error) {
	return nil, ErrUnsupportedPlatform
}

func (j *Job) Assign(int) error { return ErrUnsupportedPlatform }
func (j *Job) Close() error     { return nil }
func (j *Job) Assigned() []int  { return nil }

// ErrUnsupportedPlatform 表示当前平台没有 Windows Job Object。
var ErrUnsupportedPlatform = errors.New("isolation: job objects are only available on Windows")

// ErrJobClosed 让跨平台代码能引用同一个错误值。
var ErrJobClosed = errors.New("isolation: job object already closed")
