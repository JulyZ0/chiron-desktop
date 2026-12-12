//go:build !windows

package tools

import "os/exec"

func hideCuaWindow(*exec.Cmd) {}

func assignCuaJobObject(*exec.Cmd) uintptr { return 0 }

func closeCuaJobObject(uintptr) {}

// acquireCuaSingleInstance 在非 Windows 上暂不跨进程加锁；
// 进程内由 CuaDriver 的互斥锁保证请求串行。
func acquireCuaSingleInstance() bool { return true }
