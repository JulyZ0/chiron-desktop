// chiron-desktop 是重构后的单入口桌面壳（Wails v3.1.0 + 内嵌 WebView2）。
//
// P2 完成后，壳承担 Electron 的全部职责：窗口生命周期（2a）、本地栈编排（2b）、
// 安全与凭据（2c）。网关与 Python 引擎仍作为子进程，由 stack 组拉起。
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/JulyZ0/chiron-desktop/assets/appicon"
	"github.com/JulyZ0/chiron-desktop/internal/agent"
	agentapi "github.com/JulyZ0/chiron-desktop/internal/api"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/shell/api"
	"github.com/JulyZ0/chiron-desktop/internal/shell/capabilities"
	"github.com/JulyZ0/chiron-desktop/internal/shell/device"
	"github.com/JulyZ0/chiron-desktop/internal/shell/gatewayboot"
	"github.com/JulyZ0/chiron-desktop/internal/shell/gatewaybridge"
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
	// 同一来源上开一条只写诊断通道：前端把自身状态写进 startup.log。
	// 桥接与 apiUrl 都失效时，同源请求仍然能到，这是唯一可靠的观测点。
	assets = withFrontendDiagnostics(assets)

	cfg := loadDesktopConfig()
	slog.Info("starting", "version", cfg.Version, "mode", cfg.Mode, "apiUrl", cfg.APIURL)

	stackSvc := &stack.Service{}
	gwSvc := gatewaybridge.NewService()
	streamSvc := gatewaybridge.NewStreamService()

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
	services = append(services, application.NewService(gwSvc))
	services = append(services, application.NewService(streamSvc))
	services = append(services, application.NewService(&backendBootstrap{stack: stackSvc, gateway: gwSvc, stream: streamSvc}))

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
		// Icon 是运行时图标：Windows 上落到每个窗口的 WM_SETICON(ICON_BIG)
		// （pkg/application/webview_window_windows.go:661-672，options.Icon 优先于
		// exe 里的 RT_ICON 资源），macOS/Linux 由 app.SetIcon 走同一份字节。
		// 只管窗口与任务栏；资源管理器里 exe 的文件图标来自 build 期的 .syso，
		// 见 Taskfile.yml 的 generate:syso 与 cmd/chiron-desktop/build/app.manifest。
		Icon: appicon.PNG,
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

// recordFailure 把启动失败的原因写进 <userData>/logs/startup.log。
//
// 为什么必须落盘：`gateway not ready` 是前端能看到的唯一信息，而真正的原因
// （缺 PG/Redis、端口占用、schema 不匹配、安装包资源不全）只在 stderr 里。
// 用户装完打开就报错，却拿不到 stderr——这是产品缺陷，不是用户的问题。
// 日志路径固定、追加写入，出问题时让用户直接把这个文件发过来即可。
// recordFailure 把启动失败写进 startup.log（同目录下唯一能被用户找到的日志）。
func (b *backendBootstrap) recordFailure(stage, detail string) {
	b.appendStartupLog(stage, detail)
	slog.Warn("startup failure recorded", "stage", stage)
}

// recordNote 记录一条启动期事实（非错误）。
//
// 为什么需要它：健康页把 postgres/redis 判成"离线"时，用户只有一句结论可看，
// 分不清是"真的没连上"还是"健康检查看错了对象"。启动时把依赖的真实状态写一行，
// 排障就不必再靠猜。
func (b *backendBootstrap) recordNote(stage, detail string) {
	b.appendStartupLog(stage, detail)
}

// resourceDir 返回随包资源目录（<exe目录>/resources）。
//
// 内置能力（ripgrep / cua-driver）都在这里；capabilities 服务靠它判断
// "随包内置"到底是真是假，而不是照抄清单里的 bundled 标记。
func resourceDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(exe), "resources")
}

// describeComponentWiring 描述健康检查所依赖的几个全局对象的实际状态。
func describeComponentWiring() string {
	return fmt.Sprintf("db.Pool=%v db.Router=%v db.Redis=%v",
		db.Pool != nil, db.Router != nil, db.Redis != nil)
}

func (b *backendBootstrap) appendStartupLog(stage, detail string) {
	dir := filepath.Join(b.stack.UserDataDir(), "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		slog.Warn("startup log dir unavailable", "err", err)
		return
	}
	path := filepath.Join(dir, "startup.log")
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		slog.Warn("startup log open failed", "path", path, "err", err)
		return
	}
	defer func() { _ = file.Close() }()
	stamp := time.Now().Format(time.RFC3339)
	_, _ = fmt.Fprintf(file, "%s [%s] %s\n", stamp, stage, detail)
}

// describeBackendFailure 把 StartLocalBackend 返回的 map 压成一行可读文本。
func describeBackendFailure(result map[string]any) string {
	reason, _ := result["reason"].(string)
	message, _ := result["message"].(string)
	code, _ := result["code"].(string)
	if reason == "" && message == "" {
		return fmt.Sprintf("%v", result)
	}
	if code != "" {
		return code + ": " + message
	}
	return reason + ": " + message
}

// backendBootstrap 在 Wails 装配完成后拉起本地栈与进程内网关。
//
// Wails v3 没有公开的 OnStartup 回调，ServiceStartup 是唯一「应用就绪、事件出口
// 可用」的时机。启动放到 goroutine：整条栈要等 PostgreSQL / Redis / 引擎逐个 ready，
// 不能占住首帧。
//
// 失败只记日志、不退出：后端不可用时窗口仍然可用（前端显示连接失败），
// 与重构前 Electron 的表现一致。结构体无导出方法，因此不会进绑定表。
type backendBootstrap struct {
	stack   *stack.Service
	gateway *gatewaybridge.Service
	stream  *gatewaybridge.StreamService
	// placeholder 持有回环 HTTP 监听（分享页 + 远程 API 的唯一入口），
	// 生命周期与进程一致，由 ServiceShutdown 关闭。
	placeholder *placeholderServer
	// startedAt 用于退出报告里的运行时长；零值表示启动回调还没跑到。
	startedAt time.Time
}

func (b *backendBootstrap) ServiceStartup(ctx context.Context, _ application.ServiceOptions) error {
	b.startedAt = time.Now()
	go func() {
		// 先占住网关端口再拉栈：引擎与知识库在启动期就会连 GATEWAY_INTERNAL_URL，
		// 端口上没人监听时它们拿到的是「连接被拒」并直接退出（实测 code=1）。
		// 占位 handler 返回 503，让它们看到「还没就绪」而不是「没人」。
		//
		// 这是个环：网关 handler 树需要引擎地址才能构建，而引擎启动需要网关端口可达。
		// 用占位监听器把环拆开。
		// 端口用 ReserveListener：绑定并**持有**监听器。
		// 早先用 PickFreePort（绑了就关）再让 placeholder 重新绑，中间那段
		// 窗口里 PG/Redis 可能抢走同一个号；而 placeholder 绑失败只打日志，
		// 调用方照样继续启动——于是 runtime-state 里的端口根本没人监听，
		// 分享链接与远程连接全部失败。
		listener, port, err := stack.ReserveListener(0, 0)
		if err != nil {
			slog.Error("gateway port unavailable", "err", err)
			b.recordFailure("port", err.Error())
			return
		}
		// 真实端口一确定就告诉资产注入层：前端 baseURL 必须指向**实际在监听**的地址，
		// 不能依赖任何写死的默认端口（历史故障：写死 8080 → 全部请求打空）。
		setLiveAPIURL(fmt.Sprintf("http://%s", net.JoinHostPort(stack.DefaultHost, strconv.Itoa(port))))
		// 前端诊断的落点：复用启动日志（打包后唯一可读的日志）。
		setDiagnosticLogPath(filepath.Join(b.stack.UserDataDir(), "logs", "startup.log"))
		placeholder := startPlaceholder(listener)
		// 首选端口被占用时静默顺延会让"远程服务地址"悄悄变化，用户无从得知。
		// 记一行启动事实，排障时能直接看出来。
		if port != stack.DefaultPreferredBasePort {
			b.recordNote("gateway-port-fallback", fmt.Sprintf(
				"首选端口 %d 被占用，改用 %d；远程连接地址会随之变化",
				stack.DefaultPreferredBasePort, port))
		}
		// 监听器必须活到应用退出，不能在这里 defer 关掉。
		//
		// 早先 `defer placeholder.Shutdown()` 写在这个启动协程里：启动流程一
		// 结束（日志打出 gateway:ready）监听就被关闭，于是回环 HTTP 口从开机
		// 第二秒起就不存在——分享链接/浏览器访问必然"拒绝连接"，而 UI 因为
		// 走 Wails 桥、不经 TCP 所以看不出异常。关闭改到 ServiceShutdown。
		b.placeholder = placeholder

		// SkipGateway：网关不再 spawn 子进程，handler 树在本进程内构建。
		result := b.stack.StartLocalBackend(stack.StartOptions{SkipGateway: true, Port: port})
		if ok, _ := result["ok"].(bool); !ok {
			slog.Warn("local backend unavailable", "result", result)
			b.recordFailure("local-stack", describeBackendFailure(result))
			return
		}

		// 上次还原没走完：只告警并保留意图文件，交给恢复界面/用户确认。
		// 自动重放会覆盖用户之后的新改动，比留下一条提示更危险。
		if intent := agentapi.PendingCheckpointRestore(); intent != nil {
			slog.Warn("检测到未完成的检查点还原，请先确认工作区状态",
				"checkpoint", intent.CheckpointID, "root", intent.Root,
				"age_s", intent.AgeSeconds())
		}

		// 网关环境变量原本塞给被 spawn 的子进程；现在塞回本进程，让 gatewayboot
		// 走 config.Load()。MIGRATIONS_DIR / CHIRON_WEB_ROOT / STORAGE_ROOT 都在里面——
		// 漏了 MIGRATIONS_DIR 会伪装成「数据库 schema 校验失败」，一行 SQL 都没执行到。
		if env, ok := result["gatewayEnv"].(map[string]string); ok {
			for k, v := range env {
				if setErr := os.Setenv(k, v); setErr != nil {
					slog.Warn("gateway env not applied", "key", k, "err", setErr)
				}
			}
		} else {
			slog.Warn("stack 未返回 gatewayEnv，网关可能按缺失的配置启动")
		}

		// 能力安装器：清单内嵌进二进制，安装根在数据目录下。
		//
		// 路径必须是 <userData>/local/capabilities：UserDataDir() 返回的是用户数据
		// 根（…\Chiron），而应用本地数据统一放在 local/ 下（skills / plugins /
		// media 都在那里）。写错层级的后果是目录建到用户根上，卸载/清理逻辑扫不到。
		// 注入时机也要晚于栈启动（此前 UserDataDir() 为空）、早于网关构建。
		agentapi.SetCapabilityService(capabilities.NewService(
			filepath.Join(b.stack.UserDataDir(), "local", "capabilities"),
			resourceDir()))

		gw, err := gatewayboot.Build(gatewayboot.Options{LifecycleCtx: ctx})
		if err != nil {
			// 带上步骤名：前端要能说清是 postgres / redis / schema / config 哪一步挂的。
			step := gatewayboot.Step(err)
			slog.Error("gateway boot failed", "step", step, "err", err)
			b.recordFailure("gateway:"+step, err.Error())
			return
		}

		// 检查点 GC：启动先跑一次，之后每天一次；读不到引用集时只记日志，
		// 绝不因为清理任务失败而阻断网关。
		agentapi.StartCheckpointMaintenance(ctx)

		// /ws/device-fs 是全网关唯一一条 WebSocket。桥没有 Hijacker，gorilla 的 Upgrade
		// 会直接写一个普通 500（ErrUpgrade 根本不触发，因为没有任何 handler 走到 101）。
		// 2d 组已把 device-fs 改成绑定方法，这里让残留调用看到明确的 410，
		// 而不是伪装成服务端内部错误。
		gatewayHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/ws/") {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusGone)
				_, _ = w.Write([]byte(
					`{"error":"websocket endpoints are unavailable in-process; device-fs is exposed as a binding"}`))
				return
			}
			gw.Handler().ServeHTTP(w, r)
		})

		// 分享页必须能在浏览器里打开：`/s/<token>` 是前端路由，网关本身没有这条路径。
		// 桌面版没有 web_root 目录，所以把壳里内嵌的 dist 挂到同一个真 HTTP 口上，
		// API 前缀照旧交给网关（见 api.SPAOnFS 的注释）。
		//
		// 挂不上只降级、不退出：分享链接会退化成「只有窗口内能看」，
		// 而整个本地栈不该因为一个可选功能起不来。
		var serveHTTP http.Handler = gatewayHandler
		if dist, distErr := embeddedSPAFS(); distErr != nil {
			slog.Warn("share page unavailable: embedded dist not usable", "err", distErr)
		} else if withSPA, wrapErr := agentapi.SPAOnFS(serveHTTP, dist); wrapErr != nil {
			slog.Warn("share page unavailable: SPA fallback not mounted", "err", wrapErr)
		} else {
			serveHTTP = withSPA
			slog.Info("share page mounted on loopback gateway", "path_prefix", "/s/")
		}

		b.gateway.SetBridge(gatewaybridge.New(serveHTTP))
		b.stream.SetHub(gw.Hub())
		placeholder.SetHandler(serveHTTP)
		b.recordNote("gateway:ready", describeComponentWiring())
		slog.Info("gateway ready (in-process)", "port", port)
	}()
	return nil
}

// placeholderServer 在网关 handler 树构建完成前占住端口。
//
// 监听一旦建立就不会断开：handler 从「总是 503」原子切换到真实网关。引擎与知识库
// 因此在启动期看到的是可重试的 503，而不是 connection refused。
type placeholderServer struct {
	srv  *http.Server
	mu   sync.RWMutex
	next http.Handler
}

func startPlaceholder(listener net.Listener) *placeholderServer {
	p := &placeholderServer{}
	addr := listener.Addr().String()
	p.srv = &http.Server{
		Addr:              addr,
		ReadHeaderTimeout: 10 * time.Second,
		MaxHeaderBytes:    64 << 10,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p.mu.RLock()
			h := p.next
			p.mu.RUnlock()
			if h != nil {
				h.ServeHTTP(w, r)
				return
			}
			// 健康探针在启动期也回 200：引擎与知识库会拿它决定要不要继续启动，
			// 回 503 会让它们认为「网关不健康」并退出（实测 engine code=1）。
			switch r.URL.Path {
			case "/health", "/healthz", "/ready", "/ping", "/v1/system/health":
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"status":"starting","degraded":true}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"gateway starting"}`))
		}),
	}
	// 监听器由调用方持有并已绑定：这里直接 Serve，不再自己 bind。
	// 既没有 TOCTOU 窗口，也不会出现"绑失败但调用方毫不知情"（此前正是它
	// 导致 runtime-state 里的端口没人监听）。
	go func() {
		if serveErr := p.srv.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			slog.Error("placeholder gateway server failed", "addr", addr, "err", serveErr)
		}
	}()
	return p
}

// SetHandler 把占位替换成真实网关 handler（同一棵 handler 树，引擎回调也走它）。
func (p *placeholderServer) SetHandler(h http.Handler) {
	p.mu.Lock()
	p.next = h
	p.mu.Unlock()
}

// Shutdown 停掉监听。
func (p *placeholderServer) Shutdown() {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = p.srv.Shutdown(shutdownCtx)
}

func (b *backendBootstrap) ServiceShutdown() error {
	if b.placeholder != nil {
		b.placeholder.Shutdown()
		b.placeholder = nil
	}
	b.writeExitReport()
	return nil
}

// writeExitReport 在退出时落一份 atexit 崩溃报告。
//
// 正常退出也写：它记录「这次运行到哪」，下次启动看不到报告才是硬崩溃
// （进程被直接杀掉时来不及写）。写失败只告警，不阻止退出。
func (b *backendBootstrap) writeExitReport() {
	if b.stack == nil {
		return
	}
	logDir := agent.ResolveCrashLogDir(agent.CrashLogDirOptions{DataDir: b.stack.UserDataDir()})
	now := time.Now()
	path := agent.CrashReportPath(logDir, now, os.Getpid(), func(candidate string) bool {
		_, err := os.Stat(candidate)
		return err == nil
	})
	uptime := 0.0
	if !b.startedAt.IsZero() {
		uptime = time.Since(b.startedAt).Seconds()
	}
	report := agent.BuildCrashReport(agent.CrashReportInput{
		Kind:          "atexit",
		Timestamp:     now.UTC().Format(time.RFC3339Nano),
		PID:           os.Getpid(),
		UptimeSeconds: uptime,
		Runtime:       runtime.Version(),
		Platform:      runtime.GOOS + "/" + runtime.GOARCH,
		Argv0:         os.Args[0],
	})
	if err := agent.AtomicWriteCrashFile(path, report); err != nil {
		slog.Warn("崩溃报告写入失败", "path", path, "err", err)
	}
}
