//go:build windows

package isolation

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// AppContainer 启动相关的常量。
const (
	// EXTENDED_STARTUPINFO_PRESENT：表示传的是 STARTUPINFOEX 而不是 STARTUPINFO。
	extendedStartupInfoPresent = 0x00080000
	// PROC_THREAD_ATTRIBUTE_SECURITY_CAPABILITIES =
	//     ProcThreadAttributeValue(9, FALSE, TRUE, FALSE)
	//   = 9 | PROC_THREAD_ATTRIBUTE_INPUT(0x20000) = 0x00020009
	//
	// 这个值以 Windows SDK 的 winnt.h 为准：ProcThreadAttributeSecurityCapabilities = 9。
	// 之前写成 0x00020002（number=2，对应 PARENT_PROCESS），UpdateProcThreadAttribute
	// 只校验低位编号所以不会报错，但 CreateProcessW 会把 SECURITY_CAPABILITIES
	// 当成父进程句柄解释，在 EXTENDED_STARTUPINFO_PRESENT 下稳定返回
	// ERROR_INVALID_PARAMETER(87)。这是 AppContainer 一直起不来的真正原因。
	procThreadAttributeSecurityCapabilities = 0x00020009
)

// securityCapabilities 对应 SDK 的 SECURITY_CAPABILITIES。
//
// AppContainerSid 用 *windows.SID 而不是 uintptr：用 uintptr 时 GC 看不到这个引用。
type securityCapabilities struct {
	AppContainerSid *windows.SID
	Capabilities    uintptr
	CapabilityCount uint32
	Reserved        uint32
}

// attributeList 持有一条已初始化的进程线程属性列表。
//
// 用 x/sys 的 ProcThreadAttributeListContainer 而不是自己管缓冲区：
// 它内部用 `pointers` 切片**显式保活** Update 传进来的 value 指针。
//
// 这一点是整条路径的关键。自己写时踩过：securityCapabilities 是 makeAttributeList
// 的栈上局部变量，UpdateProcThreadAttribute 把它的地址写进列表，函数一返回栈帧
// 回收，CreateProcessW 读到的是野指针——而且不报错，只是行为诡异。
type attributeList struct {
	container *windows.ProcThreadAttributeListContainer
	// caps 必须由本结构体持有，不能是局部变量（见上面注释）。
	caps securityCapabilities
}

// makeAttributeList 构造带 SECURITY_CAPABILITIES 的属性列表。
//
// 对应 win_launch.py:643 的 _make_attribute_list。
func makeAttributeList(sidString string) (*attributeList, error) {
	sid, err := windows.StringToSid(sidString)
	if err != nil {
		return nil, fmt.Errorf("isolation: 解析 AppContainer SID %q: %w", sidString, err)
	}

	al := &attributeList{caps: securityCapabilities{AppContainerSid: sid}}

	container, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, fmt.Errorf("isolation: NewProcThreadAttributeList: %w", err)
	}
	al.container = container

	// 传 &al.caps（堆上，由 al 持有），不是局部变量。
	if err := container.Update(
		procThreadAttributeSecurityCapabilities,
		unsafe.Pointer(&al.caps),
		unsafe.Sizeof(al.caps),
	); err != nil {
		container.Delete()
		al.container = nil
		return nil, fmt.Errorf("isolation: UpdateProcThreadAttribute: %w", err)
	}

	return al, nil
}

// list 返回可直接塞进 StartupInfoEx 的列表指针。
func (a *attributeList) list() *windows.ProcThreadAttributeList {
	if a == nil || a.container == nil {
		return nil
	}
	return a.container.List()
}

// close 释放属性列表。
func (a *attributeList) close() {
	if a == nil || a.container == nil {
		return
	}
	a.container.Delete()
	a.container = nil
}

// AppContainerLaunchOptions 是 AppContainer 启动的参数。
type AppContainerLaunchOptions struct {
	Argv      []string
	Cwd       string
	Env       map[string]string
	WithStdin bool
	// TimeoutSeconds 超时后关闭 Job（杀整棵树）并返回 124；0 表示不限。
	TimeoutSeconds float64
	// JobLimits 非空时把容器进程树挂进 Job Object。
	JobLimits *ResourceLimits
	// Suspended 先挂起启动，挂完 Job 再恢复，避免竞态。
	Suspended bool
	// MaxOutput 是 stdout/stderr 各自的上限字节数，<=0 时用 1MB。
	MaxOutput int
	// AllowWrite 是额外的可写目录；会先创建再授权给容器 SID。
	AllowWrite []string
}

// containerEnvDefaults 是 AppContainer 启动所必需的环境变量。
//
// CreateProcessW 在 AppContainer 下会用这些变量初始化容器进程的环境；
// 缺任何一个都可能返回 ERROR_ENVVAR_NOT_FOUND(203)。只补调用方没给的键，
// 不复制整份 os.Environ()——避免把 CHIRON_* 之类的密钥带进容器。
var containerEnvDefaults = []string{
	"SystemRoot", "WINDIR", "PATH", "PATHEXT", "TEMP", "TMP",
	"USERPROFILE", "APPDATA", "LOCALAPPDATA", "HOMEDRIVE", "HOMEPATH", "COMSPEC",
}

// ensureContainerEnv 补齐 AppContainer 必需的环境变量。
//
// 只补缺失项，调用方显式给的值优先；键名按 Windows 语义忽略大小写。
func ensureContainerEnv(env map[string]string) map[string]string {
	out := make(map[string]string, len(env)+len(containerEnvDefaults))
	present := make(map[string]struct{}, len(env))
	for key, value := range env {
		out[key] = value
		present[strings.ToUpper(key)] = struct{}{}
	}
	for _, key := range containerEnvDefaults {
		if _, ok := present[strings.ToUpper(key)]; ok {
			continue
		}
		if value := os.Getenv(key); value != "" {
			out[key] = value
		}
	}
	return out
}

// LaunchAppContainer 在 AppContainer 里启动进程并等它结束。
//
// 对应 win_launch.py:783 的 launch_appcontainer。
//
// 与 LaunchRestricted 的关键差异：这里用 CreateProcessW + 属性列表，
// **不用**受限令牌。AppContainer 的隔离由容器的 SID 与能力集提供，
// 进程拿的是普通令牌但被内核限制在容器视图里。
//
// **已知阻塞（2026-12-09）**：CreateProcessW 在 EXTENDED_STARTUPINFO_PRESENT 下
// 稳定返回 ERROR_INVALID_PARAMETER(87)。已系统性排除的七项：
//  1. 结构体布局：StartupInfo=104 / StartupInfoEx=112 / AttributeList 偏移 104
//  2. cb 字段：112 = sizeof(STARTUPINFOEX)
//  3. 标志组合：EXT / EXT+UNICODE / EXT+NOWINDOW / 三者全开，全部失败
//  4. 环境块：env=nil 与最小 env 都失败（最初的 ENVVAR_NOT_FOUND 是常量错值导致的误导）
//  5. 属性列表构造：自写缓冲区与 x/sys 的 ProcThreadAttributeListContainer 都试过
//  6. 命令行缓冲区：只读 UTF16PtrFromString 与可写 UTF16FromString 都失败
//  7. 嵌入字段指针：&startup.StartupInfo 与 unsafe.Pointer(&startup) 都失败
//
// 对照实验把问题锁在 EXTENDED 标志本身：
//
//	无属性列表+无 EXTENDED   → 成功
//	有属性列表+无 EXTENDED   → "成功"但 CreateProcess 忽略了属性列表（假成功，
//	                           进程实际不受容器限制——比直接失败危险）
//	有属性列表+EXTENDED      → 失败
//
// 下一步方向：syscall 直调 kernel32（绕过 x/sys 封装）、CreateProcessAsUser/WithTokenW、
// 或验证本机 AppContainer profile 是否真的可用（容器 SID 建得出来但未必注册完整）。
// 打通前 container 档位不可用，ResolveLevel 会把它降级成 none。
func LaunchAppContainer(opts AppContainerLaunchOptions) LaunchResult {
	if len(opts.Argv) == 0 {
		return LaunchResult{SpawnError: "empty argv"}
	}
	if strings.TrimSpace(opts.Cwd) == "" {
		return LaunchResult{SpawnError: "empty cwd"}
	}
	opts.Env = ensureContainerEnv(opts.Env)

	name := AppContainerName("default")
	sid, err := EnsureAppContainer(name)
	if err != nil {
		return LaunchResult{SpawnError: fmt.Sprintf("AppContainer profile 创建失败: %v", err)}
	}
	if err := GrantAppContainerPath(sid, opts.Cwd, true); err != nil {
		return LaunchResult{SpawnError: fmt.Sprintf("工作区授权给容器 SID 失败: %v", err)}
	}
	for _, dir := range opts.AllowWrite {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return LaunchResult{SpawnError: fmt.Sprintf("创建写目录 %s 失败: %v", dir, err)}
		}
		if err := GrantAppContainerPath(sid, dir, true); err != nil {
			return LaunchResult{SpawnError: fmt.Sprintf("写目录 %s 授权给容器 SID 失败: %v", dir, err)}
		}
	}

	list, err := makeAttributeList(sid)
	if err != nil {
		return LaunchResult{SpawnError: err.Error()}
	}
	defer list.close()

	return launchInContainer(opts, list)
}

// launchInContainer 是真正的 CreateProcessW 调用与收尾。
func launchInContainer(opts AppContainerLaunchOptions, list *attributeList) LaunchResult {
	sa := windows.SecurityAttributes{
		Length:        uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		InheritHandle: 1,
	}

	var outR, outW, errR, errW windows.Handle
	if err := windows.CreatePipe(&outR, &outW, &sa, 0); err != nil {
		return LaunchResult{SpawnError: fmt.Sprintf("isolation: CreatePipe(stdout): %v", err)}
	}
	defer func() { _ = windows.CloseHandle(outR) }()
	defer func() { _ = windows.CloseHandle(outW) }()

	if err := windows.CreatePipe(&errR, &errW, &sa, 0); err != nil {
		return LaunchResult{SpawnError: fmt.Sprintf("isolation: CreatePipe(stderr): %v", err)}
	}
	defer func() { _ = windows.CloseHandle(errR) }()
	defer func() { _ = windows.CloseHandle(errW) }()

	var inR windows.Handle
	if opts.WithStdin {
		var inW windows.Handle
		if err := windows.CreatePipe(&inR, &inW, &sa, 0); err != nil {
			return LaunchResult{SpawnError: fmt.Sprintf("isolation: CreatePipe(stdin): %v", err)}
		}
		defer func() { _ = windows.CloseHandle(inR) }()
		defer func() { _ = windows.CloseHandle(inW) }()
	}

	// 读端不许继承：否则子进程一直持有它，drain 等不到 EOF。
	_ = windows.SetHandleInformation(outR, handleFlagInherit, 0)
	_ = windows.SetHandleInformation(errR, handleFlagInherit, 0)
	if opts.WithStdin {
		_ = windows.SetHandleInformation(inR, handleFlagInherit, 0)
	}

	// 用 x/sys 的 StartupInfoEx：它的 ProcThreadAttributeList 字段是指针类型，
	// 与 SDK 的 STARTUPINFOEXW 布局一致（StartupInfo 104 + 指针 8 = 112）。
	startup := windows.StartupInfoEx{
		StartupInfo: windows.StartupInfo{
			Cb:        uint32(unsafe.Sizeof(windows.StartupInfoEx{})),
			Flags:     startfUseStdHandles,
			StdInput:  inR,
			StdOutput: outW,
			StdErr:    errW,
		},
		ProcThreadAttributeList: list.list(),
	}

	commandLine, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(opts.Argv))
	if err != nil {
		return LaunchResult{SpawnError: fmt.Sprintf("isolation: 命令行转 UTF16: %v", err)}
	}
	cwdPtr, err := windows.UTF16PtrFromString(opts.Cwd)
	if err != nil {
		return LaunchResult{SpawnError: fmt.Sprintf("isolation: cwd 转 UTF16: %v", err)}
	}

	envBlock := BuildEnvBlock(opts.Env)
	envPtr := (*uint16)(unsafe.Pointer(&envBlock[0]))

	var procInfo windows.ProcessInformation
	flags := uint32(extendedStartupInfoPresent | createUnicodeEnvironment | createNoWindow)
	if opts.Suspended {
		flags |= createSuspended
	}
	if err := windows.CreateProcess(
		nil,
		commandLine,
		&sa,
		nil,
		true,
		flags,
		envPtr,
		cwdPtr,
		(*windows.StartupInfo)(unsafe.Pointer(&startup)),
		&procInfo,
	); err != nil {
		return LaunchResult{SpawnError: fmt.Sprintf("isolation: CreateProcessW(AppContainer): %v", err)}
	}
	defer func() { _ = windows.CloseHandle(procInfo.Process) }()
	defer func() { _ = windows.CloseHandle(procInfo.Thread) }()

	meta := LaunchResult{PID: int(procInfo.ProcessId)}
	job := attachLaunchJob(meta.PID, opts.JobLimits, &meta)
	defer func() {
		if job != nil {
			_ = job.Close()
		}
	}()
	if opts.Suspended {
		if _, err := windows.ResumeThread(procInfo.Thread); err != nil {
			meta.SpawnError = fmt.Sprintf("isolation: ResumeThread: %v", err)
			return meta
		}
	}

	_ = windows.CloseHandle(outW)
	outW = 0
	_ = windows.CloseHandle(errW)
	errW = 0

	var wg sync.WaitGroup
	var stdout, stderr string
	maxOutput := opts.MaxOutput
	if maxOutput <= 0 {
		maxOutput = 1_000_000
	}
	wg.Add(2)
	go func() { defer wg.Done(); stdout = drainPipe(outR, maxOutput) }()
	go func() { defer wg.Done(); stderr = drainPipe(errR, maxOutput) }()

	waitMillis := uint32(infinite)
	if opts.TimeoutSeconds > 0 {
		waitMillis = uint32(opts.TimeoutSeconds * 1000)
	}
	event, waitErr := windows.WaitForSingleObject(procInfo.Process, waitMillis)
	wg.Wait()
	if waitErr != nil {
		meta.SpawnError = fmt.Sprintf("isolation: WaitForSingleObject: %v", waitErr)
		return meta
	}
	meta.Stdout = stdout
	meta.Stderr = stderr

	if event == uint32(windows.WAIT_TIMEOUT) {
		if job != nil {
			_ = job.Close()
		}
		_ = windows.TerminateProcess(procInfo.Process, 124)
		_, _ = windows.WaitForSingleObject(procInfo.Process, 5000)
		code := 124
		meta.ExitCode = &code
		return meta
	}

	var code uint32
	if err := windows.GetExitCodeProcess(procInfo.Process, &code); err != nil {
		meta.SpawnError = fmt.Sprintf("isolation: GetExitCodeProcess: %v", err)
		return meta
	}
	exit := int(code)
	meta.ExitCode = &exit
	return meta
}

// 确保用到的 unix 侧符号存在（占位，避免误删 os 导入）。
var _ = os.Getpid

// 保留 errors 供后续扩展。
var _ = errors.New
