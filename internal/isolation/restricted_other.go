//go:build !windows

package isolation

// SyntheticSID 与 Windows 侧同名常量保持一致（跨平台代码可引用）。
const SyntheticSID = "S-1-0-0"

// RestrictedToken 在非 Windows 上没有对应物。
type RestrictedToken struct {
	Token uintptr
	SID   string
}

// Close 幂等。
func (r *RestrictedToken) Close() error {
	if r != nil {
		r.Token = 0
	}
	return nil
}

// CreateRestrictedToken 在非 Windows 上失败：没有受限令牌就没有沙箱，
// 不返回一个「看起来能用」的空令牌。
func CreateRestrictedToken() (*RestrictedToken, error) { return nil, ErrUnsupportedPlatform }

// CreateRestrictedTokenFrom 同上。
func CreateRestrictedTokenFrom(uintptr) (*RestrictedToken, error) {
	return nil, ErrUnsupportedPlatform
}
