//go:build !windows

package isolation

// 令牌身份查询在非 Windows 上没有对应物。能力不存在时返回错误，
// 不返回「空 SID + 未提权」那种看起来像真结果的值。

func TokenUserSID(any) (string, error)          { return "", ErrUnsupportedPlatform }
func TokenElevated(any) (bool, error)           { return false, ErrUnsupportedPlatform }
func ProcessIdentity(int) (string, bool, error) { return "", false, ErrUnsupportedPlatform }
func ProcessCreationTime(int) (uint64, error)   { return 0, ErrUnsupportedPlatform }
func CurrentUserSID() (string, error)           { return "", ErrUnsupportedPlatform }
func IsCurrentProcessElevated() (bool, error)   { return false, ErrUnsupportedPlatform }

// IsAdministratorIdentity 是纯函数，跨平台结果一致（判据只看 SID 后缀与提权标志）。
func IsAdministratorIdentity(userSID string, elevated bool) bool {
	if elevated {
		return true
	}
	return len(userSID) >= 4 && userSID[len(userSID)-4:] == "-500"
}
