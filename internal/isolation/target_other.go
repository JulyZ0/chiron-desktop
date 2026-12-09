//go:build !windows

package isolation

// TokenTargetUnavailable 与 Windows 侧同名常量一致。
const TokenTargetUnavailable = "token_target_unavailable"

// TargetToken 在非 Windows 上没有对应物。
type TargetToken struct {
	Token    *RestrictedToken
	UserSID  string
	Elevated bool
	Source   string
	Reason   string
	Detail   string
}

// Close 幂等。
func (t *TargetToken) Close() error {
	if t != nil {
		t.Token = nil
	}
	return nil
}

// GrantReport 与 Windows 侧同构，字段名是前端契约。
type GrantReport struct {
	SyntheticSID     string   `json:"synthetic_sid"`
	Paths            []string `json:"paths"`
	DesktopIsolation bool     `json:"desktop_isolation"`
}

// OpenProcessToken 在非 Windows 上恒失败。
func OpenProcessToken(int) (uintptr, error) { return 0, ErrUnsupportedPlatform }

// RestrictedTokenForCaller 在非 Windows 上返回一个明确不可用的结果，
// 而不是一个看起来像 "self" 的空令牌。
func RestrictedTokenForCaller(int, uint64) *TargetToken {
	return &TargetToken{Source: "self", Reason: TokenTargetUnavailable, Detail: "非 Windows 平台没有令牌机制"}
}

func GrantPath(string, string, bool) error { return ErrUnsupportedPlatform }
func RevokePath(string, string) error      { return ErrUnsupportedPlatform }

func BuildGrantReport(paths []string) GrantReport {
	out := GrantReport{SyntheticSID: SyntheticSID, DesktopIsolation: false}
	out.Paths = make([]string, len(paths))
	copy(out.Paths, paths)
	return out
}

func Probe() bool                 { return false }
func DesktopIsolationReady() bool { return false }

// DesktopName 与 Windows 侧同名常量一致。
const DesktopName = "ChironSandbox"

// EnsureDesktop 在非 Windows 上失败：没有窗口站/桌面对象就没有隔离桌面。
func EnsureDesktop(string) error { return ErrUnsupportedPlatform }

// CurrentDesktopName 返回基名（没有真实桌面）。
func CurrentDesktopName() string { return DesktopName }

// DesktopReady 恒为 false。
func DesktopReady() bool { return false }

// ResetDesktopForTest 无状态可清。
func ResetDesktopForTest() {}
