//go:build windows

package tools

import (
	"os/exec"
	"sync"
	"syscall"
	"unsafe"
)

const (
	cuaCreateNoWindow                    = 0x08000000
	cuaJobObjectExtendedLimitInformation = 9
	cuaJobObjectLimitKillOnJobClose      = 0x2000
	cuaProcessAllAccess                  = 0x1F0FFF
	cuaErrorAlreadyExists                = 183
)

var (
	cuaKernel32                  = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW         = cuaKernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = cuaKernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = cuaKernel32.NewProc("AssignProcessToJobObject")
	procOpenProcess              = cuaKernel32.NewProc("OpenProcess")
	procCloseHandle              = cuaKernel32.NewProc("CloseHandle")
	procCreateMutexW             = cuaKernel32.NewProc("CreateMutexW")
)

type cuaJobBasicLimitInformation struct {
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

type cuaIOCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type cuaJobExtendedLimitInformation struct {
	BasicLimitInformation cuaJobBasicLimitInformation
	IoInfo                cuaIOCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

// hideCuaWindow 让驱动不弹出控制台窗口。
func hideCuaWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: cuaCreateNoWindow,
	}
}

// assignCuaJobObject 把驱动进程放进 KillOnJobClose 的 Job Object。
//
// 驱动会派生子进程（无障碍/输入注入）。只 Kill 父进程会留下孤儿，
// 关闭 Job 句柄才能保证整棵进程树一起回收。
func assignCuaJobObject(cmd *exec.Cmd) uintptr {
	if cmd.Process == nil {
		return 0
	}
	job, _, _ := procCreateJobObjectW.Call(0, 0)
	if job == 0 {
		return 0
	}
	info := cuaJobExtendedLimitInformation{}
	info.BasicLimitInformation.LimitFlags = cuaJobObjectLimitKillOnJobClose
	_, _, _ = procSetInformationJobObject.Call(
		job,
		cuaJobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
	)
	handle, _, _ := procOpenProcess.Call(cuaProcessAllAccess, 0, uintptr(cmd.Process.Pid))
	if handle == 0 {
		_, _, _ = procCloseHandle.Call(job)
		return 0
	}
	defer func() { _, _, _ = procCloseHandle.Call(handle) }()
	if ok, _, _ := procAssignProcessToJobObject.Call(job, handle); ok == 0 {
		_, _, _ = procCloseHandle.Call(job)
		return 0
	}
	return job
}

func closeCuaJobObject(job uintptr) {
	if job != 0 {
		_, _, _ = procCloseHandle.Call(job)
	}
}

var (
	cuaSingleMu    sync.Mutex
	cuaSingleTried bool
	cuaSingleOK    bool
)

// acquireCuaSingleInstance 用会话级命名互斥体保证一个桌面会话只有一个驱动。
//
// Local\ 而不是 Global\：桌面输入本来就是按登录会话隔离的，
// Global 需要额外权限，且会让不同用户互相阻塞。
func acquireCuaSingleInstance() bool {
	cuaSingleMu.Lock()
	defer cuaSingleMu.Unlock()
	if cuaSingleTried {
		return cuaSingleOK
	}
	cuaSingleTried = true
	name, err := syscall.UTF16PtrFromString(`Local\ChironCuaDriver`)
	if err != nil {
		return false
	}
	handle, _, callErr := procCreateMutexW.Call(0, 1, uintptr(unsafe.Pointer(name)))
	if handle == 0 {
		return false
	}
	if errno, ok := callErr.(syscall.Errno); ok && errno == cuaErrorAlreadyExists {
		_, _, _ = procCloseHandle.Call(handle)
		return false
	}
	cuaSingleOK = true
	return true
}
