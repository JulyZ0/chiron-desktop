package webview

// 2e 组的唯一对外结构体：浏览器视图的 6 条 channel（inventory-ipc.md #55-#60）。
//
// 与 2a/2c 的接线方式一致：聚合入口只做一件事——
//
//	services = append(services, webview.Services()...)
//
// 另外导出三个可选的接线点（不接也能编译能跑，但会少一条更稳的通道或一项能力）：
//
//	webview.WireOptions(&opts)   // 装 RawMessageHandler，让 JS 结果多一条与 origin 无关的回送通道
//	webview.EngineEnv()          // 给 2b 的引擎环境注入 CHIRON_BROWSER_* 三个变量
//	webview.NewBrowserOps(...)   // 给 2d 的 device-fs 客户端处理 op=browser

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// 通道名与 inventory-ipc.md 第 1 节 #55-#60 逐字一致。
const (
	channelBrowserViewAttach        = "desktop:browser-view-attach"
	channelBrowserViewSetBounds     = "desktop:browser-view-set-bounds"
	channelBrowserViewSetVisible    = "desktop:browser-view-set-visible"
	channelBrowserViewNetworkPolicy = "desktop:browser-view-network-policy"
	channelBrowserViewDetach        = "desktop:browser-view-detach"
	channelBrowserViewStatus        = "desktop:browser-view-status"

	// highlightTokenBytes 抄自 main.cjs:482 的 crypto.randomBytes(24)。
	highlightTokenBytes = 24
	// cdpEndpointTimeout 是启动时找 CDP 端点的总预算（原实现 5s）。
	cdpEndpointTimeout = 5 * time.Second
)

// Service 是 2e 组的 Service。
type Service struct {
	mu        sync.Mutex
	app       *application.App
	bridge    *jsBridge
	host      *Host
	highlight *HighlightServer

	highlightToken string
	cdpEndpoint    string

	// lastNetworkPolicy 对应 main.cjs:528 的闭包变量：视图未 attach 时也要记住。
	lastNetworkPolicy string

	// cdpLookupTimeout 是启动时找 CDP 端点的预算（默认 5s，测试可缩短）。
	cdpLookupTimeout time.Duration
	// cdpValidate 覆盖端点探活（nil 时用 ProbeCDPEndpoint）。
	cdpValidate CDPValidateFunc

	startOnce sync.Once
	startErr  error
}

// New 返回一个未启动的 Service。
func New() *Service { return &Service{} }

// 接线契约：聚合入口用到的符号类型必须对得上（漂移在这里就编译失败）。
var (
	_ application.ServiceStartup  = (*Service)(nil)
	_ application.ServiceShutdown = (*Service)(nil)
	_ application.ServiceName     = (*Service)(nil)

	_ func() []application.Service = Services
)

// defaultService 是包级单例：Services() 与 WireOptions()/EngineEnv() 必须指向同一个实例。
var defaultService = New()

// Services 是聚合入口的接线点。
func Services() []application.Service {
	return []application.Service{application.NewService(defaultService)}
}

// ServiceName 让 Wails 的启动/关闭日志能认出这组。
func (s *Service) ServiceName() string { return "ChironBrowserView" }

// WireOptions 是可选的接线增强：装上 RawMessageHandler，让页面用
// window.chrome.webview.postMessage 回送 JS 结果（与 origin 无关，不受 CORS/PNA 影响）。
//
// 用法：
//
//	opts := application.Options{...}
//	webview.WireOptions(&opts)
//	app := application.New(opts)
//
// 不接也能跑：结果走 loopback HTTP（jsbridge.go 的两条通道同时打，谁先到用谁）。
func WireOptions(opts *application.Options) {
	if opts == nil {
		return
	}
	previous := opts.RawMessageHandler
	opts.RawMessageHandler = func(window application.Window, message string, origin *application.OriginInfo) {
		if bridge := defaultService.bridgeOrNil(); bridge != nil {
			bridge.AcceptRawMessage(message)
		}
		if previous != nil {
			previous(window, message, origin)
		}
	}
}

// ensureInfra 起 jsBridge 与 Host（幂等）。
func (s *Service) ensureInfra() (*Host, error) {
	s.startOnce.Do(func() {
		bridge, err := newJSBridge()
		if err != nil {
			s.startErr = err
			return
		}
		s.mu.Lock()
		s.bridge = bridge
		s.host = NewHost(newViewportFactory(Deps{Bridge: bridge, MainWindowName: mainWindowName}))
		s.mu.Unlock()
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.startErr != nil {
		return nil, s.startErr
	}
	return s.host, nil
}

func (s *Service) bridgeOrNil() *jsBridge {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bridge
}

func (s *Service) hostOrNil() *Host {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.host
}

// ServiceStartup 装配：起桥、挂 WindowRuntimeReady → 握手标记。
//
// 为什么要在 OnCreate 里挂：WindowRuntimeReady 是瞬时的，窗口建好之后再注册会错过它；
// WindowManager.OnCreate 在窗口 Run 之前回调，是唯一没有竞态的挂载点（实测见 _probe/EVT）。
func (s *Service) ServiceStartup(_ context.Context, _ application.ServiceOptions) error {
	s.mu.Lock()
	s.app = application.Get()
	app := s.app
	s.mu.Unlock()

	if app == nil {
		slog.Warn("browser view service 启动时没有 application，视图能力先挂空")
		return nil
	}
	if _, err := s.ensureInfra(); err != nil {
		slog.Error("browser view 基础设施启动失败：视图将不可用", "err", err)
		s.startErr = err
		return nil
	}

	app.Window.OnCreate(func(window application.Window) {
		name := window.Name()
		if len(name) < len(windowNamePrefix) || name[:len(windowNamePrefix)] != windowNamePrefix {
			return
		}
		bridge := s.bridgeOrNil()
		if bridge == nil {
			return
		}
		window.OnWindowEvent(events.Common.WindowRuntimeReady, func(*application.WindowEvent) {
			bridge.MarkReady(name)
		})
	})
	return nil
}

// ServiceShutdown 释放高亮服务、视图窗口与回环端口。
func (s *Service) ServiceShutdown() error {
	s.mu.Lock()
	highlight := s.highlight
	s.highlight = nil
	host := s.host
	bridge := s.bridge
	s.host = nil
	s.bridge = nil
	s.mu.Unlock()

	if highlight != nil {
		if err := highlight.Close(); err != nil {
			slog.Debug("highlight server close failed", "err", err)
		}
	}
	if host != nil {
		host.DestroyAll()
	}
	if bridge != nil {
		bridge.Close()
	}
	return nil
}

// ---- 6 条 channel 的绑定方法面 ----

// BrowserViewAttach 对应 desktop:browser-view-attach（main.cjs:538-545）。
//
// 原实现返回 {attached, webContentsId}；Wails 没有 webContents id，这里填视图窗口 id（G7）。
// 失败返回 error（Vue 侧 BrowserViewPanel.vue:84-87 会把消息显示在面板里）。
func (s *Service) BrowserViewAttach(rect Rect) (AttachResult, error) {
	host, err := s.ensureInfra()
	if err != nil {
		return AttachResult{}, err
	}
	window := s.mainWindow()
	result, err := host.Attach(MainHostID, rect, s.scaleFor(window))
	if err != nil {
		return AttachResult{}, err
	}
	// main.cjs:543 的 flushNetworkPolicy：attach 之后把之前记下的策略补发给视图。
	s.mu.Lock()
	policy := s.lastNetworkPolicy
	s.mu.Unlock()
	if policy != "" {
		host.SetNetworkPolicy(MainHostID, policy)
	}
	return result, nil
}

// BrowserViewSetBounds 对应 desktop:browser-view-set-bounds（main.cjs:547-551）。
func (s *Service) BrowserViewSetBounds(rect Rect) bool {
	host := s.hostOrNil()
	if host == nil {
		return false
	}
	return host.SetBounds(MainHostID, rect, s.scaleFor(s.mainWindow()))
}

// BrowserViewSetVisible 对应 desktop:browser-view-set-visible（main.cjs:553-563）。
func (s *Service) BrowserViewSetVisible(visible bool) bool {
	host := s.hostOrNil()
	if host == nil {
		return false
	}
	window := s.mainWindow()
	minimized := window != nil && window.IsMinimised()
	show := ShouldShowView(ViewState{
		Visible:   visible,
		Minimized: minimized,
		Bounds:    &Rect{Width: 1, Height: 1},
	})
	return host.SetVisible(MainHostID, show)
}

// BrowserViewSetNetworkPolicy 对应 desktop:browser-view-network-policy（main.cjs:565-569）。
//
// 差异（G8）：原实现把策略挂到 session.webRequest.onBeforeRequest 做请求级拦截；
// Wails 没有请求拦截钩子，这里只记录策略，执法点退到顶层导航（见 BrowserOps.Handle）。
//
// 与原实现一致的一点：策略存在 Service 上（对应 main.cjs:528 的闭包变量 lastNetworkPolicy），
// 视图还没 attach 时也记得住，attach 之后再补下发（main.cjs:529-532 的 flushNetworkPolicy）。
func (s *Service) BrowserViewSetNetworkPolicy(policy string) bool {
	if policy == "" {
		policy = defaultNetworkPolicy
	}
	s.mu.Lock()
	s.lastNetworkPolicy = policy
	host := s.host
	s.mu.Unlock()
	if host == nil {
		return false
	}
	return host.SetNetworkPolicy(MainHostID, policy)
}

// BrowserViewDetach 对应 desktop:browser-view-detach（main.cjs:571-575）。
func (s *Service) BrowserViewDetach() bool {
	host := s.hostOrNil()
	if host == nil {
		return false
	}
	detached, err := host.Detach(MainHostID)
	if err != nil {
		slog.Warn("browser view detach failed", "err", err)
		return false
	}
	return detached
}

// BrowserViewStatus 对应 desktop:browser-view-status（main.cjs:629-637）。
func (s *Service) BrowserViewStatus() StatusResult {
	host := s.hostOrNil()
	if host == nil {
		return StatusResult{}
	}
	return host.Status(MainHostID)
}

func (s *Service) mainWindow() application.Window {
	s.mu.Lock()
	app := s.app
	s.mu.Unlock()
	if app == nil {
		app = application.Get()
		s.mu.Lock()
		s.app = app
		s.mu.Unlock()
	}
	if app == nil {
		return nil
	}
	window, ok := app.Window.GetByName(mainWindowName)
	if !ok {
		return nil
	}
	return window
}

// scaleFor 返回 CSS px → 物理 px 的换算因子。
//
// zoom 取窗口缩放，scale 优先用「物理尺寸/逻辑尺寸」的实测比值（最贴近 Win32 坐标），
// 拿不到再退回屏幕 ScaleFactor。
func (s *Service) scaleFor(window application.Window) Scale {
	scale := Scale{Zoom: 1, ScaleFactor: 1}
	if window == nil {
		return scale
	}
	if zoom := window.GetZoom(); zoom > 0 {
		scale.Zoom = zoom
	}
	bounds := window.Bounds()
	// PhysicalBounds 只在 *WebviewWindow 上（不在 Window 接口里）。
	if webviewWindow, ok := window.(*application.WebviewWindow); ok && bounds.Width > 0 {
		if physical := webviewWindow.PhysicalBounds(); physical.Width > 0 {
			scale.ScaleFactor = float64(physical.Width) / float64(bounds.Width)
			return scale
		}
	}
	if screen, err := window.GetScreen(); err == nil && screen != nil && screen.ScaleFactor > 0 {
		scale.ScaleFactor = float64(screen.ScaleFactor)
	}
	return scale
}

// ---- 引擎环境与高亮服务 ----

// EnsureHighlightServer 起高亮服务（幂等），返回对外地址与 token。
func (s *Service) EnsureHighlightServer() (url string, token string, err error) {
	s.mu.Lock()
	if s.highlight != nil {
		server := s.highlight
		s.mu.Unlock()
		return server.URL, server.Token, nil
	}
	if s.highlightToken == "" {
		buf := make([]byte, highlightTokenBytes)
		if _, readErr := rand.Read(buf); readErr == nil {
			s.highlightToken = hex.EncodeToString(buf)
		}
	}
	token = s.highlightToken
	s.mu.Unlock()

	server, err := StartHighlightServer(HighlightServerOptions{
		Token:       token,
		OnHighlight: s.handleHighlight,
	})
	if err != nil {
		return "", "", err
	}
	s.mu.Lock()
	s.highlight = server
	s.mu.Unlock()
	return server.URL, server.Token, nil
}

// handleHighlight 对应 main.cjs:483-492 的 onHighlight：
// 没有视图 → {skipped:'no-view'}；执行出错 → {skipped:'error'}（都不算失败）。
func (s *Service) handleHighlight(request HighlightRequest) (any, error) {
	host := s.hostOrNil()
	if host == nil || host.View(MainHostID) == nil {
		return map[string]any{"skipped": "no-view"}, nil
	}
	raw, err := host.ExecuteJavaScript(MainHostID, BuildHighlightScript(HighlightInput{
		Selector: request.Selector,
		Label:    StringPtr(request.Label),
		Action:   request.Action,
		Seq:      float64(request.Seq),
	}))
	if err != nil {
		slog.Debug("browser highlight failed", "err", err)
		return map[string]any{"skipped": "error"}, nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return json.RawMessage(raw), nil
	}
	return value, nil
}

// ClearHighlight 对应 browser-highlight 的 buildClearScript 用法。
func (s *Service) ClearHighlight() error {
	host := s.hostOrNil()
	if host == nil {
		return ErrViewNotFound
	}
	return host.ExecJavaScriptOnly(MainHostID, BuildClearScript())
}

// EngineEnv 返回要注入给 python 引擎的浏览器相关环境变量。
//
// 对应 main.cjs:469-502 的 browserEngineEnv()。2b 的 engine env 组装已经完成，
// 这组变量目前没有接线点，所以这里是显式的交接项（见 gaps.md G6 结论）。
func (s *Service) EngineEnv() map[string]string {
	env := map[string]string{}
	if url, token, err := s.EnsureHighlightServer(); err == nil {
		env["CHIRON_BROWSER_HIGHLIGHT_URL"] = url
		env["CHIRON_BROWSER_HIGHLIGHT_TOKEN"] = token
	} else if err != nil {
		slog.Warn("browser highlight server unavailable", "err", err)
	}
	if endpoint := s.CDPEndpoint(); endpoint != "" {
		env["CHIRON_BROWSER_CDP_URL"] = endpoint
	}
	return env
}

// CDPEndpoint 返回本轮发现的 CDP 端点（没有就返回空串）。
//
// 需要 main.go 把 AdditionalBrowserArgs 打开（见 CDPHandoff），否则永远为空。
func (s *Service) CDPEndpoint() string {
	s.mu.Lock()
	if s.cdpEndpoint != "" {
		endpoint := s.cdpEndpoint
		s.mu.Unlock()
		return endpoint
	}
	timeout := s.cdpLookupTimeout
	validate := s.cdpValidate
	s.mu.Unlock()
	if timeout <= 0 {
		timeout = cdpEndpointTimeout
	}
	if validate == nil {
		validate = ProbeCDPEndpoint
	}

	endpoint := DiscoverCDPEndpoint(CDPSearchRoots(), timeout, validate)
	if endpoint != "" {
		s.mu.Lock()
		s.cdpEndpoint = endpoint
		s.mu.Unlock()
	}
	return endpoint
}

// DeviceName 供 2d 的 device-fs 客户端识别这组的能力边界。
func (s *Service) DeviceName() string { return "ChironBrowserView" }

// ---- 给相邻组的接线点 ----

// BrowserOps 返回 handleBrowserOp 的 Go 等价物，供 2d 的 device-fs 客户端在
// `op == 'browser'` 时调用（device-fs.cjs:851-854）。
func (s *Service) BrowserOps() *BrowserOps {
	return &BrowserOps{
		GetView: func() Viewport {
			host := s.hostOrNil()
			if host == nil {
				return nil
			}
			return host.View(MainHostID)
		},
		Policy: func() string {
			host := s.hostOrNil()
			if host == nil {
				return defaultNetworkPolicy
			}
			return host.NetworkPolicy(MainHostID)
		},
	}
}

// NewBrowserOps 是不持有 Service 的版本，给 2d 单独接线用。
func NewBrowserOps(getView func() Viewport, policy func() string) *BrowserOps {
	return &BrowserOps{GetView: getView, Policy: policy}
}

// ChannelBinding 描述一条 channel 与 Go 方法面的对应关系（供 P3 的 shim 逐条对齐）。
type ChannelBinding struct {
	Channel   string `json:"channel"`
	GoMethod  string `json:"goMethod"`
	Direction string `json:"direction"`
	Note      string `json:"note,omitempty"`
}

// ChannelMap 返回 2e 组 6 条 channel 的对照表。
func (s *Service) ChannelMap() []ChannelBinding { return channelBindings }

var channelBindings = []ChannelBinding{
	{Channel: channelBrowserViewAttach, GoMethod: "BrowserViewAttach", Direction: "invoke",
		Note: "子视图用 Win32 重挂实现（G5）；webContentsId 变成窗口 id（G7）"},
	{Channel: channelBrowserViewSetBounds, GoMethod: "BrowserViewSetBounds", Direction: "invoke"},
	{Channel: channelBrowserViewSetVisible, GoMethod: "BrowserViewSetVisible", Direction: "invoke",
		Note: "主窗口最小化时不显示（沿用 shouldShowView）"},
	{Channel: channelBrowserViewNetworkPolicy, GoMethod: "BrowserViewSetNetworkPolicy", Direction: "invoke",
		Note: "降级：无请求拦截（G8），只在顶层导航执法"},
	{Channel: channelBrowserViewDetach, GoMethod: "BrowserViewDetach", Direction: "invoke"},
	{Channel: channelBrowserViewStatus, GoMethod: "BrowserViewStatus", Direction: "invoke"},
}
