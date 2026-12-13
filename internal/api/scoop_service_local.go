package api

import (
	"errors"
	"os"
	"strings"
	"sync"
	"time"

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
		DataDir:    runtime.DefaultDataDir(),
		VendorPath: strings.TrimSpace(os.Getenv("CHIRON_SCOOP_VENDOR")),
		MinGitPath: strings.TrimSpace(os.Getenv("CHIRON_SCOOP_MINGIT")),
	}
	scoopServiceInstance = scoop.NewService(
		config,
		&scoop.Runner{Timeout: 20 * time.Minute},
		store,
		scoop.NewPGBucketStore(pool),
	)
	scoopServiceErr = nil
	return scoopServiceInstance
}

func scoopServiceUnavailableReason() string {
	scoopServiceMu.Lock()
	defer scoopServiceMu.Unlock()
	if scoopServiceErr == nil {
		return "Scoop 服务未初始化"
	}
	return scoopServiceErr.Error()
}
