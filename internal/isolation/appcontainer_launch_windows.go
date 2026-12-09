//go:build windows

package isolation

import (
	"errors"
	"fmt"
	"io"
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
	// PROC_THREAD_ATTRIBUTE_SECURITY_CAPABILITIES = ProcThreadAttributeValue(2, FALSE, TRUE, FALSE)
	//                                            = 2 | PROC_THREAD_ATTRIBUTE_INPUT(0x20000) = 0x00020002
	//
	// **偏离源实现**：win_launch.py:34 写的是 0x0002_0009，那是错的。
	// 用错的值 UpdateProcThreadAttribute 会接受（它只校验低位编号），但
	// CreateProcessW 随后会返回 ERROR_ENVVAR_NOT_FOUND(203)——一个和环境变量
	// 毫无关系的误导性错误。可以推断 Python 的 AppContainer 启动路径从未跑通过。
	procThreadAttributeSecurityCapabilities = 0x00020002
)

// securityCapabilities 对应 SDK 的 SECURITY_CAPABILITIES。
//
// AppContainerSid 用 *windows.SID 而不是 uintptr：用 uintptr 时 GC 看不到这个引用，
// sid 可能在 CreateProcessW 执行前被回收（与 desktop_windows.go 里
// SECURITY_ATTRIBUTES 踩的是同一个坑）。
type securityCapabilities struct {
	AppContainerSid *windows.SID
	Capabilities    uintptr
	CapabilityCount uint32
	Reserved        uint32
}

// startupInfoEx 对应 SDK 的 STARTUPINFOEXW。
type startupInfoEx struct {
	StartupInfo   windows.StartupInfo
	AttributeList uintptr
}

var (
	kernel32                              = windows.NewLazySystemDLL("kernel32.dll")
	procInitializeProcThreadAttributeList = kernel32.NewProc("InitializeProcThreadAttributeList")
	procUpdateProcThreadAttribute         = kernel32.NewProc("UpdateProcThreadAttribute")
	procDeleteProcThreadAttributeList     = kernel32.NewProc("DeleteProcThreadAttributeList")
)

// attributeList 持有一条已初始化的进程线程属性列表及其保活引用。
type attributeList struct {
	// buffer 必须活着：UpdateProcThreadAttribute 把 securityCapabilities 的地址
	// 写进了列表里，buffer 被回收后 CreateProcessW 会读到野指针。
	buffer []byte
	sid    *windows.SID
}

// makeAttributeList 构造带 SECURITY_CAPABILITIES 的属性列表。
//
// 对应 win_launch.py:643 的 _make_attribute_list。两趟初始化是第一趟拿大小、
// 第二趟真正初始化——Win32 的属性列表 API 都长这样。
func makeAttributeList(sidString string) (*attributeList, error) {
	sid, err := windows.StringToSid(sidString)
	if err != nil {
		return nil, fmt.Errorf("isolation: 解析 AppContainer SID %q: %w", sidString, err)
	}

	var size uintptr
	// 第一趟：故意传 nil 让 API 返回所需大小（返回错误是预期的）。
	_, _, _ = procInitializeProcThreadAttributeList.Call(0, 1, 0, uintptr(unsafe.Pointer(&size)))
	if size == 0 {
		return nil, errors.New("isolation: InitializeProcThreadAttributeList 未给出缓冲区大小")
	}

	buffer := make([]byte, size)
	listPtr := uintptr(unsafe.Pointer(&buffer[0]))
	ok, _, callErr := procInitializeProcThreadAttributeList.Call(
		listPtr, 1, 0, uintptr(unsafe.Pointer(&size)),
	)
	if ok == 0 {
		return nil, fmt.Errorf("isolation: InitializeProcThreadAttributeList: %w", callErr)
	}

	caps := securityCapabilities{AppContainerSid: sid}
	ok, _, callErr = procUpdateProcThreadAttribute.Call(
		listPtr,
		0,
		procThreadAttributeSecurityCapabilities,
		uintptr(unsafe.Pointer(&caps)),
		unsafe.Sizeof(caps),
		0,
		0,
	)
	if ok == 0 {
		_, _, _ = procDeleteProcThreadAttributeList.Call(listPtr)
		return nil, fmt.Errorf("isolation: UpdateProcThreadAttribute: %w", callErr)
	}

	return &attributeList{buffer: buffer, sid: sid}, nil
}

// list 返回属性列表指针（0 表示未初始化）。
func (a *attributeList) list() uintptr {
	if a == nil || len(a.buffer) == 0 {
		return 0
	}
	return uintptr(unsafe.Pointer(&a.buffer[0]))
}

// close 释放属性列表。
func (a *attributeList) close() {
	if a == nil || len(a.buffer) == 0 {
		return
	}
	_, _, _ = procDeleteProcThreadAttributeList.Call(a.list())
	a.buffer = nil
}

// AppContainerLaunchOptions 是 AppContainer 启动的参数。
type AppContainerLaunchOptions struct {
	Argv      []string
	Cwd       string
	Env       map[string]string
	WithStdin bool
}

// LaunchAppContainer 在 AppContainer 里启动进程并等它结束。
//
// 对应 win_launch.py:783 的 launch_appcontainer。
//
// 与 LaunchRestricted 的关键差异：这里用 CreateProcessW + 属性列表，
// **不用**受限令牌。AppContainer 的隔离由容器的 SID 与能力集提供，
// 进程拿的是普通令牌但被内核限制在容器视图里。
//
// **已知阻塞（2026-12-09 实测）**：`EXTENDED_STARTUPINFO_PRESENT` 在这个环境的
// CreateProcess 上返回 ERROR_INVALID_PARAMETER(87)。已排除的可能：
//   - 结构体布局：StartupInfo=104 / startupInfoEx=112 / AttributeList 偏移 104，全部正确
//   - cb 字段：112（= sizeof(STARTUPINFOEX)）
//   - 标志冲突：EXT / EXT+UNICODE / EXT+NOWINDOW / 三者全开，**全部失败**
//   - 环境块：env=nil 与最小 env 都失败，与错误码的字面意思（ENVVAR_NOT_FOUND）无关
//   - 属性列表本身：UpdateProcThreadAttribute 返回成功
//
// 对照实验说明问题定位到 EXTENDED 标志本身：
//   - 无属性列表 + 无 EXTENDED → 成功
//   - 有属性列表 + 无 EXTENDED → "成功"（但 CreateProcess 忽略了属性列表，
//     进程实际不受容器限制——这个成功是假的）
//   - 有属性列表 + EXTENDED → 失败
//
// 下一步要验证的方向：syscall 层直接调 kernel32（绕过 x/sys 的 CreateProcess 封装），
// 或用 CreateProcessAsUser/WithTokenW 代替 CreateProcess。
// 在这条打通之前，AppContainer 档位不可用，ResolveLevel 会把 container 降级成 none。
func LaunchAppContainer(opts AppContainerLaunchOptions) LaunchResult {
	if len(opts.Argv) == 0 {
		return LaunchResult{SpawnError: "empty argv"}
	}

	name := AppContainerName("default")
	sid, err := EnsureAppContainer(name)
	if err != nil {
		return LaunchResult{SpawnError: fmt.Sprintf("AppContainer profile 创建失败: %v", err)}
	}
	if err := GrantAppContainerPath(sid, opts.Cwd, true); err != nil {
		return LaunchResult{SpawnError: fmt.Sprintf("工作区授权给容器 SID 失败: %v", err)}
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

	startup := startupInfoEx{
		StartupInfo: windows.StartupInfo{
			Cb:        uint32(unsafe.Sizeof(startupInfoEx{})),
			Flags:     startfUseStdHandles,
			StdInput:  inR,
			StdOutput: outW,
			StdErr:    errW,
		},
		AttributeList: list.list(),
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

	_ = windows.CloseHandle(outW)
	outW = 0
	_ = windows.CloseHandle(errW)
	errW = 0

	var wg sync.WaitGroup
	var stdout, stderr string
	wg.Add(2)
	go func() { defer wg.Done(); stdout = drainPipe(outR, 1_000_000) }()
	go func() { defer wg.Done(); stderr = drainPipe(errR, 1_000_000) }()

	_, waitErr := windows.WaitForSingleObject(procInfo.Process, infinite)
	wg.Wait()
	if waitErr != nil {
		return LaunchResult{SpawnError: fmt.Sprintf("isolation: WaitForSingleObject: %v", waitErr)}
	}

	var code uint32
	if err := windows.GetExitCodeProcess(procInfo.Process, &code); err != nil {
		return LaunchResult{SpawnError: fmt.Sprintf("isolation: GetExitCodeProcess: %v", err)}
	}
	exit := int(code)
	return LaunchResult{ExitCode: &exit, Stdout: stdout, Stderr: stderr}
}

// drainToText 是 drainPipe 的字符串包装（保持与受限路径同样的截断语义）。
func drainToText(handle windows.Handle, limit int) string {
	file := os.NewFile(uintptr(handle), "pipe")
	if file == nil {
		return ""
	}
	defer func() { _ = file.Close() }()

	var builder strings.Builder
	_, _ = io.Copy(&builder, io.LimitReader(file, int64(limit)))
	return builder.String()
}
