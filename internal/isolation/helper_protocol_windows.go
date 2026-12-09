//go:build windows

package isolation

// hardenKeyFile 把密钥文件的 DACL 收紧到只有当前用户可读。
//
// 对应 elevated_protocol.py:write_key 里的 grant_current_user_full_control 调用。
// 密钥文件默认会继承父目录的权限，如果父目录对 Users 组开放，同机其他用户
// 就能读到 HMAC 密钥，进而伪造引擎请求。
func hardenKeyFile(path string) error {
	return GrantCurrentUserFullControl(path)
}
