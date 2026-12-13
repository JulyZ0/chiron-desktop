package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/runtime"
)

var (
	runtimeServiceMu       sync.Mutex
	runtimeServiceInstance *runtime.Service
	runtimeServiceErr      error
)

// sharedRuntimeService 惰性构造进程内唯一的运行时服务。
//
// 数据库未连接或清单缺失时返回 nil，但会记录具体原因：
// 管理 API 通过 runtimeServiceUnavailableReason 把它返回给调用方，
// 不再表现为「页面空白但没有任何报错」。
func sharedRuntimeService() *runtime.Service {
	runtimeServiceMu.Lock()
	defer runtimeServiceMu.Unlock()
	if runtimeServiceInstance != nil {
		return runtimeServiceInstance
	}
	pool := db.ReadPool()
	if pool == nil {
		runtimeServiceErr = errors.New("数据库未连接")
		return nil
	}
	indexPath := strings.TrimSpace(os.Getenv("CHIRON_RUNTIME_INDEX"))
	if indexPath == "" {
		indexPath = config.ResourcePath("runtimes/index.json")
	}
	if indexPath == "" {
		runtimeServiceErr = fmt.Errorf(
			"未找到 runtimes/index.json（查找根：%s）；设置 CHIRON_RUNTIME_INDEX，或把清单放到 resources/runtimes/index.json",
			strings.Join(config.ResourceRoots(), ", "))
		slog.Error("运行时索引缺失，管理 API 不可用", "error", runtimeServiceErr)
		return nil
	}
	index, err := runtime.LoadIndex(indexPath)
	if err != nil {
		runtimeServiceErr = fmt.Errorf("加载运行时清单 %s 失败：%w", indexPath, err)
		slog.Error("运行时索引不可用", "path", indexPath, "error", err)
		return nil
	}
	service := runtime.NewService(runtime.NewPGStore(pool), index, runtime.DefaultDataDir())
	runtimeServiceInstance = service
	runtimeServiceErr = nil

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

// runtimeServiceUnavailableReason 返回管理 API 可以直接展示的原因。
func runtimeServiceUnavailableReason() string {
	runtimeServiceMu.Lock()
	defer runtimeServiceMu.Unlock()
	if runtimeServiceErr == nil {
		return "运行时服务未初始化"
	}
	return runtimeServiceErr.Error()
}
