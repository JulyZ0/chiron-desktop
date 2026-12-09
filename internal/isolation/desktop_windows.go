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

// DesktopName 是隔离进程专用桌面的名字。对应 win_token.py:56 的 DESKTOP_NAME。
//
// 隔离进程被起在**独立桌面**上：它看不到用户桌面的窗口，也没有权限往那里投消息。
const DesktopName = "ChironSandbox"

// DESKTOP_ALL_ACCESS：创建/打开桌面时要求的全部权限。
const desktopAllAccess = 0x000F01FF

// desktopSDDLTemplate 对应 win_launch.py:208。
//
// 逐项含义：当前用户 GA、可选的额外身份 GA、合成 SID S-1-0-0 GA、SYSTEM GA、
// Administrators GA。少了合成 SID 那项，以受限令牌运行的进程连自己的桌面都进不去。
const desktopSDDLTemplate = "D:(A;;GA;;;%s)%s(A;;GA;;;S-1-0-0)(A;;GA;;;SY)(A;;GA;;;BA)"

var (
	procCreateDesktopW = windows.NewLazySystemDLL("user32.dll").NewProc("CreateDesktopW")
	procOpenDesktopW   = windows.NewLazySystemDLL("user32.dll").NewProc("OpenDesktopW")

	desktopOnce   sync.Mutex
	desktopHandle windows.Handle
	desktopErr    string
	desktopActual = DesktopName
	desktopSIDs   = map[string]struct{}{}
)

// securityAttributes 对应 SDK 的 SECURITY_ATTRIBUTES。
//
// SecurityDescriptor 用 *windows.SECURITY_DESCRIPTOR 而不是 uintptr：
// 用 uintptr 时 GC 看不到这个引用，SDDL 转换出来的描述符可能在 CreateDesktopW
// 执行前就被回收，表现为进程级崩溃（Go runtime 捕获不到）。
type securityAttributes struct {
	Length             uint32
	SecurityDescriptor *windows.SECURITY_DESCRIPTOR
	InheritHandle      int32
}

// desktopSDDL 生成独立桌面的安全描述符字符串。
func desktopSDDL(extraUserSID string) (string, error) {
	user, err := CurrentUserSID()
	if err != nil {
		return "", fmt.Errorf("isolation: 取当前用户 SID: %w", err)
	}
	if user == "" {
		return "", errors.New("isolation: 当前用户 SID 为空")
	}
	extra := ""
	if extraUserSID != "" && extraUserSID != user {
		extra = fmt.Sprintf("(A;;GA;;;%s)", extraUserSID)
	}
	return fmt.Sprintf(desktopSDDLTemplate, user, extra), nil
}

// createOrOpenDesktop 先尝试创建，失败则打开同名的已存在桌面。
//
// 对应 win_launch.py:226。返回值的错误信息里带了源实现那条诊断提示：
// 两个都失败最常见的原因是「旧进程留下了同名桌面，而它的 DACL 不含当前用户」。
func createOrOpenDesktop(name, sddl string) (windows.Handle, error) {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return 0, fmt.Errorf("isolation: SDDL 转换失败: %w", err)
	}
	// 不调 LocalFree：SecurityDescriptorFromString 返回的描述符由进程生命周期持有，
	// 提前释放会让仍在用的 SECURITY_ATTRIBUTES 指向已回收内存。几十字节的泄漏换稳定性值得。

	sa := securityAttributes{
		Length:             uint32(unsafe.Sizeof(securityAttributes{})),
		SecurityDescriptor: sd,
		InheritHandle:      0,
	}
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}

	handle, _, createErr := procCreateDesktopW.Call(
		uintptr(unsafe.Pointer(namePtr)),
		0, // lpszDevice
		0, // pDevmode
		0, // dwFlags
		uintptr(desktopAllAccess),
		uintptr(unsafe.Pointer(&sa)),
	)
	if windows.Handle(handle) != 0 {
		return windows.Handle(handle), nil
	}

	opened, _, openErr := procOpenDesktopW.Call(
		uintptr(unsafe.Pointer(namePtr)),
		0, // dwFlags
		0, // fInherit
		uintptr(desktopAllAccess),
	)
	if windows.Handle(opened) != 0 {
		return windows.Handle(opened), nil
	}

	return 0, fmt.Errorf(
		"isolation: 桌面 %s 既无法创建（%v）也无法打开（%v）；"+
			"多半是旧进程残留了同名桌面且 DACL 不含当前用户，重启该进程后再试",
		name, createErr, openErr,
	)
}

// EnsureDesktop 确保独立桌面可用，进程内只建一次。
//
// 对应 win_launch.py:261。候选名字两个：基名与「基名-pid」——基名被旧进程的
// 坏 DACL 占住时，带上 pid 就能换一个新桌面而不阻塞启动。
func EnsureDesktop(extraUserSID string) error {
	desktopOnce.Lock()
	defer desktopOnce.Unlock()

	if desktopHandle != 0 {
		if extraUserSID != "" {
			if _, ok := desktopSIDs[extraUserSID]; !ok {
				// 桌面先于该身份创建：它的 DACL 里没有这个 SID，以该身份运行的子进程
				// 可能打不开桌面。记警告而不是失败——多数情况下沿用现有桌面更稳。
				desktopSIDs[extraUserSID] = struct{}{}
			}
		}
		return nil
	}
	if desktopErr != "" {
		return errors.New(desktopErr)
	}

	sddl, err := desktopSDDL(extraUserSID)
	if err != nil {
		desktopErr = fmt.Sprintf("isolation: 无法取得当前用户 SID，拒绝创建权限不明的桌面：%v", err)
		return errors.New(desktopErr)
	}

	candidates := []string{DesktopName, fmt.Sprintf("%s-%d", DesktopName, os.Getpid())}
	var errs []string
	for _, name := range candidates {
		handle, err := createOrOpenDesktop(name, sddl)
		if err == nil {
			desktopHandle = handle
			desktopActual = name
			if extraUserSID != "" {
				desktopSIDs[extraUserSID] = struct{}{}
			}
			return nil
		}
		errs = append(errs, err.Error())
	}

	desktopErr = strings.Join(errs, "；")
	return errors.New(desktopErr)
}

// CurrentDesktopName 返回实际使用的桌面名（可能是「基名-pid」）。
func CurrentDesktopName() string {
	desktopOnce.Lock()
	defer desktopOnce.Unlock()
	return desktopActual
}

// DesktopReady 真实判断独立桌面是否可用——这是 DesktopIsolationReady 的判据。
func DesktopReady() bool {
	return EnsureDesktop("") == nil
}

// ResetDesktopForTest 清掉进程内的桌面状态，供测试重置。
//
// 不关闭已打开的桌面句柄：关掉它会让已经起在该桌面上的进程失去宿主。
func ResetDesktopForTest() {
	desktopOnce.Lock()
	defer desktopOnce.Unlock()
	desktopHandle = 0
	desktopErr = ""
	desktopActual = DesktopName
	desktopSIDs = map[string]struct{}{}
}
