package stack

// platform.go：平台/架构键与默认资源目录。
//
// 键名与 runtime-install.cjs 的 platformKey()、local-stack.cjs 的 resourcePlatformKey()
// 逐字对齐（Electron 用的是 "win32-x64" 这种 Node 命名，安装包内的目录名由它决定）。

import (
	"os"
	"path/filepath"
	"runtime"
)

func archName() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x64"
	case "386":
		return "ia32"
	default:
		return runtime.GOARCH
	}
}

func goosName() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// platformKey 对齐 `${process.platform}-${process.arch}`。
func platformKey() string {
	return goosName() + "-" + archName()
}

// resourcePlatformKey 对齐 local-stack.cjs:1729 的硬编码分支
// （Windows 恒为 win32-x64，与随包资源目录一致）。
func resourcePlatformKey() string {
	switch runtime.GOOS {
	case "windows":
		return "win32-x64"
	case "darwin":
		if runtime.GOARCH == "arm64" {
			return "darwin-arm64"
		}
		return "darwin-x64"
	default:
		return "linux-x64"
	}
}

func platformIsWindows() bool { return runtime.GOOS == "windows" }

// defaultResourcesDir 是 Electron `process.resourcesPath` 的 Go 对等物：
// 打包后资源目录与可执行文件同级（Wails 把随包资源放在 exe 旁边）。
func defaultResourcesDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Dir(exe)
}
