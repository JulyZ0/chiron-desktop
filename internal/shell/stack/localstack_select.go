package stack

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"
)

// 本地栈的两种实现：
//
//	launcher —— Python 引导器（`desktop-local/app/launcher.py`），迁移期的回退路径
//	native   —— Go 原生（本文件 + localstack.go），P7-1 的目标形态
//
// 选择规则（自动模式）：`<resources>/pg/bin/initdb.exe` 与
// `<resources>/redis/redis-server.exe` 都在 → native；否则回退 launcher。
// 这样**没打包 PG/Redis 的旧产物仍然能启动**，不会因为迁移到一半就不可用。

// LocalStackModeAuto / Native / Launcher 是 LocalStackMode 的取值。
const (
	LocalStackModeAuto     = ""
	LocalStackModeNative   = "native"
	LocalStackModeLauncher = "launcher"
)

// useNativeLocalStack 判断这次启动走哪条路。
func (s *Stack) useNativeLocalStack() bool {
	switch strings.ToLower(strings.TrimSpace(s.opt.LocalStackMode)) {
	case LocalStackModeNative:
		return true
	case LocalStackModeLauncher:
		return false
	}
	resources := s.opt.ResourcesDir
	if resources == "" {
		resources = s.resourcesDir()
	}
	if _, err := LocalPGBinaries(resources); err != nil {
		return false
	}
	if _, err := LocalRedisBinary(resources); err != nil {
		return false
	}
	return true
}

// LocalStackPaths 记录"这次实际走了哪条路"。
const (
	// LocalStackPathNative 是 Go 原生栈（PG/Redis 由 Go 直接拉起）。
	LocalStackPathNative = "native"
	// LocalStackPathLauncher 是 Python 引导器（`desktop-local/app/launcher.py`）。
	//
	// **已弃用**：P7-5 之后安装包不再带 Python 运行时，这条路只为
	// "装了旧版资源、没有内置 PG/Redis"的环境保留，并会打 WARN。
	LocalStackPathLauncher = "launcher"
)

// AllowLauncherEnv 为 1 时允许回退到 Python 引导器。
//
// 默认**允许**（存量环境仍需要），但路径会作为 `localStackPath` 暴露出去，
// 并在日志里标记 deprecated。等 P7-5 收尾后再把默认改成禁止。
const AllowLauncherEnv = "CHIRON_ALLOW_PY_LAUNCHER"

// launcherAllowed 判断是否允许回退到 Python 引导器。
func launcherAllowed() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(AllowLauncherEnv))) {
	case "0", "false", "no", "off":
		return false
	}
	return true
}

// startLocalStack 按模式拉起本地栈。
func (s *Stack) startLocalStack(ctx context.Context) (LauncherInfo, error) {
	if s.useNativeLocalStack() {
		info, err := s.startNativeLocalStack(ctx)
		if err != nil {
			return info, err
		}
		s.setLocalStackPath(LocalStackPathNative)
		return info, nil
	}

	// 走到这里说明没找到内置 PG/Redis。默认允许用 Python 引导器兜底，
	// 但**必须让这件事可见**：日志 WARN + `localStackPath=launcher`。
	if !launcherAllowed() {
		return LauncherInfo{}, fmt.Errorf(
			"内置 PostgreSQL/Redis 缺失，且 %s=0 禁止回退 Python 引导器；"+
				"请用带内置 PG/Redis 的安装包（resources/pg、resources/redis）",
			AllowLauncherEnv)
	}
	s.logf("[local-stack] 内置 PG/Redis 缺失，回退 Python 引导器（已弃用路径，P7-5 后移除）")
	s.note("localstack.launcher.deprecated")
	info, err := s.startLauncher(ctx)
	if err != nil {
		return info, err
	}
	s.setLocalStackPath(LocalStackPathLauncher)
	return info, nil
}

// setLocalStackPath 记录实际走的路径。
func (s *Stack) setLocalStackPath(path string) {
	s.mu.Lock()
	s.localStackPath = path
	s.mu.Unlock()
}

// LocalStackPath 返回本次启动实际走的路径（空表示还没决定）。
func (s *Stack) LocalStackPath() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.localStackPath
}

// startNativeLocalStack 用 Go 拉起 PG 与 Redis。
//
// 失败时**不回退**到 Python 引导器：两条路同时跑会让「PG 起在哪个端口」
// 变成不确定的，排查成本远高于直接报错。回退只发生在「二进制不存在」这一层。
func (s *Stack) startNativeLocalStack(ctx context.Context) (LauncherInfo, error) {
	resources := s.opt.ResourcesDir
	if resources == "" {
		resources = s.resourcesDir()
	}
	s.note("localstack.native.start")
	native, err := StartLocalEnvironment(ctx, LocalStackOptions{
		ResourcesDir: resources,
		UserDataDir:  s.opt.DataDir,
		RepoRoot:     s.opt.RepoRoot,
		OnLog:        func(line string) { s.logf("[local-stack] %s", line) },
	})
	if err != nil {
		s.note("localstack.native.failed")
		return LauncherInfo{}, fmt.Errorf("Go 原生本地栈启动失败：%w", err)
	}

	s.mu.Lock()
	s.nativeStack = native
	s.mu.Unlock()

	info := native.Info()
	s.logf("[local-stack] 原生栈就绪：pg=%d redis=%d（用时 %dms）",
		info.PgPort, info.RedisPort, info.StartupMS)
	s.note("localstack.native.ready")
	return info, nil
}

// stopLocalStack 按实际使用的实现停止本地栈。
func (s *Stack) stopLocalStack(grace time.Duration) bool {
	s.mu.Lock()
	native := s.nativeStack
	s.nativeStack = nil
	s.mu.Unlock()

	stopped := false
	if native != nil {
		s.note("localstack.native.stop")
		native.Stop(grace)
		stopped = true
	}
	// 引导器路径：native 为空时才会真正动它（两条路互斥）。
	if s.stopLauncher(grace) {
		stopped = true
	}
	return stopped
}

// resourcesDir 返回本次启动使用的 resources 目录。
func (s *Stack) resourcesDir() string {
	if strings.TrimSpace(s.opt.ResourcesDir) != "" {
		return s.opt.ResourcesDir
	}
	// 与 components 的 ResolveRuntime 保持同一来源：exe 同级 resources。
	return defaultResourcesDir()
}
