//go:build windows

package isolation

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 对应 win_launch.py 的创建标志与常量。
const (
	createUnicodeEnvironment = 0x00000400
	startfUseStdHandles      = 0x00000100
	createNoWindow           = 0x08000000
	createSuspended          = 0x00000004
	handleFlagInherit        = 0x00000001
	infinite                 = 0xFFFFFFFF
	stillActive              = 259
	errorAccessDenied        = 5
)

// LaunchRestricted 以受限令牌把进程起在独立桌面上。
//
// 对应 win_launch.py:327 的 launch_restricted，但**不含 helper 提权分支**——
// 那条路径（_via_helper，走一个已提权的助手进程）还没迁。非管理员身份下
// 这里会直接尝试本地启动，失败时错误信息会指向缺哪个特权。
//
// 沙箱的四道约束都在这里落地：
//   - 受限令牌（无特权 + 只读访问）
//   - 独立桌面（看不到用户桌面）
//   - 无窗口（CREATE_NO_WINDOW）
//   - 不继承调用方的标准句柄，只看得到我们给的管道
func LaunchRestricted(opts LaunchOptions) LaunchResult {
	if len(opts.Argv) == 0 {
		return LaunchResult{SpawnError: "empty argv"}
	}
	if opts.MaxOutput <= 0 {
		opts.MaxOutput = 1_000_000
	}
	if opts.TimeoutSeconds <= 0 {
		opts.TimeoutSeconds = 60
	}

	target := RestrictedTokenForCaller(opts.TargetPID, opts.ExpectCreationTime)
	if target.Token == nil || target.Token.Token == 0 {
		return LaunchResult{
			SpawnError:    "无法创建受限令牌",
			TokenTarget:   target.Source,
			DegradeReason: target.Reason,
		}
	}
	defer func() { _ = target.Close() }()

	meta := LaunchResult{
		TokenTarget:   target.Source,
		TokenUserSID:  target.UserSID,
		TokenElevated: target.Elevated,
		DegradeReason: target.Reason,
	}

	desktopExtra := ""
	if target.Source == "caller" {
		desktopExtra = target.UserSID
	}
	if err := EnsureDesktop(desktopExtra); err != nil {
		meta.SpawnError = fmt.Sprintf("独立桌面不可用：%v", err)
		return meta
	}

	if err := EnableLaunchPrivileges(); err != nil {
		meta.SpawnError = err.Error()
		return meta
	}

	// P1：low-IL 没有 AppContainer profile，写白名单靠给受限令牌的用户
	// SID 授权目录（与 AppContainer 共用 icacls 路径）。
	if err := grantLowILWriteDirs(meta.TokenUserSID, opts.AllowWrite); err != nil {
		meta.SpawnError = err.Error()
		return meta
	}

	result, err := spawnAsUser(opts, target, meta)
	if err != nil {
		meta.SpawnError = err.Error()
		return meta
	}
	return result
}

// grantLowILWriteDirs 给受限令牌的用户 SID 授权额外可写目录。
func grantLowILWriteDirs(sid string, dirs []string) error {
	for _, dir := range dirs {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		if msg := deniedSystemPath(dir); msg != "" {
			return errors.New("sandbox.denied_write: " + msg)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("创建写目录 %s 失败：%v", dir, err)
		}
		if err := GrantAppContainerPath(sid, dir, true); err != nil {
			return fmt.Errorf("写目录 %s 授权失败：%v", dir, err)
		}
	}
	return nil
}

// spawnAsUser 是真正的 CreateProcessAsUser 调用与收尾。
func spawnAsUser(opts LaunchOptions, target *TargetToken, meta LaunchResult) (LaunchResult, error) {
	sa := windows.SecurityAttributes{
		Length:        uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		InheritHandle: 1,
	}

	var outR, outW, errR, errW windows.Handle
	if err := windows.CreatePipe(&outR, &outW, &sa, 0); err != nil {
		return meta, fmt.Errorf("isolation: CreatePipe(stdout): %w", err)
	}
	defer func() { _ = windows.CloseHandle(outR) }()
	defer func() { _ = windows.CloseHandle(outW) }()

	if err := windows.CreatePipe(&errR, &errW, &sa, 0); err != nil {
		return meta, fmt.Errorf("isolation: CreatePipe(stderr): %w", err)
	}
	defer func() { _ = windows.CloseHandle(errR) }()
	defer func() { _ = windows.CloseHandle(errW) }()

	// 读端不许被继承：否则子进程会一直持有它，drain 永远等不到 EOF。
	if err := windows.SetHandleInformation(outR, handleFlagInherit, 0); err != nil {
		return meta, fmt.Errorf("isolation: SetHandleInformation(stdout read): %w", err)
	}
	if err := windows.SetHandleInformation(errR, handleFlagInherit, 0); err != nil {
		return meta, fmt.Errorf("isolation: SetHandleInformation(stderr read): %w", err)
	}

	desktop, err := windows.UTF16PtrFromString(`WinSta0\` + CurrentDesktopName())
	if err != nil {
		return meta, err
	}
	startup := windows.StartupInfo{
		Cb:        uint32(unsafe.Sizeof(windows.StartupInfo{})),
		Desktop:   desktop,
		Flags:     startfUseStdHandles,
		StdOutput: outW,
		StdErr:    errW,
	}

	commandLine, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(opts.Argv))
	if err != nil {
		return meta, fmt.Errorf("isolation: 命令行转 UTF16: %w", err)
	}
	cwdPtr, err := windows.UTF16PtrFromString(opts.Cwd)
	if err != nil {
		return meta, fmt.Errorf("isolation: cwd 转 UTF16: %w", err)
	}

	envBlock := BuildEnvBlock(opts.Env)
	// envBlock 必须在进程创建期间保持存活：CreateProcessAsUser 读的是这块内存。
	envPtr := (*uint16)(unsafe.Pointer(&envBlock[0]))

	var procInfo windows.ProcessInformation
	inherit := true
	flags := uint32(createUnicodeEnvironment | createNoWindow)
	if opts.Suspended {
		flags |= createSuspended
	}
	if err := windows.CreateProcessAsUser(
		target.Token.Token,
		nil,
		commandLine,
		&sa,
		nil,
		inherit,
		flags,
		envPtr,
		cwdPtr,
		&startup,
		&procInfo,
	); err != nil {
		return meta, errors.New(spawnErrorWithHint(err))
	}
	defer func() { _ = windows.CloseHandle(procInfo.Process) }()
	defer func() { _ = windows.CloseHandle(procInfo.Thread) }()

	meta.PID = int(procInfo.ProcessId)
	job := attachLaunchJob(meta.PID, opts.JobLimits, &meta)
	defer func() {
		if job != nil {
			_ = job.Close()
		}
	}()
	if opts.Suspended {
		if _, err := windows.ResumeThread(procInfo.Thread); err != nil {
			return meta, fmt.Errorf("isolation: ResumeThread: %w", err)
		}
	}

	// 核验子进程身份：受限 SID 只约束**写**访问，读权限与用户身份仍是原样。
	// 子进程若以管理员身份运行，这一点必须让调用方看到。
	if sid, elevated, idErr := ProcessIdentity(int(procInfo.ProcessId)); idErr == nil {
		if sid != "" {
			meta.TokenUserSID = sid
			meta.TokenElevated = elevated
		}
	}

	// 关掉写端，drain 才能等到 EOF。
	_ = windows.CloseHandle(outW)
	outW = 0
	_ = windows.CloseHandle(errW)
	errW = 0

	var wg sync.WaitGroup
	var stdout, stderr string
	wg.Add(2)
	go func() { defer wg.Done(); stdout = drainPipe(outR, opts.MaxOutput) }()
	go func() { defer wg.Done(); stderr = drainPipe(errR, opts.MaxOutput) }()

	waitMillis := uint32(infinite)
	if opts.TimeoutSeconds > 0 {
		waitMillis = uint32(opts.TimeoutSeconds * 1000)
	}
	event, waitErr := windows.WaitForSingleObject(procInfo.Process, waitMillis)
	wg.Wait()

	if waitErr != nil {
		return meta, fmt.Errorf("isolation: WaitForSingleObject: %w", waitErr)
	}
	meta.Stdout = stdout
	meta.Stderr = stderr

	// 超时：杀掉整个进程树并返回 124（与源实现一致，也与 coreutils timeout 的约定一致）。
	if event == uint32(windows.WAIT_TIMEOUT) {
		if job != nil {
			_ = job.Close()
		}
		_ = windows.TerminateProcess(procInfo.Process, 124)
		_, _ = windows.WaitForSingleObject(procInfo.Process, 5000)
		code := 124
		meta.ExitCode = &code
		return meta, nil
	}

	var code uint32
	if err := windows.GetExitCodeProcess(procInfo.Process, &code); err != nil {
		return meta, fmt.Errorf("isolation: GetExitCodeProcess: %w", err)
	}
	exit := int(code)
	meta.ExitCode = &exit
	return meta, nil
}

// attachLaunchJob 把刚启动的进程挂进 Job Object。
//
// 返回 nil 表示 Job 不可用：调用方仍能跑，但进程树回收与资源上限失效，
// 必须把原因写进 DegradeReason 让上层显示。Job 可用时由调用方 defer Close，
// KILL_ON_JOB_CLOSE 负责收尾整棵树。
func attachLaunchJob(pid int, limits *ResourceLimits, meta *LaunchResult) *Job {
	if limits == nil || pid <= 0 {
		return nil
	}
	job := AttachJob(pid, *limits)
	if job == nil {
		meta.DegradeReason = joinReason(meta.DegradeReason, "job object 不可用，进程树回收与资源限制未生效")
	}
	return job
}

func joinReason(existing, extra string) string {
	if existing == "" {
		return extra
	}
	return existing + "; " + extra
}

// drainPipe 读完一端管道，最多保留 maxOutput 字节。
func drainPipe(handle windows.Handle, maxOutput int) string {
	file := os.NewFile(uintptr(handle), "pipe")
	if file == nil {
		return ""
	}
	defer func() { _ = file.Close() }()

	var builder strings.Builder
	_, _ = io.Copy(&builder, io.LimitReader(file, int64(maxOutput)))
	return builder.String()
}

// spawnErrorWithHint 给 CreateProcessAsUser 的失败补充可执行的诊断。
//
// 对应 win_launch.py:472。err=5 几乎总是「特权持有但未启用」或被安全软件拦截，
// 直接报 err=5 会让人往错误方向查。
func spawnErrorWithHint(err error) string {
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return "CreateProcessAsUser 失败 err=5（拒绝访问）——通常是当前进程令牌未**启用** " +
			"SeAssignPrimaryTokenPrivilege / SeIncreaseQuotaPrivilege（持有 ≠ 启用），" +
			"或被安全软件拦截了提权建进程"
	}
	return fmt.Sprintf("CreateProcessAsUser 失败：%v", err)
}

// LaunchPrivileges 是以调用方身份创建进程所需的两个特权。
// 对应 win_token.py:50 的 LAUNCH_PRIVILEGES。
var LaunchPrivileges = []string{
	"SeAssignPrimaryTokenPrivilege",
	"SeIncreaseQuotaPrivilege",
}

// BuildEnvBlock 把环境变量拍成 CreateProcessAsUser 要的 UTF-16LE 块。
//
// 对应 win_launch.py:318。三条规则必须与源实现一致：
//   - 键按大写去重（Windows 环境变量不区分大小写，重复键会让子进程读到哪个不确定）
//   - 按大写键排序（顺序稳定，便于比对两次启动）
//   - 以双 null 结尾（单 null 分隔，双 null 表示结束）
func BuildEnvBlock(env map[string]string) []byte {
	seen := make(map[string]string, len(env))
	for key, value := range env {
		seen[strings.ToUpper(key)] = key + "=" + value
	}
	keys := make([]string, 0, len(seen))
	for key := range seen {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var builder strings.Builder
	for i, key := range keys {
		if i > 0 {
			builder.WriteByte(0)
		}
		builder.WriteString(seen[key])
	}
	builder.WriteByte(0)
	builder.WriteByte(0)

	encoded := utf16.Encode([]rune(builder.String()))
	out := make([]byte, len(encoded)*2)
	for i, unit := range encoded {
		out[i*2] = byte(unit)
		out[i*2+1] = byte(unit >> 8)
	}
	return out
}

// EnableLaunchPrivileges 启用 CreateProcessAsUser 需要的两个特权。
//
// 对应 win_token.py:149 的 enable_launch_privileges。
//
// 「持有特权」≠「已启用」：令牌里有这个特权不代表调用时生效，必须显式
// AdjustTokenPrivileges。ERROR_NOT_ALL_ASSIGNED 表示令牌里根本没有该特权
// （进程未提权，或被安全策略移除），这时必须 fail-closed——半启用状态下
// CreateProcessAsUser 会返回 err=5，症状比直接报「特权不可用」难查得多。
func EnableLaunchPrivileges() error {
	proc := windows.CurrentProcess()
	var token windows.Token
	if err := windows.OpenProcessToken(
		proc,
		windows.TOKEN_QUERY|windows.TOKEN_ADJUST_PRIVILEGES,
		&token,
	); err != nil {
		return fmt.Errorf("isolation: OpenProcessToken（无法调整特权）: %w", err)
	}
	defer func() { _ = token.Close() }()

	var failed []string
	for _, name := range LaunchPrivileges {
		if err := enablePrivilege(token, name); err != nil {
			failed = append(failed, err.Error())
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("isolation: 受限启动所需特权未能启用：%s", strings.Join(failed, "；"))
	}
	return nil
}

func enablePrivilege(token windows.Token, name string) error {
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	var luid windows.LUID
	if err := windows.LookupPrivilegeValue(nil, namePtr, &luid); err != nil {
		return fmt.Errorf("LookupPrivilegeValue(%s): %w（本机安全策略里没有该特权）", name, err)
	}

	state := windows.Tokenprivileges{
		PrivilegeCount: 1,
		Privileges: [1]windows.LUIDAndAttributes{{
			Luid:       luid,
			Attributes: windows.SE_PRIVILEGE_ENABLED,
		}},
	}
	if err := windows.AdjustTokenPrivileges(token, false, &state, 0, nil, nil); err != nil {
		return fmt.Errorf("AdjustTokenPrivileges(%s): %w", name, err)
	}
	// AdjustTokenPrivileges 在 ERROR_NOT_ALL_ASSIGNED 时**返回成功**（r0=1），
	// 那个错误只出现在 GetLastError 里，x/sys 不会把它变成 error。
	// 所以必须回头查令牌，确认特权真的变成了 enabled——否则这里就是 fail-open：
	// 报「启用成功」而实际没有，直到 CreateProcessAsUser 返回 err=5 才暴露，
	// 而且那时错误信息会指向「被安全软件拦截」这类方向。
	enabled, err := privilegeEnabled(token, luid)
	if err != nil {
		return fmt.Errorf("核验 %s 是否启用失败：%w", name, err)
	}
	if !enabled {
		return fmt.Errorf("%s 未生效：当前进程令牌不含该特权（引擎/助手未提权，或被安全策略移除）", name)
	}
	return nil
}

// privilegeEnabled 查令牌里某特权的实际状态。
func privilegeEnabled(token windows.Token, luid windows.LUID) (bool, error) {
	var need uint32
	err := windows.GetTokenInformation(token, windows.TokenPrivileges, nil, 0, &need)
	if err != nil && !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
		return false, fmt.Errorf("GetTokenInformation(长度探测): %w", err)
	}
	if need == 0 {
		return false, errors.New("令牌没有特权信息")
	}
	buf := make([]byte, need)
	if err := windows.GetTokenInformation(token, windows.TokenPrivileges, &buf[0], need, &need); err != nil {
		return false, fmt.Errorf("GetTokenInformation(TokenPrivileges): %w", err)
	}

	count := *(*uint32)(unsafe.Pointer(&buf[0]))
	if count == 0 {
		return false, nil
	}
	// 数组起点：64 位下 PrivilegeCount 之后有 4 字节对齐填充。
	offset := unsafe.Offsetof(struct {
		count uint32
		privs windows.LUIDAndAttributes
	}{}.privs)
	privs := unsafe.Slice((*windows.LUIDAndAttributes)(unsafe.Pointer(&buf[offset])), count)
	for _, p := range privs {
		if p.Luid == luid {
			return p.Attributes&windows.SE_PRIVILEGE_ENABLED != 0, nil
		}
	}
	return false, nil
}
