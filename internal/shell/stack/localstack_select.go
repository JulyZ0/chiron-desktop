package stack

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// 本地栈只有一种实现：Go native（本文件 + localstack.go）。
// Python 引导器（desktop-local/app/launcher.py）已随运行时一起移除，
// 不再保留回退路径——缺少内置 PG/Redis 时直接报错，避免选择不确定的端口。

// LocalStackModeAuto / Native 是 LocalStackMode 的取值。
const (
	LocalStackModeAuto   = ""
	LocalStackModeNative = "native"
)

// LocalStackPaths 记录"这次实际走了哪条路"。
const (
	// LocalStackPathNative 是 Go 原生栈（PG/Redis 由 Go 直接拉起）。
	LocalStackPathNative = "native"
)

// useNativeLocalStack 判断这次启动能否走 Go native。
//
// 返回 false 时 startLocalStack 会给出具体缺什么；这里不再回退 Python。
func (s *Stack) useNativeLocalStack() bool {
	mode := strings.ToLower(strings.TrimSpace(s.opt.LocalStackMode))
	switch mode {
	case LocalStackModeNative:
		// 强制原生：即使二进制缺失也尝试，由 startNativeLocalStack 报具体错误。
		return true
	case LocalStackModeAuto:
	default:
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

// startLocalStack 拉起 Go 原生本地栈。
func (s *Stack) startLocalStack(ctx context.Context) (LauncherInfo, error) {
	if !s.useNativeLocalStack() {
		resources := s.opt.ResourcesDir
		if resources == "" {
			resources = s.resourcesDir()
		}
		return LauncherInfo{}, fmt.Errorf(
			"内置 PostgreSQL/Redis 不可用（%s）：Python 引导器已移除，"+
				"请使用包含 resources/pg 与 resources/redis 的完整安装包",
			describeNativeUnavailable(resources))
	}
	info, err := s.startNativeLocalStack(ctx)
	if err != nil {
		return info, err
	}
	s.setLocalStackPath(LocalStackPathNative)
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

// stopLocalStack 停止 Go 原生本地栈。
func (s *Stack) stopLocalStack(grace time.Duration) bool {
	s.mu.Lock()
	native := s.nativeStack
	s.nativeStack = nil
	s.mu.Unlock()

	if native == nil {
		return false
	}
	s.note("localstack.native.stop")
	native.Stop(grace)
	return true
}

// resourcesDir 返回本次启动使用的 resources 目录。
func (s *Stack) resourcesDir() string {
	if strings.TrimSpace(s.opt.ResourcesDir) != "" {
		return s.opt.ResourcesDir
	}
	// 与 gateway/安装器保持同一来源：exe 同级 resources。
	return defaultResourcesDir()
}
