//go:build windows

package isolation

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 对应 win_token.py 常量。
const (
	// SyntheticSID 是受限令牌的「合成 SID」标记：S-1-0-0 表示「无人」，
	// 用它授权等于谁都不给，只能靠真正的 logon SID 拿回权限。
	SyntheticSID = "S-1-0-0"

	// WIN_NULL_SID / WIN_WORLD_SID 是 CreateWellKnownSid 的枚举值（winnt.h）。
	winNullSid  = 0
	winWorldSid = 1

	// DISABLE_MAX_PRIVILEGE：把令牌里所有特权剥掉。
	// WRITE_RESTRICTED：加上一个「写受限」的二次访问检查——受限 SID 只给读。
	disableMaxPrivilege = 0x1
	writeRestricted     = 0x8

	// TOKEN_DUPLICATE：CreateRestrictedToken 需要它。
	tokenDuplicate = 0x0002
)

var procCreateRestrictedToken = windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken")

// RestrictedToken 是受限令牌及其合成 SID。
type RestrictedToken struct {
	Token windows.Token
	// SID 固定为 SyntheticSID：受限令牌的授权都挂在这个合成 SID 上。
	SID string
}

// Close 关闭令牌句柄。
func (r *RestrictedToken) Close() error {
	if r == nil || r.Token == 0 {
		return nil
	}
	err := r.Token.Close()
	r.Token = 0
	return err
}

// CreateRestrictedToken 从当前进程令牌造一个受限令牌。
//
// 对应 win_token.py:560 的 create_restricted_token。
func CreateRestrictedToken() (*RestrictedToken, error) {
	return CreateRestrictedTokenFrom(0)
}

// CreateRestrictedTokenFrom 从给定令牌（0 表示当前进程）造一个受限令牌。
//
// 对应 win_token.py:500。这是沙箱的最后一道闸：即使被沙箱的进程被攻破，
// 它拿到的令牌里没有特权、也写不了任何未被显式授权的路径。
//
// 三个 restricting SID 缺一不可：
//   - World（Everyone）：保留「所有人都能读」的基础访问
//   - logon SID：保留本会话的登录身份，否则连自己的临时目录都进不去
//   - Null（S-1-0-0）：合成 SID，用来挂显式授权
func CreateRestrictedTokenFrom(source windows.Token) (*RestrictedToken, error) {
	own := false
	if source == 0 {
		proc, err := windows.GetCurrentProcess()
		if err != nil {
			return nil, fmt.Errorf("isolation: GetCurrentProcess: %w", err)
		}
		var token windows.Token
		if err := windows.OpenProcessToken(proc, windows.TOKEN_QUERY|tokenDuplicate, &token); err != nil {
			return nil, fmt.Errorf("isolation: OpenProcessToken: %w", err)
		}
		source = token
		own = true
	}
	if own {
		defer func() { _ = source.Close() }()
	}

	logonSID, err := tokenLogonSID(source)
	if err != nil {
		return nil, fmt.Errorf("isolation: 取 logon SID: %w", err)
	}

	worldSID, err := windows.CreateWellKnownSid(winWorldSid)
	if err != nil {
		return nil, fmt.Errorf("isolation: CreateWellKnownSid(World): %w", err)
	}
	nullSID, err := windows.CreateWellKnownSid(winNullSid)
	if err != nil {
		return nil, fmt.Errorf("isolation: CreateWellKnownSid(Null): %w", err)
	}

	restricting := []sidAndAttributes{
		{Sid: uintptr(unsafe.Pointer(worldSID)), Attributes: 0},
		{Sid: uintptr(unsafe.Pointer(logonSID)), Attributes: 0},
		{Sid: uintptr(unsafe.Pointer(nullSID)), Attributes: 0},
	}

	var newToken windows.Handle
	ret, _, callErr := procCreateRestrictedToken.Call(
		uintptr(source),
		uintptr(writeRestricted|disableMaxPrivilege),
		0, // DisableSidCount
		0, // SidsToDisable
		0, // DeletePrivilegeCount
		0, // PrivilegesToDelete
		uintptr(len(restricting)),
		uintptr(unsafe.Pointer(&restricting[0])),
		uintptr(unsafe.Pointer(&newToken)),
	)
	if ret == 0 {
		return nil, fmt.Errorf("isolation: CreateRestrictedToken: %w", callErr)
	}

	return &RestrictedToken{Token: windows.Token(newToken), SID: SyntheticSID}, nil
}

// tokenLogonSID 从令牌里取出 logon SID。
//
// 对应 win_token.py:475 的 _logon_sid。TOKEN_GROUPS 是变长结构：
// `DWORD GroupCount; SID_AND_ATTRIBUTES Groups[];`，数组在 64 位下从偏移 8 开始
// （GroupCount 后面有 4 字节对齐填充）。
func tokenLogonSID(token windows.Token) (*windows.SID, error) {
	// 第一趟拿长度。
	var need uint32
	err := windows.GetTokenInformation(token, windows.TokenLogonSid, nil, 0, &need)
	if err != nil && !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
		return nil, fmt.Errorf("isolation: GetTokenInformation(长度探测): %w", err)
	}
	if need == 0 {
		return nil, errors.New("isolation: 令牌没有 logon SID")
	}

	buf := make([]byte, need)
	if err := windows.GetTokenInformation(token, windows.TokenLogonSid, &buf[0], need, &need); err != nil {
		return nil, fmt.Errorf("isolation: GetTokenInformation(TokenLogonSid): %w", err)
	}

	count := *(*uint32)(unsafe.Pointer(&buf[0]))
	if count == 0 {
		return nil, errors.New("isolation: logon SID 列表为空")
	}
	// 数组起点：64 位下按 8 字节对齐（GroupCount 之后有填充）。
	offset := unsafe.Offsetof(struct {
		count  uint32
		groups sidAndAttributes
	}{}.groups)
	// 直接按指针读第一个 SID，不经过 uintptr 中转：
	// uintptr → unsafe.Pointer 的往返会被 vet 判为可能失效（GC 移动/回收）。
	sidPtr := *(**windows.SID)(unsafe.Pointer(&buf[offset]))
	if sidPtr == nil {
		return nil, errors.New("isolation: logon SID 指针为空")
	}
	return sidPtr, nil
}
