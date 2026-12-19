//go:build !windows

// Package execwin 统一决定「控制台子进程要不要显示窗口」。
//
// 窗口只在 Windows 上存在：非 Windows 平台没有「控制台窗口」可隐藏，
// 因此这里的实现是空操作。调用点仍然统一走 execwin.Hide，跨平台同一份代码。
package execwin

import "os/exec"

// Hide 在非 Windows 平台上没有对应概念，原样返回 cmd。
func Hide(cmd *exec.Cmd) *exec.Cmd { return cmd }

// Hidden 在非 Windows 平台恒为 true：这里的子进程本来就不会弹窗。
func Hidden(*exec.Cmd) bool { return true }
