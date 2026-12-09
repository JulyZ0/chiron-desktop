//go:build windows

package isolation

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/sys/windows"
)

// 对应 win.py 里的 TokenUser / TokenElevation 信息类。
const (
	tokenUser      = 1
	tokenElevation = 20
)

// 进程查询权限：只要这一位就够读令牌与时间，不需要 PROCESS_ALL_ACCESS。
const processQueryLimitedInformation = 0x1000

// TokenUserSID 返回令牌的用户 SID 字符串。对应 win_token.py:350。
func TokenUserSID(token windows.Token) (string, error) {
	user, err := token.GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("isolation: GetTokenUser: %w", err)
	}
	if user == nil || user.User.Sid == nil {
		return "", errors.New("isolation: 令牌没有用户 SID")
	}
	return user.User.Sid.String(), nil
}

// TokenElevated 返回令牌是否处于提升状态。对应 win_token.py:369。
func TokenElevated(token windows.Token) (bool, error) {
	if !token.IsElevated() {
		return false, nil
	}
	return true, nil
}

// IsAdministratorIdentity 判断「这个身份算不算管理员」。
//
// 对应 win_token.py:389。两条判据：已提权，或 SID 以 -500 结尾（内置 Administrator）。
// 注意这不等于「属于 Administrators 组」——源实现也没检查组成员，保持等价。
func IsAdministratorIdentity(userSID string, elevated bool) bool {
	if elevated {
		return true
	}
	return strings.HasSuffix(userSID, "-500")
}

// ProcessIdentity 返回某进程的用户 SID 与提权状态。对应 win_token.py:395。
//
// 进程不存在或无权限时返回错误——调用方据此判断「身份未知」，不要当成空身份。
func ProcessIdentity(pid int) (sid string, elevated bool, err error) {
	if pid <= 0 {
		return "", false, fmt.Errorf("isolation: pid 必须为正数，收到 %d", pid)
	}

	handle, err := windows.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return "", false, fmt.Errorf("isolation: OpenProcess(%d): %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(handle) }()

	var token windows.Token
	if err := windows.OpenProcessToken(handle, windows.TOKEN_QUERY, &token); err != nil {
		return "", false, fmt.Errorf("isolation: OpenProcessToken(%d): %w", pid, err)
	}
	defer func() { _ = token.Close() }()

	sid, err = TokenUserSID(token)
	if err != nil {
		return "", false, err
	}
	elevated, err = TokenElevated(token)
	if err != nil {
		return sid, false, err
	}
	return sid, elevated, nil
}

// ProcessCreationTime 返回进程创建时间（FILETIME 的 100ns 计数）。
//
// 对应 win_token.py:415。用途是防 PID 复用：同一个 pid 在两次采样之间换了进程时，
// 创建时间会变。
func ProcessCreationTime(pid int) (uint64, error) {
	if pid <= 0 {
		return 0, fmt.Errorf("isolation: pid 必须为正数，收到 %d", pid)
	}
	handle, err := windows.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return 0, fmt.Errorf("isolation: OpenProcess(%d): %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(handle) }()

	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &creation, &exit, &kernel, &user); err != nil {
		return 0, fmt.Errorf("isolation: GetProcessTimes(%d): %w", pid, err)
	}
	return uint64(creation.HighDateTime)<<32 | uint64(creation.LowDateTime), nil
}

// CurrentUserSID 返回当前进程的用户 SID。对应 win_token.py:458。
func CurrentUserSID() (string, error) {
	proc, err := windows.GetCurrentProcess()
	if err != nil {
		return "", fmt.Errorf("isolation: GetCurrentProcess: %w", err)
	}
	var token windows.Token
	if err := windows.OpenProcessToken(proc, windows.TOKEN_QUERY, &token); err != nil {
		return "", fmt.Errorf("isolation: OpenProcessToken: %w", err)
	}
	defer func() { _ = token.Close() }()
	return TokenUserSID(token)
}

// IsCurrentProcessElevated 返回当前进程是否提权。对应 win_token.py 的 probe 的判据之一。
func IsCurrentProcessElevated() (bool, error) {
	proc, err := windows.GetCurrentProcess()
	if err != nil {
		return false, err
	}
	var token windows.Token
	if err := windows.OpenProcessToken(proc, windows.TOKEN_QUERY, &token); err != nil {
		return false, err
	}
	defer func() { _ = token.Close() }()
	return TokenElevated(token)
}
