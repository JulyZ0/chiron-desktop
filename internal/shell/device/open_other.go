//go:build !windows

package device

// open_other.go 是非 Windows 的「打开路径」实现：xdg-open 打开，file manager 定位。
// 仅用于让包在非 Windows 上编得过；本组的验收环境是 Windows。

import (
	"errors"
	"os/exec"
)

func openPathDefault(path string, reveal bool) error {
	if path == "" {
		return errors.New("empty-path")
	}
	if reveal {
		// #nosec G204 —— 参数是已判定过的绝对路径，不经 shell。
		return exec.Command("xdg-open", parentDir(path)).Start()
	}
	// #nosec G204 —— 同上。
	return exec.Command("xdg-open", path).Start()
}

func parentDir(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' {
			if i == 0 {
				return "/"
			}
			return path[:i]
		}
	}
	return path
}
