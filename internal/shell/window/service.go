package window

// 2a 组的唯一对外结构体：窗口生命周期、托盘、全局快捷键、原生菜单/对话框、语音输入的
// Service 方法面（22 条 channel 逐条对应，见文件末尾的 channelBindings 表）。
//
// Service 绑定本身就是能力边界：ipc-guard.cjs 的字符串白名单（缺陷 A2）不迁，
// 因此 G11（senderFrame 身份 + 逐窗口能力表）不需要实现。

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// 通道名与 frontend-vue/electron/shared.cjs:60-66、main.cjs:168/353 逐字一致。
const (
	channelWindowMinimize       = "desktop:window-minimize"
	channelWindowToggleMaximize = "desktop:window-toggle-maximize"
	channelWindowClose          = "desktop:window-close"
	channelWindowGetState       = "desktop:window-get-state"
	channelWindowState          = "desktop:window-state"
	channelRestart              = "desktop:restart"
	channelOpenSetup            = "desktop:open-setup"
	channelAppInfo              = "desktop:get-app-info"
	channelCopyText             = "desktop:copy-text"
	channelPickDocument         = "desktop:pick-document"
	channelPickDirectory        = "desktop:pick-directory"
	channelTrayUnread           = "desktop:tray-unread"
	channelNotifyNative         = "desktop:notify-native"
	channelGetGlobalShortcuts   = "desktop:get-global-shortcuts"
	channelSetGlobalShortcut    = "desktop:set-global-shortcut"
	channelQuickAskSubmit       = "desktop:quick-ask-submit"
	channelQuickAskCancel       = "desktop:quick-ask-cancel"
	channelQuickAsk             = "desktop:quick-ask"
	channelQuickAskText         = "desktop:quick-ask-text"
	channelQuickAskReset        = "desktop:quick-ask-reset"
	channelVoiceStatus          = "desktop:voice-status"
	channelVoiceListen          = "desktop:voice-listen"
)

// Service 是 2a 组的 Service（02-shell.md 通用规则：每组只暴露一个 Service）。
type Service struct {
	app *application.App

	quitting        atomic.Bool
	startupComplete atomic.Bool
	holdingWindows  atomic.Int32

	stateMu sync.Mutex
	tracker *stateTracker

	trayMu        sync.Mutex
	tray          *application.SystemTray
	trayUnread    int
	trayHintShown bool

	shortcutMu sync.Mutex
	shortcut   *shortcutManager

	quickAskMu sync.Mutex
	quickAsk   *application.WebviewWindow

	readyOnce sync.Once
}

// New 返回一个未启动的 Service。
func New() *Service { return &Service{} }

// 接线契约：聚合入口（cmd/chiron-desktop/main.go）要用到的六个符号类型必须对得上，
// 任何签名漂移都会在这里编译失败，而不是等到 main.go 才发现。
var (
	_ application.ServiceStartup  = (*Service)(nil)
	_ application.ServiceShutdown = (*Service)(nil)
	_ application.ServiceName     = (*Service)(nil)

	_ func() []application.Service              = Services
	_ func() application.WebviewWindowOptions   = MainWindowOptions
	_ func() *application.SingleInstanceOptions = SingleInstance
)

// Services 是聚合入口的接线点：
//
//	Services: append([]application.Service{application.NewService(&api.Probe{})}, window.Services()...),
func Services() []application.Service {
	return []application.Service{application.NewService(New())}
}

// ServiceName 让 Wails 的启动/关闭日志能认出这组（services.go 的 getServiceName）。
func (s *Service) ServiceName() string { return "ChironWindow" }

// ServiceStartup 对应 main.cjs:2292 之后的主窗口装配段：托盘、快捷键、菜单、
// 窗口状态跟踪与关闭策略都在这里挂好。窗口的位置/尺寸还原要等原生窗口就绪，
// 因此延到 WindowRuntimeReady（见 onWindowReady）。
func (s *Service) ServiceStartup(_ context.Context, _ application.ServiceOptions) error {
	s.app = application.Get()
	if s.app == nil {
		slog.Warn("window service 启动时没有 application，跳过窗口装配")
		return nil
	}

	s.trayMu.Lock()
	s.trayHintShown = trayHintAlreadyShown()
	s.trayMu.Unlock()

	win, ok := s.mainWindowOrNil()
	if ok {
		s.attachClosePolicy(win)
		s.attachStateBroadcast(win)
		s.attachStateTracking(win)
		win.OnWindowEvent(events.Common.WindowRuntimeReady, func(*application.WindowEvent) {
			s.onWindowReady(win)
		})
		s.installApplicationMenu(win)
	} else {
		slog.Warn("启动时没找到名为 main 的窗口，窗口生命周期能力先挂空")
	}

	s.installShortcut()
	s.startTray()
	return nil
}

// ServiceShutdown 对应 main.cjs:3147-3158 的 before-quit 清理片段：
// 注销全部全局快捷键、标记退出、销毁托盘。
func (s *Service) ServiceShutdown() error {
	s.quitting.Store(true)
	s.flushState()

	s.shortcutMu.Lock()
	if s.shortcut != nil {
		s.shortcut.close()
		s.shortcut = nil
	}
	s.shortcutMu.Unlock()

	s.trayMu.Lock()
	if s.tray != nil {
		s.tray.Destroy()
		s.tray = nil
	}
	s.trayMu.Unlock()

	if s.app != nil && s.app.GlobalShortcut != nil {
		_ = s.app.GlobalShortcut.UnregisterAll()
	}
	return nil
}

// onWindowReady 在原生窗口 + 前端 runtime 都就绪后跑一次。
func (s *Service) onWindowReady(win application.Window) {
	s.readyOnce.Do(func() {
		s.startupComplete.Store(true)
		s.applyRestoredGeometry(win)
		win.HideMenuBar()
	})
}

// attachStateTracking 挂上窗口状态落盘（window-state.cjs 的 track）。
func (s *Service) attachStateTracking(win application.Window) {
	file := stateFile(userDataDir())
	if file == "" {
		slog.Warn("拿不到 userData 目录，窗口状态不会落盘")
		return
	}
	s.stateMu.Lock()
	s.tracker = newStateTracker(win, file)
	tracker := s.tracker
	s.stateMu.Unlock()
	tracker.attach()
}

// attachStateBroadcast 对应 main.cjs:665-673：七类窗口事件都把状态推给前端。
func (s *Service) attachStateBroadcast(win application.Window) {
	for _, eventType := range []events.WindowEventType{
		events.Common.WindowMaximise,
		events.Common.WindowUnMaximise,
		events.Common.WindowFullscreen,
		events.Common.WindowUnFullscreen,
		events.Common.WindowFocus,
		events.Common.WindowLostFocus,
		events.Common.WindowDidResize,
	} {
		win.OnWindowEvent(eventType, func(*application.WindowEvent) {
			win.EmitEvent(channelWindowState, windowStateOf(win))
		})
	}
}

func (s *Service) flushState() {
	s.stateMu.Lock()
	tracker := s.tracker
	s.stateMu.Unlock()
	if tracker != nil {
		tracker.flush()
	}
}

// WindowState 对应 main.cjs:657-663 的 windowStateOf 返回值，字段名不能改。
type WindowState struct {
	Maximized  bool `json:"maximized"`
	FullScreen bool `json:"fullScreen"`
	Focused    bool `json:"focused"`
}

func windowStateOf(win application.Window) WindowState {
	return WindowState{
		Maximized:  win.IsMaximised(),
		FullScreen: win.IsFullscreen(),
		Focused:    win.IsFocused(),
	}
}

func (s *Service) mainWindowOrNil() (application.Window, bool) {
	if s.app == nil {
		s.app = application.Get()
	}
	if s.app == nil {
		return nil, false
	}
	win, ok := s.app.Window.GetByName(mainWindowName)
	if !ok || win == nil {
		return nil, false
	}
	return win, true
}

func (s *Service) mainWindow() (application.Window, error) {
	win, ok := s.mainWindowOrNil()
	if !ok {
		return nil, errors.New("no-main-window")
	}
	return win, nil
}

// showMainWindow 对应 main.cjs:341-349：还原 + 显示 + 聚焦。
// 原实现在窗口被销毁时会重建窗口；这里窗口由聚合入口唯一创建，找不到就只记一条日志。
func (s *Service) showMainWindow() {
	win, ok := s.mainWindowOrNil()
	if !ok {
		slog.Warn("主窗口不可用，无法显示")
		return
	}
	win.Restore()
	win.Show()
	win.Focus()
}

// ---- 22 条 channel 的绑定方法面 ----

// Minimize 对应 desktop:window-minimize（main.cjs:707-710）。
func (s *Service) Minimize() bool {
	win, err := s.mainWindow()
	if err != nil {
		return false
	}
	win.Minimise()
	return true
}

// ToggleMaximize 对应 desktop:window-toggle-maximize（main.cjs:712-718）。
func (s *Service) ToggleMaximize() (WindowState, error) {
	win, err := s.mainWindow()
	if err != nil {
		return WindowState{}, err
	}
	state := windowStateOf(win)
	// Electron: if (!win.isMaximizable()) return 当前状态。Wails 没有 isMaximizable，
	// 用「是否可缩放」近似（aux 窗口 resizable:false 时不可最大化）。
	if !win.Resizable() {
		return state, nil
	}
	if win.IsMaximised() {
		win.UnMaximise()
	} else {
		win.Maximise()
	}
	return windowStateOf(win), nil
}

// CloseWindow 对应 desktop:window-close（main.cjs:720-723）。
// 真正的「收进托盘」在 attachClosePolicy 的钩子里判定，与原实现的 close 事件同构。
func (s *Service) CloseWindow() bool {
	win, err := s.mainWindow()
	if err != nil {
		return false
	}
	win.Close()
	return true
}

// GetWindowState 对应 desktop:window-get-state（main.cjs:725）。
func (s *Service) GetWindowState() (WindowState, error) {
	win, err := s.mainWindow()
	if err != nil {
		return WindowState{}, err
	}
	return windowStateOf(win), nil
}

// Restart 对应 desktop:restart（main.cjs:2789-2793 → restartNow）。
func (s *Service) Restart() bool {
	go s.restartNow()
	return true
}

// OpenSetup 对应 desktop:open-setup（main.cjs:2444-2448 → relaunchIntoSetup）。
//
// 原实现是销毁主窗口、以 forceSetup 重建，让同一个窗口加载 setup.html。Wails 下改成
// 开一个独立窗口加载同一个页面：主窗口与前端会话不被销毁，而 setup 页拿到的是同一套
// window.chironDesktop 绑定（P3 的 shim 已覆盖）。
//
// setup.html 现在住在 frontend-vue/public/，随 vite 构建进 dist，所以嵌入资源里有它。
func (s *Service) OpenSetup() OpenSetupResult {
	app := application.Get()
	if app == nil {
		return OpenSetupResult{OK: false, Reason: "app-not-ready"}
	}
	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:   "setup",
		Title:  "Chiron 设置",
		URL:    "/setup.html",
		Width:  760,
		Height: 680,
	})
	win.Show()
	return OpenSetupResult{OK: true}
}

// AppInfo 对应 desktop:get-app-info（main.cjs:3072-3080）。
func (s *Service) AppInfo() AppInfo {
	return AppInfo{
		Version: appVersion(),
		// Electron / Chrome 版本号在 Wails 下没有对应值，保留空串。
		Electron: "",
		Chrome:   "",
		Packaged: strings.TrimSpace(os.Getenv("FRONTEND_DEVSERVER_URL")) == "",
	}
}

// CopyText 对应 desktop:copy-text（main.cjs:2542-2554）。
func (s *Service) CopyText(text string) CopyTextResult { return s.copyText(text) }

// TrayUnreadPayload 对应 preload.cjs:82-85 的 {count}。
type TrayUnreadPayload struct {
	Count float64 `json:"count"`
}

// SetTrayUnread 对应 desktop:tray-unread（main.cjs:2580-2588）。
func (s *Service) SetTrayUnread(payload TrayUnreadPayload) {
	next := normalizeUnread(payload.Count)
	s.trayMu.Lock()
	current := s.trayUnread
	s.trayUnread = next
	s.trayMu.Unlock()
	if next == current {
		return
	}
	s.refreshTray()
}

// ShortcutPayload 对应 preload.cjs:53-56 的 {binding}。
type ShortcutPayload struct {
	Binding *string `json:"binding"`
}

// GetGlobalShortcuts 对应 desktop:get-global-shortcuts（main.cjs:2517-2520）。
func (s *Service) GetGlobalShortcuts() ShortcutState {
	if !quickAskShortcutSupported() {
		return ShortcutState{Status: "unsupported"}
	}
	s.shortcutMu.Lock()
	manager := s.shortcut
	s.shortcutMu.Unlock()
	if manager == nil {
		return ShortcutState{Status: "disabled"}
	}
	return manager.read()
}

// SetGlobalShortcut 对应 desktop:set-global-shortcut（main.cjs:2522-2540）。
func (s *Service) SetGlobalShortcut(payload ShortcutPayload) ShortcutState {
	if !quickAskShortcutSupported() {
		return ShortcutState{Status: "unsupported"}
	}
	if payload.Binding == nil {
		state := s.GetGlobalShortcuts()
		state.Error = "not-a-string"
		return state
	}
	s.installShortcut()
	s.shortcutMu.Lock()
	manager := s.shortcut
	s.shortcutMu.Unlock()
	if manager == nil {
		return s.GetGlobalShortcuts()
	}
	state := manager.apply(*payload.Binding, true)
	s.refreshTray()
	switch {
	case state.Status == "unavailable":
		slog.Warn("快捷提问快捷键被拒：已被其他程序占用", "binding", state.Binding)
	case state.Error != "":
		slog.Warn("快捷提问快捷键被拒", "binding", *payload.Binding, "error", state.Error)
	default:
		slog.Info("快捷提问快捷键已更新", "status", state.Status, "binding", state.Binding)
	}
	return state
}

// VoiceStatus 对应 desktop:voice-status（main.cjs:577-595）。
func (s *Service) VoiceStatus() VoiceStatusResult { return voiceStatus() }

// VoiceListen 对应 desktop:voice-listen（main.cjs:597-627）。
func (s *Service) VoiceListen(options VoiceListenOptions) VoiceListenResult {
	return voiceListen(options)
}

// quickAskShortcutSupported 抄自 main.cjs:246-247（win32 / darwin 才有全局快捷键）。
func quickAskShortcutSupported() bool {
	return runtime.GOOS == "windows" || runtime.GOOS == "darwin"
}

// installShortcut 对应 main.cjs:263-287 的 registerQuickAskShortcut。
func (s *Service) installShortcut() ShortcutState {
	if !quickAskShortcutSupported() {
		slog.Info("当前平台不支持全局快捷键，快捷提问已禁用")
		return ShortcutState{Status: "unsupported"}
	}
	s.shortcutMu.Lock()
	defer s.shortcutMu.Unlock()
	if s.shortcut != nil {
		return s.shortcut.read()
	}
	if s.app == nil {
		return ShortcutState{Status: "disabled"}
	}
	manager := newShortcutManager(s.app.GlobalShortcut, persistQuickAskBinding, s.triggerQuickAsk)
	s.shortcut = manager
	state := manager.start(readQuickAskBinding())
	switch {
	case state.Status == "unavailable":
		slog.Warn("快捷提问快捷键已被其他程序占用", "binding", state.Binding)
	case state.Status != "registered" && state.Status != "disabled":
		slog.Warn("快捷提问快捷键未注册", "binding", state.Binding, "error", state.Error, "status", state.Status)
	}
	return state
}

// readQuickAskBinding 对应 main.cjs:269-273：config.shortcuts.quickAsk 或默认绑定。
func readQuickAskBinding() string {
	data := readConfigObject()
	shortcuts, _ := data["shortcuts"].(map[string]any)
	if value, ok := shortcuts["quickAsk"].(string); ok {
		return value
	}
	return defaultBinding
}

// ChannelBinding 描述一条 Electron channel 与 Go 方法面的对应关系，供 P3 的 shim
// 逐条对齐（也是 22 条通道的机器可读台账）。
type ChannelBinding struct {
	Channel  string `json:"channel"`
	GoMethod string `json:"goMethod"`
	// Direction 为 "invoke"（前端调 Go）或 "event"（Go 推前端）。
	Direction string `json:"direction"`
	// Note 记录不迁或降级的原因。
	Note string `json:"note,omitempty"`
}

// ChannelMap 返回 2a 组 22 条 channel 与 Go 方法的对照表。
func (s *Service) ChannelMap() []ChannelBinding { return channelBindings }

// channelBindings 是 inventory-ipc.md 第 1 节 2a 行的落地台账。
var channelBindings = []ChannelBinding{
	{Channel: channelWindowMinimize, GoMethod: "Minimize", Direction: "invoke"},
	{Channel: channelWindowToggleMaximize, GoMethod: "ToggleMaximize", Direction: "invoke"},
	{Channel: channelWindowClose, GoMethod: "CloseWindow", Direction: "invoke"},
	{Channel: channelWindowGetState, GoMethod: "GetWindowState", Direction: "invoke"},
	{Channel: channelWindowState, GoMethod: "EmitEvent(desktop:window-state)", Direction: "event"},
	{Channel: channelRestart, GoMethod: "Restart", Direction: "invoke"},
	{Channel: channelOpenSetup, GoMethod: "OpenSetup", Direction: "invoke", Note: "降级：dist 里没有 setup.html"},
	{Channel: channelAppInfo, GoMethod: "AppInfo", Direction: "invoke"},
	{Channel: channelCopyText, GoMethod: "CopyText", Direction: "invoke"},
	{Channel: channelPickDocument, GoMethod: "PickDocument", Direction: "invoke"},
	{Channel: channelPickDirectory, GoMethod: "PickDirectory", Direction: "invoke"},
	{Channel: channelTrayUnread, GoMethod: "SetTrayUnread", Direction: "invoke"},
	{Channel: channelNotifyNative, GoMethod: "NotifyNative", Direction: "invoke", Note: "WinRT Toast，点击回调无等价物"},
	{Channel: channelGetGlobalShortcuts, GoMethod: "GetGlobalShortcuts", Direction: "invoke"},
	{Channel: channelSetGlobalShortcut, GoMethod: "SetGlobalShortcut", Direction: "invoke"},
	{Channel: channelQuickAskSubmit, GoMethod: "QuickAskSubmit", Direction: "invoke"},
	{Channel: channelQuickAskCancel, GoMethod: "QuickAskCancel", Direction: "invoke"},
	{Channel: channelQuickAsk, GoMethod: "EmitEvent(desktop:quick-ask)", Direction: "event"},
	{Channel: channelQuickAskText, GoMethod: "EmitEvent(desktop:quick-ask-text)", Direction: "event"},
	{Channel: channelQuickAskReset, GoMethod: "EmitEvent(desktop:quick-ask-reset)", Direction: "event"},
	{Channel: channelVoiceStatus, GoMethod: "VoiceStatus", Direction: "invoke"},
	{Channel: channelVoiceListen, GoMethod: "VoiceListen", Direction: "invoke"},
}
