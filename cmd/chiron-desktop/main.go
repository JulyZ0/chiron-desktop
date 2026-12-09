// chiron-desktop 是重构后的单入口桌面壳（Wails v3.1.0 + 内嵌 WebView2）。
//
// P2 完成后，壳承担 Electron 的全部职责：窗口生命周期（2a）、本地栈编排（2b）、
// 安全与凭据（2c）。网关与 Python 引擎仍作为子进程，由 stack 组拉起。
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/JulyZ0/chiron-desktop/internal/shell/api"
	"github.com/JulyZ0/chiron-desktop/internal/shell/device"
	"github.com/JulyZ0/chiron-desktop/internal/shell/ops"
	"github.com/JulyZ0/chiron-desktop/internal/shell/secure"
	"github.com/JulyZ0/chiron-desktop/internal/shell/stack"
	"github.com/JulyZ0/chiron-desktop/internal/shell/webview"
	"github.com/JulyZ0/chiron-desktop/internal/shell/window"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "chiron-desktop: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	// 先装配资源再建应用：dist 不可用时在这里就失败，不留下白屏窗口。
	assets, err := newAssetHandler()
	if err != nil {
		return err
	}

	cfg := loadDesktopConfig()
	slog.Info("starting", "version", cfg.Version, "mode", cfg.Mode, "apiUrl", cfg.APIURL)

	stackSvc := &stack.Service{}

	// 必须在 ops.Services() 之前注入：擦除本地数据前要先把 PG/Redis/网关/引擎停住，
	// 否则文件被占用删不掉。StopBackend 走 stack 的 ServiceShutdown 同一条路径。
	// SwitchMode 暂留 ops 的兜底实现（写模式 + 重启）：接 2c 的 ModeService.SetMode
	// 需要 secure 包暴露实例访问器，留到 P3 收口时一起做。
	ops.Configure(ops.Options{
		StopBackend: func() error { return stackSvc.ServiceShutdown() },
	})

	services := []application.Service{application.NewService(&api.Probe{})}
	services = append(services, window.Services()...)
	services = append(services, secure.Services()...)
	services = append(services, device.Services()...)
	services = append(services, ops.Services()...)
	services = append(services, webview.Services()...)
	services = append(services, application.NewService(stackSvc))
	services = append(services, application.NewService(&backendBootstrap{stack: stackSvc}))

	app := application.New(desktopOptions(services, assets))

	app.Window.NewWithOptions(window.MainWindowOptions())

	return app.Run()
}

// desktopOptions 构造 Wails 选项。
//
// webview.WireOptions 必须在 New 之前调用：它装上 RawMessageHandler，
// 给「对非本窗口 webview 执行 JS」提供一条与 origin 无关的结果回送通道
// （G6 的第二条通道），不接则只剩 loopback HTTP 一条路。
func desktopOptions(services []application.Service, assets http.Handler) application.Options {
	opts := application.Options{
		Name:           "Chiron",
		Description:    "Chiron AI Agent 工作平台",
		Services:       services,
		Assets:         application.AssetOptions{Handler: assets},
		SingleInstance: window.SingleInstance(),
		Windows: application.WindowsOptions{
			// 2a 组接管了「关闭收托盘」，关掉最后一个窗口不再直接退出。
			DisableQuitOnLastWindowClosed: true,
		},
		ErrorHandler: func(err error) {
			slog.Error("wails error", "err", err)
		},
		WarningHandler: func(message string) {
			slog.Warn("wails warning", "msg", message)
		},
	}
	// CDP 只给调试用：开了它，任何本地进程都能连上来控制页面。
	// WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS 这条路被 Wails 的
	// preventEnvAndRegistryOverrides() 清空了，只能走这里。
	if os.Getenv("CHIRON_CDP") == "1" {
		opts.Windows.AdditionalBrowserArgs = []string{"--remote-debugging-port=0"}
		slog.Warn("CDP 已开启（CHIRON_CDP=1），仅用于调试")
	}
	webview.WireOptions(&opts)
	return opts
}

// backendBootstrap 在 Wails 装配完成后拉起本地栈。
//
// Wails v3 没有公开的 OnStartup 回调，ServiceStartup 是唯一「应用就绪、事件出口
// 可用」的时机。启动放到 goroutine：整条栈要等 PostgreSQL / Redis / 网关 / 引擎
// 逐个 ready，不能占住首帧。
//
// 失败只记日志、不退出：后端不可用时窗口仍然可用（前端显示连接失败），
// 与重构前 Electron 的表现一致。结构体无导出方法，因此不会进绑定表。
type backendBootstrap struct {
	stack *stack.Service
}

func (b *backendBootstrap) ServiceStartup(context.Context, application.ServiceOptions) error {
	go func() {
		result := b.stack.StartLocalBackend(stack.StartOptions{})
		if ok, _ := result["ok"].(bool); !ok {
			slog.Warn("local backend unavailable", "result", result)
		}
	}()
	return nil
}

func (b *backendBootstrap) ServiceShutdown() error { return nil }
