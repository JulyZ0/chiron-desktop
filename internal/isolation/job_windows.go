//go:build windows

package isolation

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 对应 python-engine/app/isolation/win.py 的 JOB_OBJECT_LIMIT_* 常量。
const (
	jobObjectLimitProcessTime             = 0x00000002
	jobObjectLimitActiveProcess           = 0x00000008
	jobObjectLimitProcessMemory           = 0x00000100
	jobObjectLimitJobMemory               = 0x00000200
	jobObjectLimitDieOnUnhandledException = 0x00000400
	jobObjectLimitKillOnJobClose          = 0x00002000

	jobObjectExtendedLimitInformation = 9
)

// ResourceLimits 对应 win.py 的 ResourceLimits：默认值与源实现逐字一致。
//
// 零值语义与源实现不同：源实现把 0 当作「不要这个限制」（`if self.memory_bytes:`），
// 这里用显式字段让调用方自己决定，避免"忘了填 = 没有限制"这种静默降级。
type ResourceLimits struct {
	MemoryBytes     uint64
	CPUSeconds      uint32
	ActiveProcesses uint32
}

// DefaultLimits 是 win.py 里 ResourceLimits 的默认值。
func DefaultLimits() ResourceLimits {
	return ResourceLimits{
		MemoryBytes:     512 * 1024 * 1024,
		CPUSeconds:      60,
		ActiveProcesses: 16,
	}
}

// ioCounters / jobBasicLimitInformation / jobExtendedLimitInformation 是
// JOBOBJECT_EXTENDED_LIMIT_INFORMATION 的 Go 版布局。
//
// 自己声明而不是用 x/sys 的同名结构：这几个字段顺序必须与 Windows SDK 完全一致，
// 自己写能把布局钉在眼前，也避免受 x/sys 版本变化影响。注释里标了源名字以便对照。
type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobBasicLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type jobExtendedLimitInformation struct {
	BasicLimitInformation jobBasicLimitInformation
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

// Job 是一个 Windows Job Object。
//
// 对应 win.py 的 JobObject。KILL_ON_JOB_CLOSE 是必须的：句柄一关，作业里的进程
// 全部被杀——这是沙箱「进程不许跑出去」的最后一道闸。
type Job struct {
	handle windows.Handle
	mu     sync.Mutex
	closed bool
	// assigned 记录已接纳的 pid，便于诊断（源实现同样保留这个列表）。
	assigned []int
}

// OpenJob 新建并配置一个作业对象。
func OpenJob(limits ResourceLimits) (*Job, error) {
	handle, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("isolation: CreateJobObject: %w", err)
	}

	info := jobExtendedLimitInformation{}
	flags := uint32(jobObjectLimitKillOnJobClose | jobObjectLimitDieOnUnhandledException)
	if limits.MemoryBytes > 0 {
		flags |= jobObjectLimitProcessMemory | jobObjectLimitJobMemory
		info.ProcessMemoryLimit = uintptr(limits.MemoryBytes)
		info.JobMemoryLimit = uintptr(limits.MemoryBytes)
	}
	if limits.CPUSeconds > 0 {
		flags |= jobObjectLimitProcessTime
		// 单位是 100ns：秒 × 10^7，与源实现一致。
		info.BasicLimitInformation.PerProcessUserTimeLimit = int64(limits.CPUSeconds) * 10_000_000
	}
	if limits.ActiveProcesses > 0 {
		flags |= jobObjectLimitActiveProcess
		info.BasicLimitInformation.ActiveProcessLimit = limits.ActiveProcesses
	}
	info.BasicLimitInformation.LimitFlags = flags

	if _, err := windows.SetInformationJobObject(
		handle,
		jobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(handle)
		return nil, fmt.Errorf("isolation: SetInformationJobObject: %w", err)
	}

	return &Job{handle: handle}, nil
}

// Assign 把已存在的进程收进作业。
//
// 需要 PROCESS_SET_QUOTA | PROCESS_TERMINATE 两个权限，与源实现一致。
func (j *Job) Assign(pid int) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed || j.handle == 0 {
		return ErrJobClosed
	}

	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("isolation: OpenProcess(%d): %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(proc) }()

	if err := windows.AssignProcessToJobObject(j.handle, proc); err != nil {
		return fmt.Errorf("isolation: AssignProcessToJobObject(%d): %w", pid, err)
	}
	j.assigned = append(j.assigned, pid)
	return nil
}

// Close 关闭句柄。因为设了 KILL_ON_JOB_CLOSE，这会连带杀掉作业里的所有进程。
//
// 幂等：重复调用返回 nil。
func (j *Job) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return nil
	}
	j.closed = true
	if j.handle == 0 {
		return nil
	}
	err := windows.CloseHandle(j.handle)
	j.handle = 0
	if err != nil {
		return fmt.Errorf("isolation: CloseHandle: %w", err)
	}
	return nil
}

// Assigned 返回已接纳的 pid 快照。
func (j *Job) Assigned() []int {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]int, len(j.assigned))
	copy(out, j.assigned)
	return out
}

// ErrJobClosed 表示作业已关闭。
var ErrJobClosed = errors.New("isolation: job object already closed")
