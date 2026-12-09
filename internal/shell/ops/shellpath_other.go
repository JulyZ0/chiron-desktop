//go:build !windows

package ops

// shellpath_other.go 是非 Windows 的落点：本项目只交付 Windows 壳，
// 这里保持可编译，行为显式不可用而不是静默成功。

import "errors"

func shellOpen(string) error {
	return errors.New("unsupported")
}

func defaultWebviewDataPath() string { return "" }
