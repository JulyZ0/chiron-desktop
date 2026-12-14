package window

// 窗口生命周期：frontend-vue/electron/main.cjs 里窗口相关部分的 Go 对等实现。
// 覆盖：创建（尺寸/标题栏模式/落屏）、关闭（收进托盘）、单实例、重启、应用信息。
//
// 只取窗口生命周期相关段落，main.cjs 的本地栈（741-1200）、安全（2440-2800）、
// 设备与浏览器视图（460-640）分别属于 2b/2c/2d/2e，这里不碰。

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/JulyZ0/chiron-desktop/internal/config/brand"
	versioninfo "github.com/JulyZ0/chiron-desktop/internal/version"
)

const (
	// mainWindowName 与 P1 的 cmd/chiron-desktop/window.go:34 一致：按名字找主窗口。
	mainWindowName = "main"

	// appUniqueID 抄自 main.cjs:355 的 APP_ID（Windows 的 AppUserModelId 同源）。
	appUniqueID = "com.chiron.agent"

	// titleBarArgPrefix 抄自 shared.cjs:58；preload.cjs:31-33 用它决定 titleBar.mode。
	titleBarArgPrefix = "--chiron-titlebar="
	// titleBarEnv 是本实现额外提供的等价入口：wails3 dev 下传 argv 不方便。
	titleBarEnv = "CHIRON_TITLEBAR"
	// nativeTitleBarEnv 是「回退到系统标题栏」的单向逃生阀。
	//
	// 为什么要它：自绘标题栏只在主窗口的 Windows/Linux 上默认开启，一旦某个环境里
	// frameless 表现异常（显卡驱动/远程桌面下 WM_NCCALCSIZE 被吞、WebView2 运行时
	// 老到画不出自绘顶栏），用户没有任何窗口内的入口把系统标题栏叫回来 —— 窗口既
	// 拖不动也关不掉。设 CHIRON_NATIVE_TITLEBAR=1 起进程即可拿回原生标题栏。
	// 它是单向的：只用来「退回 native」，不参与开启自绘（开启用 --chiron-titlebar=custom
	// 或 CHIRON_TITLEBAR=custom）。
	nativeTitleBarEnv = "CHIRON_NATIVE_TITLEBAR"

	// 尺寸常量抄自 main.cjs:1631-1641（fallback 1440×900 / min 960×640），
	// 与 window-state.cjs placement() 的钳制上下界一致。
	defaultWindowWidth  = 1440
	defaultWindowHeight = 900
	minWindowWidth      = 960
	minWindowHeight     = 640

	// 背景色抄自 main.cjs:105 的 WINDOW_BACKGROUND = '#161616'（拆成 RGB 通道，避免
	// uint8 溢出的移位掩码问题）。
	windowBackgroundRed   = 0x16
	windowBackgroundGreen = 0x16
	windowBackgroundBlue  = 0x16

	// userDataDirName 抄自 shared.cjs:3 USER_DATA_DIR_NAME：Electron 的 userData 目录。
	userDataDirName = brand.PlatformUserDataDirName

	// relaunchEnv 标记「本进程是被重启拉起来的」，用于单实例锁的让位等待。
	relaunchEnv = "CHIRON_RELAUNCH"
	// relaunchDelay 是重启后让旧进程释放单实例互斥量的等待时间。
	relaunchDelay = 1500 * time.Millisecond

	configFileName = "config.json"
	trayHintKey    = "trayHintShown"
)

// TitleBarMode 对应 preload.cjs:31-33 的三值，取值与 Electron 逐字一致。
type TitleBarMode string

const (
	// TitleBarNative 用系统标题栏（Electron: frame 默认）。
	TitleBarNative TitleBarMode = "native"
	// TitleBarCustom 自绘标题栏（Electron: frame:false）。
	TitleBarCustom TitleBarMode = "custom"
	// TitleBarInset 隐藏式标题栏（Electron: titleBarStyle:'hiddenInset'，仅 macOS 有意义）。
	TitleBarInset TitleBarMode = "inset"
)

// parseTitleBarMode 对应 preload.cjs:33：只认 custom/inset，其余落到 native。
func parseTitleBarMode(raw string) TitleBarMode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(TitleBarCustom):
		return TitleBarCustom
	case string(TitleBarInset):
		return TitleBarInset
	default:
		return TitleBarNative
	}
}

// titleBarModeFromArgs 从 argv 里取 --chiron-titlebar= 的值。
func titleBarModeFromArgs(argv []string) (TitleBarMode, bool) {
	for _, arg := range argv {
		if strings.HasPrefix(arg, titleBarArgPrefix) {
			return parseTitleBarMode(strings.TrimPrefix(arg, titleBarArgPrefix)), true
		}
	}
	return TitleBarNative, false
}

// resolveTitleBarMode 复刻 main.cjs:1613-1622 + preload.cjs:31-33：
// 显式参数 > 环境变量 > 逃生阀 > 平台推导（非 darwin 的主窗口自绘，其余窗口用系统标题栏）。
//
// 优先级的理由：argv 与 CHIRON_TITLEBAR 是「明确表态」，可以被 Wails 的
// frameless 拖拽链路完全接住；CHIRON_NATIVE_TITLEBAR 是「出事了，退回原生」的单向
// 开关，排在明确表态之后、平台默认之前 —— 这样它既能救场，又不会悄悄覆盖
// --chiron-titlebar=custom。
func resolveTitleBarMode(argv []string, isMainWindow bool) TitleBarMode {
	if mode, ok := titleBarModeFromArgs(argv); ok {
		return mode
	}
	if raw := strings.TrimSpace(os.Getenv(titleBarEnv)); raw != "" {
		return parseTitleBarMode(raw)
	}
	if titleBarFallbackToNative() {
		return TitleBarNative
	}
	if isMainWindow && runtime.GOOS != "darwin" {
		// P3 落地后翻回 custom：Wails v3 的 frameless 窗口自带「JS 侧 --wails-draggable
		// 触发原生 HTCAPTION 拖动」与 WS_THICKFRAME 边缘缩放（见
		// pkg/application/webview_window_windows.go 的 resizeBorderHitTest），
		// 自绘顶栏才真正可拖、可缩放。darwin 上仍用系统标题栏：那里的窗口按钮与
		// 交通灯布局由 AppKit 管，自绘会丢掉 fullscreen/绿色按钮的语义。
		return TitleBarCustom
	}
	return TitleBarNative
}

// titleBarFallbackToNative 读 CHIRON_NATIVE_TITLEBAR 逃生阀。
//
// 取值宽松（1/true/yes/on，大小写与空白不敏感），因为它要能在批处理、快捷方式
// 参数、cmd 里手敲都生效；别的值一律视为「没设」，避免 CHIRON_NATIVE_TITLEBAR=0
// 这种写法意外把自绘打开。
func titleBarFallbackToNative() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(nativeTitleBarEnv))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// EffectiveTitleBarMode 返回主窗口实际使用的标题栏模式（字符串形式）。
//
// bridge 的注入脚本要镜像这个值：前端据此决定画不画自绘标题栏。两边不同源会出现
// 「前端画了一套标题栏、窗口又有系统边框」的双标题栏。
func EffectiveTitleBarMode() string {
	return string(resolveTitleBarMode(os.Args, true))
}

// userDataDir 对齐 Electron 的 app.getPath('userData')：
// main.cjs:2260 setPath('userData', resolvedUserData)，shared.cjs:24-38 决定目录名。
func userDataDir() string {
	if override := strings.TrimSpace(os.Getenv("CHIRON_DESKTOP_USER_DATA")); override != "" {
		return override
	}
	name := normalizeUserDataDirName(os.Getenv("CHIRON_DESKTOP_USER_DATA_DIR_NAME"))
	if name == "" {
		name = userDataDirName
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, name)
}

// normalizeUserDataDirName 对应 shared.cjs:7-12：拒绝空、`.`、`..` 和含分隔符的值。
func normalizeUserDataDirName(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" || value == "." || value == ".." {
		return ""
	}
	if strings.ContainsAny(value, `/\`) {
		return ""
	}
	return value
}

// configJSONPath 是 config.cjs:71-73 的 configPath()：<userData>/config.json。
func configJSONPath() string {
	dir := userDataDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, configFileName)
}

// readConfigObject 读 config.json。读不到/坏掉时返回空 map（config.cjs:75-83 的语义）。
func readConfigObject() map[string]any {
	file := configJSONPath()
	if file == "" {
		return map[string]any{}
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return map[string]any{}
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil || data == nil {
		return map[string]any{}
	}
	return data
}

// writeConfigObject 写 config.json，格式与 config.cjs:87-91 一致（2 空格缩进）。
func writeConfigObject(data map[string]any) error {
	file := configJSONPath()
	if file == "" {
		return fmt.Errorf("no-config-file")
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(file, payload, 0o644)
}

// workAreas 返回所有屏的 workArea 与主屏 workArea（Electron: screen.getAllDisplays /
// screen.getPrimaryDisplay）。
func workAreas() ([]screenArea, *screenArea) {
	app := application.Get()
	if app == nil || app.Screen == nil {
		return nil, nil
	}
	screens := app.Screen.GetAll()
	areas := make([]screenArea, 0, len(screens))
	for _, screen := range screens {
		if screen == nil {
			continue
		}
		areas = append(areas, toScreenArea(screen.WorkArea))
	}
	var primary *screenArea
	if screen := app.Screen.GetPrimary(); screen != nil {
		area := toScreenArea(screen.WorkArea)
		primary = &area
	}
	return areas, primary
}

func toScreenArea(rect application.Rect) screenArea {
	return screenArea{X: rect.X, Y: rect.Y, Width: rect.Width, Height: rect.Height}
}

// restorePlacement 复刻 main.cjs:1625-1634：读盘状态 + 落屏钳制。
func restorePlacement() placementResult {
	areas, primary := workAreas()
	return placement(
		loadState(stateFile(userDataDir())),
		areas,
		primary,
		screenArea{Width: defaultWindowWidth, Height: defaultWindowHeight},
		minWindowWidth,
		minWindowHeight,
	)
}

// MainWindowOptions 是主窗口的落点，供聚合入口（cmd/chiron-desktop）替换 P1 的
// mainWindowOptions()。它把三件事一次做完：尺寸常量、标题栏模式、上次的落屏位置
// （位置只有在创建窗口时给才不闪一下，Wails 的 SetPosition 要求窗口已存在）。
func MainWindowOptions() application.WebviewWindowOptions {
	place := restorePlacement()
	mode := resolveTitleBarMode(os.Args[1:], true)
	options := application.WebviewWindowOptions{
		Name:             mainWindowName,
		Title:            "Chiron",
		Width:            place.Width,
		Height:           place.Height,
		MinWidth:         minWindowWidth,
		MinHeight:        minWindowHeight,
		InitialPosition:  application.WindowCentered,
		BackgroundColour: application.NewRGB(windowBackgroundRed, windowBackgroundGreen, windowBackgroundBlue),
		Frameless:        mode == TitleBarCustom,
	}
	if options.Frameless {
		// 自绘标题栏时不要系统菜单栏：Wails 在 Frameless 下本来就不挂原生菜单
		// （webview_window_windows.go:562 的 `!options.Frameless && !DisableMenu`），
		// 这里显式写出来，让「菜单只由前端画」这件事在选项里可读。
		//
		// 反过来保留默认的 DisableFramelessWindowDecorations=false：留下 Aero 阴影
		// 与 Win11 圆角，frameless 才不会变成一块贴着屏幕的直角色块。
		options.Windows.DisableMenu = true
	}
	if place.Width <= 0 {
		options.Width = defaultWindowWidth
	}
	if place.Height <= 0 {
		options.Height = defaultWindowHeight
	}
	if place.HasPosition {
		options.X, options.Y = place.X, place.Y
		options.InitialPosition = application.WindowXY
	}
	if place.Maximized {
		options.StartState = application.WindowStateMaximised
	}
	return options
}

// applyRestoredGeometry 在主窗口已经拿到原生句柄后补齐还原态。
//
// 尺寸与最大化走 Wails 的选项写入（在 Run 之前就是改 options，不会闪），位置只有
// 窗口存在后能设，因此等到 impl 就绪再设一次。若聚合入口用了 MainWindowOptions()
// 位置已经在创建时给过，这一句是幂等的。
func (s *Service) applyRestoredGeometry(win application.Window) {
	place := restorePlacement()
	if place.Width > 0 && place.Height > 0 {
		win.SetSize(place.Width, place.Height)
	}
	if place.Maximized {
		win.Maximise()
	}
	if place.HasPosition {
		go applyPositionWhenReady(win, place.X, place.Y)
	}
}

// applyPositionWhenReady 轮询到原生窗口就绪（Width>0）再落位置，最多 5 秒。
// Wails 没有「窗口已创建」的公开回调，Run 之前 SetPosition 会被静默丢弃。
func applyPositionWhenReady(win application.Window, x, y int) {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if win.Width() > 0 {
			win.SetPosition(x, y)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	slog.Warn("窗口就绪超时，跳过位置还原", "x", x, "y", y)
}

// attachClosePolicy 复刻 main.cjs:1683-1691 的 close 处理：
// 有托盘就把窗口收进托盘（首次给一次提示），退出中则放行。
func (s *Service) attachClosePolicy(win application.Window) {
	win.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if s.quitting.Load() {
			s.flushState()
			return
		}
		if !s.hasTray() && shouldQuitOnAllWindowsClosed(runtime.GOOS, s.startupComplete.Load(), int(s.holdingWindows.Load())) {
			s.flushState()
			return
		}
		event.Cancel()
		s.flushState()
		win.Hide()
		if s.hasTray() {
			s.showTrayHintOnce()
			slog.Info("主窗口已收进托盘；本地后端与 Agent 继续运行")
		}
	})
}

// shouldQuitOnAllWindowsClosed 是 shared.cjs:78-83 的逐行移植。
func shouldQuitOnAllWindowsClosed(platform string, startupComplete bool, holdingWindows int) bool {
	if platform == "darwin" {
		return false
	}
	if !startupComplete {
		return false
	}
	if holdingWindows > 0 {
		return false
	}
	return true
}

// secondInstanceAction 是「第二个实例到达时做什么」的三种结论。
type secondInstanceAction int

const (
	// secondInstanceIgnore：正在退出，不要再抢窗口。
	secondInstanceIgnore secondInstanceAction = iota
	// secondInstanceShow：主窗口还在，还原+置前（main.cjs:2288-2290）。
	secondInstanceShow
	// secondInstanceRecreate：主窗口已不在，需要重建（main.cjs:3125-3127 的 activate 语义）。
	secondInstanceRecreate
)

// secondInstancePlan 把 main.cjs 的单实例行为抽成可测的判定。
func secondInstancePlan(hasMainWindow bool, quitting bool) secondInstanceAction {
	if quitting {
		return secondInstanceIgnore
	}
	if hasMainWindow {
		return secondInstanceShow
	}
	return secondInstanceRecreate
}

// relaunchWait 返回本进程在拿单实例锁前要等待的时长。
//
// Electron 的 app.relaunch 由 Electron 自己处理「旧进程还在退出」的时序；Wails 的单实例
// 是 CreateMutex，新进程抢在旧进程退出前启动会直接走 alreadyRunning 分支并退出。
// 因此重启拉起的子进程先等一会再进 application.New()。
func relaunchWait(env map[string]string) time.Duration {
	if strings.TrimSpace(env[relaunchEnv]) == "1" {
		return relaunchDelay
	}
	return 0
}

// SingleInstance 返回 Wails 的单实例选项，供聚合入口写进 application.Options：
//
//	SingleInstance: window.SingleInstance(),
//
// 对应 main.cjs:2284-2290 的 requestSingleInstanceLock + second-instance → showMainWindow。
func SingleInstance() *application.SingleInstanceOptions {
	if wait := relaunchWait(envMap(os.Environ())); wait > 0 {
		time.Sleep(wait)
	}
	return &application.SingleInstanceOptions{
		UniqueID: appUniqueID,
		// Electron 里抢不到锁的第二个实例直接 app.quit()，退出码 0。
		ExitCode: 0,
		OnSecondInstanceLaunch: func(application.SecondInstanceData) {
			showMainWindowFromSecondInstance()
		},
	}
}

// showMainWindowFromSecondInstance 在单实例回调里执行：此时应用已就绪，按名字找窗口。
func showMainWindowFromSecondInstance() {
	app := application.Get()
	if app == nil {
		return
	}
	win, ok := app.Window.GetByName(mainWindowName)
	switch secondInstancePlan(ok, false) {
	case secondInstanceShow:
		win.Restore()
		win.Show()
		win.Focus()
	case secondInstanceRecreate:
		slog.Warn("第二个实例到达，但主窗口已不存在；本实现不重建窗口，交由托盘恢复")
	case secondInstanceIgnore:
	}
}

// envMap 把 os.Environ() 摊平成 map，便于判定逻辑单测。
func envMap(environ []string) map[string]string {
	out := make(map[string]string, len(environ))
	for _, entry := range environ {
		key, value, found := strings.Cut(entry, "=")
		if !found {
			continue
		}
		out[key] = value
	}
	return out
}

// appVersion 优先取环境变量（assets.go 注入的 CHIRON_DESKTOP_VERSION 与它同源），
// 其余交给 version 包：注入值 > 构建信息 > dev。
//
// 早先这里直接用 info.Main.Version，未注入时会拿到 Go 的 VCS 伪版本
// （v0.0.0-20261214011911-b9cf6bf46c58+dirty）——既不可读，也无法用来比较更新。
func appVersion() string {
	if envVersion := strings.TrimSpace(os.Getenv("CHIRON_DESKTOP_VERSION")); envVersion != "" {
		return envVersion
	}
	return versioninfo.Current()
}

// AppInfo 对应 main.cjs:3072-3080 的返回值。字段名不能改（前端读 version/packaged）。
type AppInfo struct {
	Version string `json:"version"`
	// Electron 字段在 Wails 下没有对应版本号，保留空串让前端读到的是「不是 Electron」。
	Electron string `json:"electron"`
	// Chrome 字段同理：WebView2 版本要在运行时问浏览器，壳层拿不到稳定值。
	Chrome string `json:"chrome"`
	// Packaged 用「有没有 dev server」近似 app.isPackaged（P1 的 dev 判据同源）。
	Packaged bool `json:"packaged"`
}

// OpenSetupResult 对应 main.cjs:2444-2448 的返回。
type OpenSetupResult struct {
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
}

// restartCommand 复刻 main.cjs:1341-1353：重启自己。
//
// 与 Electron 的差异只有一处：app.relaunch() 由 Electron 处理旧进程退出时序，
// 这里给子进程带 CHIRON_RELAUNCH=1，让它在拿单实例锁前等旧进程释放。
func (s *Service) restartNow() {
	executable, err := os.Executable()
	if err != nil {
		slog.Error("重启失败：拿不到可执行文件路径", "err", err)
		return
	}
	// #nosec G702 —— 参数是本进程自己的 argv，用于重启自身，不来自外部输入。
	cmd := exec.Command(executable, os.Args[1:]...)
	cmd.Dir = mustGetwd()
	cmd.Env = append(os.Environ(), relaunchEnv+"=1")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	if err := cmd.Start(); err != nil {
		slog.Error("重启失败：拉起新进程出错", "err", err)
		return
	}
	slog.Info("已拉起新进程，准备退出", "pid", cmd.Process.Pid)
	s.quitting.Store(true)
	if app := application.Get(); app != nil {
		app.Quit()
	}
}

func mustGetwd() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	return dir
}
