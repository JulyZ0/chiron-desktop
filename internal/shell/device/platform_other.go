//go:build !windows

package device

import "os/exec"

// hostWindows 见 platform_windows.go。
const hostWindows = false

// hideConsoleWindow 在非 Windows 上无事可做（对应 windowsHide 只影响 Windows）。
func hideConsoleWindow(*exec.Cmd) {}
