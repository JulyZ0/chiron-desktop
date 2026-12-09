//go:build windows

package isolation

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 对应 win.py 的完整性级别常量。S-1-16-4096 是 Low，S-1-16-8192 是 Medium。
const (
	IntegrityLow    = "S-1-16-4096"
	IntegrityMedium = "S-1-16-8192"

	// TokenIntegrityLevel 是 TOKEN_INFORMATION_CLASS 里的取值（winnt.h）。
	tokenIntegrityLevel = 25
	// SE_GROUP_INTEGRITY：强制标签必须带这个属性才会生效。
	seGroupIntegrity = 0x00000020
)

// sidAndAttributes 对应 SDK 的 SID_AND_ATTRIBUTES。
type sidAndAttributes struct {
	Sid        uintptr
	Attributes uint32
}

// tokenMandatoryLabel 对应 SDK 的 TOKEN_MANDATORY_LABEL。
type tokenMandatoryLabel struct {
	Label sidAndAttributes
}

// SetIntegrityLevel 把**当前进程**的完整性级别改成给定的 SID。
//
// 对应 win.py:209 的 set_integrity_level。低完整性级别是沙箱的核心：进程只能写
// 标注为 Low 的路径，即使沙箱进程被攻破也碰不到用户数据。
//
// 注意长度计算：源实现写死 sid_len = 12，这里用 GetLengthSid 取真实长度——
// S-1-16-4096 恰好是 12 字节，但硬编码会在换标签时悄悄截断。
func SetIntegrityLevel(sidString string) error {
	proc, procErr := windows.GetCurrentProcess()
	if procErr != nil {
		return fmt.Errorf("isolation: GetCurrentProcess: %w", procErr)
	}
	var token windows.Token
	if err := windows.OpenProcessToken(proc, windows.TOKEN_QUERY|windows.TOKEN_ADJUST_DEFAULT, &token); err != nil {
		return fmt.Errorf("isolation: OpenProcessToken: %w", err)
	}
	defer func() { _ = token.Close() }()

	sid, err := windows.StringToSid(sidString)
	if err != nil {
		return fmt.Errorf("isolation: 解析完整性 SID %q: %w", sidString, err)
	}

	label := tokenMandatoryLabel{
		Label: sidAndAttributes{
			Sid:        uintptr(unsafe.Pointer(sid)),
			Attributes: seGroupIntegrity,
		},
	}
	infoLen := uint32(unsafe.Sizeof(label)) + windows.GetLengthSid(sid)

	if err := windows.SetTokenInformation(
		token,
		tokenIntegrityLevel,
		(*byte)(unsafe.Pointer(&label)),
		infoLen,
	); err != nil {
		return fmt.Errorf("isolation: SetTokenInformation(TokenIntegrityLevel): %w", err)
	}
	return nil
}
