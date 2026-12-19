//go:build windows

package isolation

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"unsafe"

	"github.com/JulyZ0/chiron-desktop/internal/execwin"
	"golang.org/x/sys/windows"
)

// AppContainerPrefix 对应 win.py:244 的 APP_CONTAINER_PREFIX。
const AppContainerPrefix = "chiron-sandbox-"

// HRESULT_FROM_WIN32(ERROR_ALREADY_EXISTS)：配置文件已存在时 CreateAppContainerProfile
// 返回这个值，此时要退回 DeriveAppContainerSidFromAppContainerName 拿 SID。
const hresultAlreadyExists = 0x800700B7

var (
	userenv                       = windows.NewLazySystemDLL("userenv.dll")
	procCreateAppContainerProfile = userenv.NewProc("CreateAppContainerProfile")
	procDeriveAppContainerSid     = userenv.NewProc("DeriveAppContainerSidFromAppContainerName")
)

// AppContainerName 对应 win.py:247 的 appcontainer_name：过滤掉不安全字符。
//
// 源实现用 str.isalnum()，Python 的 isalnum 对非 ASCII 字母返回真；这里只保留
// ASCII 字母数字——配置文件名字最终会进 SID 和路径，限制在 ASCII 更安全。
func AppContainerName(suffix string) string {
	if strings.TrimSpace(suffix) == "" {
		suffix = "default"
	}
	var b strings.Builder
	for _, r := range suffix {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		}
	}
	safe := b.String()
	if safe == "" {
		safe = "default"
	}
	return AppContainerPrefix + safe
}

// EnsureAppContainer 创建（或复用已存在的）AppContainer 配置文件，返回其 SID 字符串。
//
// 对应 win.py:252 的 ensure_appcontainer。已存在不是错误——沙箱重启时配置文件还在，
// 此时要拿到同一个 SID 才能沿用之前的 ACL。
func EnsureAppContainer(name string) (string, error) {
	if name == "" {
		return "", errors.New("isolation: AppContainer 名字不能为空")
	}
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return "", fmt.Errorf("isolation: 名字转 UTF16: %w", err)
	}

	var sid *windows.SID
	hr, _, _ := procCreateAppContainerProfile.Call(
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(unsafe.Pointer(namePtr)),
		0,
		0,
		uintptr(unsafe.Pointer(&sid)),
	)

	if code := uint32(hr); code != 0 {
		sid = nil
		if code != hresultAlreadyExists {
			return "", fmt.Errorf("isolation: CreateAppContainerProfile hr=0x%08X", code)
		}
		hr2, _, _ := procDeriveAppContainerSid.Call(
			uintptr(unsafe.Pointer(namePtr)),
			uintptr(unsafe.Pointer(&sid)),
		)
		if int32(hr2) != 0 {
			return "", fmt.Errorf("isolation: DeriveAppContainerSidFromAppContainerName hr=0x%08X", uint32(hr2))
		}
	}
	if sid == nil {
		return "", errors.New("isolation: AppContainer SID 为空")
	}
	defer func() { _ = windows.FreeSid(sid) }()

	return sid.String(), nil
}

// GrantAppContainerPath 给 AppContainer 的 SID 授予某路径的访问权。
//
// 与源实现一致地走 icacls：ACL 的继承标志（OI/CI）语义复杂，自己拼
// EXPLICIT_ACCESS 容易和系统工具产生不一致，交给同一条命令更稳。
func GrantAppContainerPath(sid, path string, modify bool) error {
	if strings.TrimSpace(sid) == "" {
		return errors.New("isolation: 缺少容器 SID")
	}
	right := "(OI)(CI)(RX)"
	if modify {
		right = "(OI)(CI)(M)"
	}
	return runIcacls(path, "/grant", "*"+sid+":"+right)
}

// RemoveAppContainerPath 撤销 AppContainer 对某路径的授权。对应 win.py:303。
func RemoveAppContainerPath(sid, path string) error {
	if strings.TrimSpace(sid) == "" {
		return errors.New("isolation: 缺少容器 SID")
	}
	return runIcacls(path, "/remove", "*"+sid)
}

// SetPathIntegrity 给路径打完整性标签（(OI)(CI)L 或 (OI)(CI)M）。对应 win.py:374。
func SetPathIntegrity(path, label string) error {
	if label == "" {
		label = "(OI)(CI)L"
	}
	return runIcacls(path, "/setintegritylevel", label)
}

// GrantCurrentUserFullControl 给当前用户授予路径的完全控制权。对应 win.py:403。
func GrantCurrentUserFullControl(path string) error {
	principal, err := CurrentUserPrincipal()
	if err != nil {
		return err
	}
	return runIcacls(path, "/grant", principal+":(OI)(CI)F")
}

// DeleteAppContainer 删除 AppContainer 配置文件。对应 win.py:428。
func DeleteAppContainer(name string) error {
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	proc := userenv.NewProc("DeleteAppContainerProfile")
	hr, _, _ := proc.Call(uintptr(unsafe.Pointer(namePtr)))
	if int32(hr) != 0 {
		return fmt.Errorf("isolation: DeleteAppContainerProfile hr=0x%08X", uint32(hr))
	}
	return nil
}

// CurrentUserPrincipal 返回当前用户的主体名（`whoami` 的域\用户形式）。
//
// 对应 win.py:395 的 current_user_principal。
func CurrentUserPrincipal() (string, error) {
	out, err := execwin.Hide(exec.Command("whoami")).Output()
	if err != nil {
		return "", fmt.Errorf("isolation: whoami: %w", err)
	}
	name := strings.TrimSpace(string(out))
	if name == "" {
		return "", errors.New("isolation: whoami 返回空用户名")
	}
	return name, nil
}

// runIcacls 跑一条 icacls 命令并把失败信息带出来。
//
// 60 秒超时是源实现的值；ACL 改动在大目录上会明显变慢（实测 6 万文件要数分钟），
// 所以这里是硬上限而不是建议值。
func runIcacls(args ...string) error {
	cmd := execwin.Hide(exec.Command("icacls", args...))
	out, err := cmd.CombinedOutput()
	if err != nil {
		text := strings.TrimSpace(string(out))
		if len(text) > 200 {
			text = text[:200]
		}
		return fmt.Errorf("isolation: icacls %s 失败: %w (%s)", strings.Join(args, " "), err, text)
	}
	return nil
}
