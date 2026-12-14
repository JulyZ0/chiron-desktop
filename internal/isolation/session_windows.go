//go:build windows

package isolation

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// PersistentOutputCap 是会话累积输出的上限。对应 win_launch.py:1093 的 _PERSISTENT_OUTPUT_CAP。
//
// 4MiB：常驻会话会持续输出，不设上限的话一个 `while true; do echo; done` 就能吃光内存。
const PersistentOutputCap = 4 * 1024 * 1024

// SessionOptions 是常驻受限会话的参数。
type SessionOptions struct {
	Argv []string
	Cwd  string
	Env  map[string]string
}

// RestrictedSession 是一个常驻的受限进程。
//
// 对应 win_launch.py:959 的 RestrictedSession。与 LaunchRestricted 的区别：
// 那个是「跑完就收」，这个要长期活着并支持增量读写——沙箱里的 shell、REPL、
// 长时间构建都属于这一类。
type RestrictedSession struct {
	PID int

	process windows.Handle
	thread  windows.Handle
	stdin   windows.Handle

	mu       sync.Mutex
	outBuf   []byte
	errBuf   []byte
	closed   bool
	exitCode *int
}

// OpenRestrictedSession 起一个常驻的受限进程。
//
// 对应 win_launch.py:1096 的 open_restricted_session。
//
// 在非管理员环境下会失败：`CreateProcessAsUser` 需要 SeIncreaseQuotaPrivilege，
// 而提权 helper 只提供一次性执行。这一点源实现也是同样的行为（它返回一句
// 专门的错误说明）。
func OpenRestrictedSession(opts SessionOptions) (*RestrictedSession, error) {
	if len(opts.Argv) == 0 {
		return nil, errors.New("isolation: empty argv")
	}

	target, err := CreateRestrictedToken()
	if err != nil {
		return nil, fmt.Errorf("isolation: 受限令牌无法创建: %w", err)
	}
	defer func() { _ = target.Close() }()

	if err := EnsureDesktop(""); err != nil {
		return nil, fmt.Errorf("isolation: 独立桌面不可用: %w", err)
	}
	// 特权启用做成尽力而为，不作为前置条件。
	//
	// MSDN：当目标令牌是**调用方主令牌的受限版本**时，CreateProcessAsUser
	// 不要求 SeAssignPrimaryTokenPrivilege，也不要求 SeIncreaseQuotaPrivilege。
	// 早先这里把"拿不到这两个特权"当成致命错误，于是在未提权时把本来可行的
	// 低完整性启动误判为不可用，整条挡位被降级到 medium（实机复现）。
	// 现在交给 CreateProcessAsUser 自己裁决：真缺特权时它会返回 1314，
	// 那条错误才是准确的。
	if privErr := EnableLaunchPrivileges(); privErr != nil {
		slog.Warn("受限启动所需特权未能启用，继续尝试（自身受限令牌通常不需要它们）",
			"err", privErr)
	}

	sa := windows.SecurityAttributes{
		Length:        uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		InheritHandle: 1,
	}

	var inR, inW, outR, outW, errR, errW windows.Handle
	if err := windows.CreatePipe(&inR, &inW, &sa, 0); err != nil {
		return nil, fmt.Errorf("isolation: CreatePipe(stdin): %w", err)
	}
	if err := windows.CreatePipe(&outR, &outW, &sa, 0); err != nil {
		_ = windows.CloseHandle(inR)
		_ = windows.CloseHandle(inW)
		return nil, fmt.Errorf("isolation: CreatePipe(stdout): %w", err)
	}
	if err := windows.CreatePipe(&errR, &errW, &sa, 0); err != nil {
		_ = windows.CloseHandle(inR)
		_ = windows.CloseHandle(inW)
		_ = windows.CloseHandle(outR)
		_ = windows.CloseHandle(outW)
		return nil, fmt.Errorf("isolation: CreatePipe(stderr): %w", err)
	}

	// 父进程保留的那端不许被继承。
	_ = windows.SetHandleInformation(inW, handleFlagInherit, 0)
	_ = windows.SetHandleInformation(outR, handleFlagInherit, 0)
	_ = windows.SetHandleInformation(errR, handleFlagInherit, 0)

	desktop, err := windows.UTF16PtrFromString(`WinSta0\` + CurrentDesktopName())
	if err != nil {
		closeAll(inR, inW, outR, outW, errR, errW)
		return nil, err
	}
	startup := windows.StartupInfo{
		Cb:        uint32(unsafe.Sizeof(windows.StartupInfo{})),
		Desktop:   desktop,
		Flags:     startfUseStdHandles,
		StdInput:  inR,
		StdOutput: outW,
		StdErr:    errW,
	}
	_ = startup

	commandLine, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(opts.Argv))
	if err != nil {
		closeAll(inR, inW, outR, outW, errR, errW)
		return nil, err
	}
	cwdPtr, err := windows.UTF16PtrFromString(opts.Cwd)
	if err != nil {
		closeAll(inR, inW, outR, outW, errR, errW)
		return nil, err
	}

	envBlock := BuildEnvBlock(opts.Env)
	envPtr := (*uint16)(unsafe.Pointer(&envBlock[0]))

	var procInfo windows.ProcessInformation
	flags := uint32(createUnicodeEnvironment | createNoWindow)
	if err := windows.CreateProcessAsUser(
		target.Token,
		nil,
		commandLine,
		&sa,
		nil,
		true,
		flags,
		envPtr,
		cwdPtr,
		&startup,
		&procInfo,
	); err != nil {
		closeAll(inR, inW, outR, outW, errR, errW)
		return nil, errors.New(spawnErrorWithHint(err))
	}

	// 子进程已持有自己的副本，父进程这边的输入端与输出端可以关了。
	closeAll(inR, outW, errW)

	session := &RestrictedSession{
		PID:     int(procInfo.ProcessId),
		process: procInfo.Process,
		thread:  procInfo.Thread,
		stdin:   inW,
	}
	go session.pump(outR, &session.outBuf)
	go session.pump(errR, &session.errBuf)
	return session, nil
}

func closeAll(handles ...windows.Handle) {
	for _, h := range handles {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
	}
}

// pump 持续读一端管道，累积到 buf（上限 PersistentOutputCap）。
func (s *RestrictedSession) pump(handle windows.Handle, buf *[]byte) {
	defer func() { _ = windows.CloseHandle(handle) }()

	file := os.NewFile(uintptr(handle), "session-pipe")
	if file == nil {
		return
	}
	defer func() { _ = file.Close() }()

	tmp := make([]byte, 65536)
	for {
		n, err := file.Read(tmp)
		if n > 0 {
			s.mu.Lock()
			if !s.closed {
				room := PersistentOutputCap - len(*buf)
				if room > 0 {
					take := n
					if take > room {
						take = room
					}
					*buf = append(*buf, tmp[:take]...)
				}
			}
			s.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

// TakeOutput 取走并清空两个流。
//
// 对应 win_launch.py:1008 的 take_output。「取走」而不是「读取」：调用方拿到的
// 是自上次调用以来的增量，这符合把沙箱输出转发到 UI 的用法。
func (s *RestrictedSession) TakeOutput() (stdout, stderr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stdout = string(s.outBuf)
	stderr = string(s.errBuf)
	s.outBuf = nil
	s.errBuf = nil
	return stdout, stderr
}

// TakeStream 只取走其中一个流（"out" 或 "err"，其余值按 err 处理）。
func (s *RestrictedSession) TakeStream(which string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if which == "out" {
		data := string(s.outBuf)
		s.outBuf = nil
		return data
	}
	data := string(s.errBuf)
	s.errBuf = nil
	return data
}

// Write 往子进程的 stdin 写数据。
//
// 对应 win_launch.py:1012 的 write。返回写入字节数；会话已关闭时返回 0。
func (s *RestrictedSession) Write(data []byte) (int, error) {
	s.mu.Lock()
	closed := s.closed
	handle := s.stdin
	s.mu.Unlock()

	if closed || handle == 0 {
		return 0, errors.New("isolation: 受限进程 stdin 已关闭")
	}
	var written uint32
	if err := windows.WriteFile(handle, data, &written, nil); err != nil {
		return 0, err
	}
	return int(written), nil
}

// Poll 返回退出码，进程还在跑时返回 nil。
//
// 对应 win_launch.py:1029 的 poll。用 0 超时查一次，不阻塞。
func (s *RestrictedSession) Poll() *int {
	s.mu.Lock()
	if s.exitCode != nil {
		code := *s.exitCode
		s.mu.Unlock()
		return &code
	}
	process := s.process
	s.mu.Unlock()

	if process == 0 {
		return nil
	}
	event, err := windows.WaitForSingleObject(process, 0)
	if err != nil || event != uint32(windows.WAIT_OBJECT_0) {
		return nil
	}

	var code uint32
	if err := windows.GetExitCodeProcess(process, &code); err != nil {
		code = ^uint32(0) // -1
	}
	exit := int(code)

	s.mu.Lock()
	s.exitCode = &exit
	s.mu.Unlock()
	return &exit
}

// Wait 轮询直到进程退出或超时。
//
// 对应 win_launch.py:1055 的 wait_sync。超时时 terminate(124) 并返回 124，
// 与 LaunchRestricted 的超时约定一致。
func (s *RestrictedSession) Wait(timeout time.Duration) int {
	deadline := time.Time{}
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}

	for {
		if code := s.Poll(); code != nil {
			return *code
		}
		if !deadline.IsZero() && time.Now().After(deadline) {
			s.Terminate(124)
			if code := s.Poll(); code != nil {
				return *code
			}
			return 124
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Terminate 结束进程。对应 win_launch.py:1046 的 terminate。
func (s *RestrictedSession) Terminate(code uint32) {
	if s.Poll() != nil {
		return
	}
	s.mu.Lock()
	process := s.process
	s.mu.Unlock()
	if process != 0 {
		_ = windows.TerminateProcess(process, code)
	}
}

// Close 释放句柄。对应 win_launch.py:1075 的 close。幂等。
func (s *RestrictedSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true

	var firstErr error
	for _, handle := range []*windows.Handle{&s.stdin, &s.process, &s.thread} {
		if *handle != 0 {
			if err := windows.CloseHandle(*handle); err != nil && firstErr == nil {
				firstErr = err
			}
			*handle = 0
		}
	}
	return firstErr
}
