//go:build !windows

package isolation

import "errors"

// AppContainerPrefix 与 Windows 侧同名常量保持一致的定义（跨平台代码可引用）。
const AppContainerPrefix = "chiron-sandbox-"

// IntegrityLow / IntegrityMedium 是 Windows 完整性级别的 SID 字面量。
// 非 Windows 平台上这些概念不存在，保留常量只为让引用方编译通过。
const (
	IntegrityLow    = "S-1-16-4096"
	IntegrityMedium = "S-1-16-8192"
)

// AppContainerName 在非 Windows 上仍可计算（纯字符串处理），便于日志与测试跨平台一致。
func AppContainerName(suffix string) string {
	if suffix == "" {
		suffix = "default"
	}
	var b []rune
	for _, r := range suffix {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b = append(b, r)
		}
	}
	if len(b) == 0 {
		return AppContainerPrefix + "default"
	}
	return AppContainerPrefix + string(b)
}

// CapabilityReport 与 Windows 侧同构，字段名是前端契约。
type CapabilityReport struct {
	Platform        string   `json:"platform"`
	IsWindows       bool     `json:"is_windows"`
	JobObject       bool     `json:"job_object"`
	LowIntegrity    bool     `json:"low_integrity"`
	AppContainer    bool     `json:"appcontainer"`
	AppContainerSID string   `json:"appcontainer_sid"`
	Notes           []string `json:"notes"`
}

// Supported 在非 Windows 上恒为 false。
func (r CapabilityReport) Supported() bool { return false }

func (r CapabilityReport) String() string {
	if len(r.Notes) == 0 {
		return "isolation capabilities: unavailable (non-Windows)"
	}
	return "isolation capabilities: unavailable (non-Windows)"
}

// ProbeCapabilities 在非 Windows 上给出确定的「不可用」结果，不假装有能力。
func ProbeCapabilities() CapabilityReport {
	return CapabilityReport{
		Platform:  "non-windows",
		IsWindows: false,
		Notes:     []string{"非 Windows：没有 Job Object / 完整性级别 / AppContainer"},
	}
}

// 以下函数在非 Windows 上一律失败：能力不存在时不静默降级。

func SetIntegrityLevel(string) error                   { return ErrUnsupportedPlatform }
func EnsureAppContainer(string) (string, error)        { return "", ErrUnsupportedPlatform }
func GrantAppContainerPath(string, string, bool) error { return ErrUnsupportedPlatform }
func RemoveAppContainerPath(string, string) error      { return ErrUnsupportedPlatform }
func SetPathIntegrity(string, string) error            { return ErrUnsupportedPlatform }
func GrantCurrentUserFullControl(string) error         { return ErrUnsupportedPlatform }
func DeleteAppContainer(string) error                  { return ErrUnsupportedPlatform }
func RemoveAppContainerACEs(string) ([]string, error)  { return nil, ErrUnsupportedPlatform }
func CurrentUserPrincipal() (string, error)            { return "", ErrUnsupportedPlatform }

// ErrNoTarget 保留给跨平台代码引用（当前未使用）。
var ErrNoTarget = errors.New("isolation: no target")
