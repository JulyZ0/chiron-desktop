package secure

// 导出「用户作用域加密」的最小面，供数据目录里的凭据使用。
//
// 为什么不直接导出 secretBox：那是安全边界的一部分，调用方只应能
// 「加密一段字节」或「解密一段字节」，不应能探测/替换后端。
// Windows 上这是 DPAPI（与 Electron safeStorage 同一后端），
// 其他平台返回 errSecretBoxUnavailable —— 由调用方决定是否允许明文兜底。

// EncryptForUser 用平台默认后端加密明文。
func EncryptForUser(plaintext []byte) ([]byte, error) {
	box := newDefaultSecretBox()
	if ok, err := box.Available(); err != nil {
		return nil, err
	} else if !ok {
		return nil, errSecretBoxUnavailable
	}
	return box.Encrypt(plaintext)
}

// DecryptForUser 解密 EncryptForUser 的产物。
func DecryptForUser(blob []byte) ([]byte, error) {
	box := newDefaultSecretBox()
	if ok, err := box.Available(); err != nil {
		return nil, err
	} else if !ok {
		return nil, errSecretBoxUnavailable
	}
	return box.Decrypt(blob)
}
