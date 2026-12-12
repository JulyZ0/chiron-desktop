// chiron-sandbox 是 `sandbox-service/service.py` 的 Go 替代实现。
//
// 契约与原服务一致（见 internal/sandbox 的注释），部署用的环境变量名也一致：
//
//	INTERNAL_TOKEN                 内部令牌（未配置时所有请求 503）
//	SANDBOX_MAX_INFLIGHT           并发执行上限（默认 8）
//	SANDBOX_QUEUE_TIMEOUT_SECONDS  排队超时（默认 30）
//	SANDBOX_LISTEN                 监听地址（默认 127.0.0.1:8765）
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/sandbox"
)

func main() {
	cfg := sandbox.ConfigFromEnv()
	if cfg.Token == "" {
		slog.Warn("INTERNAL_TOKEN 未配置：所有请求都会返回 503（与 Python 版行为一致）")
	}

	service := sandbox.New(sandbox.Options{
		Token:        cfg.Token,
		MaxInflight:  cfg.MaxInflight,
		QueueTimeout: cfg.QueueTimeout,
	})
	server := &http.Server{
		Addr:              cfg.Addr,
		Handler:           service.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}

	lifecycle, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		slog.Info("chiron-sandbox listening", "addr", cfg.Addr, "max_inflight", cfg.MaxInflight)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("sandbox: 监听失败", "error", err)
			stop()
		}
	}()

	<-lifecycle.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdownCtx)
	slog.Info("chiron-sandbox stopped")
}
