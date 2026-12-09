//go:build !windows

// secretbox_other.go：非 Windows 平台没有系统凭据库可借鉴（Electron 那边走
// Keychain/libsecret），本组不提供垫片实现。
//
// 语义保持「失败即拒绝」：可用性探测恒为 false，写凭据必然失败，
// 绝不落明文文件。
package secure

type unavailableBox struct{}

// newDefaultSecretBox 返回不支持加密的后端。
func newDefaultSecretBox() secretBox { return unavailableBox{} }

func (unavailableBox) Available() (bool, error) { return false, nil }

func (unavailableBox) Encrypt([]byte) ([]byte, error) { return nil, errSecretBoxUnavailable }

func (unavailableBox) Decrypt([]byte) ([]byte, error) { return nil, errSecretBoxUnavailable }
