package api

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/runtime"
)

var (
	runtimeServiceMu       sync.Mutex
	runtimeServiceInstance *runtime.Service
)

// sharedRuntimeService 惰性构造进程内唯一的运行时服务。
//
// 数据库未连接或清单缺失时返回 nil：调用方回落到系统解释器，
// 管理 API 返回 runtime.store_unavailable，而不是 panic。
func sharedRuntimeService() *runtime.Service {
	runtimeServiceMu.Lock()
	defer runtimeServiceMu.Unlock()
	if runtimeServiceInstance != nil {
		return runtimeServiceInstance
	}
	pool := db.ReadPool()
	if pool == nil {
		return nil
	}
	index, err := runtime.LoadIndex(config.ResourcePath("runtimes/index.json"))
	if err != nil {
		return nil
	}
	service := runtime.NewService(runtime.NewPGStore(pool), index, runtime.DefaultDataDir())
	runtimeServiceInstance = service

	// 启动清理：上次中断留下的 installing 行、.download 与 .staging 残留。
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := service.Cleanup(ctx); err != nil {
			slog.Warn("运行时启动清理失败", "error", err)
		}
	}()
	return service
}
