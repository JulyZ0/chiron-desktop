package api

import (
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/runtime"
	"github.com/JulyZ0/chiron-desktop/internal/scoop"
)

var (
	scoopServiceMu       sync.Mutex
	scoopServiceInstance *scoop.Service
	scoopServiceErr      error
)

// sharedScoopService 惰性构造进程内唯一的 Scoop 服务。
//
// 与受管运行时共用 DataDir 与 runtime_installs；即使运行时清单缺失，
// 也直接用 PGStore，保证 Scoop 应用仍能安装与绑定。
func sharedScoopService() *scoop.Service {
	scoopServiceMu.Lock()
	defer scoopServiceMu.Unlock()
	if scoopServiceInstance != nil {
		return scoopServiceInstance
	}
	pool := db.ReadPool()
	if pool == nil {
		scoopServiceErr = errors.New("数据库未连接")
		return nil
	}
	var store runtime.Store
	if runtimeService := sharedRuntimeService(); runtimeService != nil {
		store = runtimeService.Store
	}
	if store == nil {
		store = runtime.NewPGStore(pool)
	}
	config := scoop.Config{
		DataDir:      runtime.DefaultDataDir(),
		VendorPath:   resourceOrEnv("CHIRON_SCOOP_VENDOR", "scoop/scoop-vendor.zip"),
		MinGitPath:   resourceOrEnv("CHIRON_SCOOP_MINGIT", "scoop/mingit.zip"),
		SevenZipPath: resourceOrEnv("CHIRON_SCOOP_7ZR", "scoop/7zr.exe"),
	}.WithDefaults()
	scoopServiceInstance = scoop.NewService(
		config,
		newScoopRunner(config),
		store,
		scoop.NewPGBucketStore(pool),
	)
	scoopServiceErr = nil
	return scoopServiceInstance
}

// newScoopRunner 构造 Scoop 子进程执行器。
//
// 默认走低完整性（low_il）：安装器是第三方 PowerShell + 7z + git，只有把
// 写权限收进私有 Scoop 根里才谈得上"可控"。low_il 不可用时由 Runner 显式
// 降级到 Job Object（medium），并把原因写进状态页——不会静默。
//
// CHIRON_SCOOP_LOW_IL=0 是唯一关掉它的方式（状态页会写明"已关闭"）。
func newScoopRunner(config scoop.Config) *scoop.Runner {
	lowIntegrity := true
	switch strings.ToLower(strings.TrimSpace(os.Getenv(scoop.LowIntegrityEnv))) {
	case "0", "false", "no", "off":
		lowIntegrity = false
	}
	return &scoop.Runner{
		Timeout:      20 * time.Minute,
		LowIntegrity: lowIntegrity,
		Cwd:          config.Root(),
		// 低完整性进程必须写得进这些目录，否则解包阶段就 Access denied。
		AllowWrite: []string{
			config.Root(),
			config.AppsDir(),
			config.BucketsDir(),
			config.CacheDir(),
			config.TempDir(),
			config.PersistDir(),
			config.ShimsDir(),
		},
	}
}

func scoopServiceUnavailableReason() string {
	scoopServiceMu.Lock()
	defer scoopServiceMu.Unlock()
	if scoopServiceErr == nil {
		return "Scoop 服务未初始化"
	}
	return scoopServiceErr.Error()
}

// resourceOrEnv 优先用显式环境变量，其次找安装包 resources/ 下的随包资源。
// 两者都没有时返回空串，bootstrap 会在 Status 里明确报 vendor_missing。
func resourceOrEnv(envName, rel string) string {
	if value := strings.TrimSpace(os.Getenv(envName)); value != "" {
		return value
	}
	return config.ResourcePath(rel)
}
