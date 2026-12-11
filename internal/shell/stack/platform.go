package stack

// platform.go：平台/架构键与默认资源目录。
//
// 键名与 runtime-install.cjs 的 platformKey()、local-stack.cjs 的 resourcePlatformKey()
// 逐字对齐（Electron 用的是 "win32-x64" 这种 Node 命名，安装包内的目录名由它决定）。

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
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

// defaultResourcesDir 是 Electron `process.resourcesPath` 的 Go 对等物。
//
// 两种布局都要认：
//
//	安装包布局   <install>/chiron-desktop.exe + <install>/resources/{pg,redis,migrations}
//	扁平布局     <dir>/chiron-desktop.exe + <dir>/{pg,redis,...}（开发产物，旧安装包）
//
// **这里曾经只返回 exe 所在目录**，于是安装包把 PG/Redis 放在 `resources/` 子目录里
// 却永远找不到：`useNativeLocalStack` 判定"内置 PG/Redis 缺失" → 回退已弃用的
// Python 引导器 → 引导器也不在 → 网关永不注入，前端满屏 `gateway not ready`。
// 从仓库目录跑（dev）时 exe 旁边恰好能摸到资源，所以这个 bug 一直没暴露。
//
// 判据用 `pg/bin/initdb.exe` 而不是只看目录存在：`resources/` 可能因为别的原因
// 存在（比如只有 web 产物），那不该被当作"资源根"。
func defaultResourcesDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return resolveResourcesFromExeDir(filepath.Dir(exe))
}

// resolveResourcesFromExeDir 从 exe 所在目录推导资源根。
//
// 抽成纯函数是为了能测：`os.Executable()` 在测试进程里指向 go test 的临时二进制，
// 没法据此构造"安装目录"布局，而这条布局判断正是曾经出错的地方。
func resolveResourcesFromExeDir(dir string) string {
	if strings.TrimSpace(dir) == "" {
		return ""
	}
	nested := filepath.Join(dir, "resources")
	// 判据用具体的二进制而不是"目录存在"：`resources/` 可能只有 web 产物，
	// 那不该被当作资源根（否则 pg/redis 会被拼到没有它们的目录下）。
	if fileExists(filepath.Join(nested, "pg", "bin", "initdb.exe")) {
		return nested
	}
	if fileExists(filepath.Join(nested, "redis", "redis-server.exe")) {
		return nested
	}
	return dir
}
