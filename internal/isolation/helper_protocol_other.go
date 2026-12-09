//go:build !windows

package isolation

// hardenKeyFile 在非 Windows 上没有 DACL 概念，文件权限靠 0600 位。
func hardenKeyFile(string) error { return nil }
