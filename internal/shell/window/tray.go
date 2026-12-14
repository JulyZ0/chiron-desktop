package window

// 托盘：frontend-vue/electron/tray-badge.cjs(19 行) + main.cjs:289-349 的托盘装配。
//
// 图标直接内嵌 frontend-vue/electron/resources/icon-32.png 的副本（原本由
// main.cjs:313 从 resources 目录读，Wails 没有 resourcesPath 概念，内嵌即可）。

import (
	_ "embed"
	"log/slog"
	"math"
	"runtime"
	"strconv"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// trayIcon 是 icon-32.png 的副本（1450 字节），与 Electron 用的是同一张图。
//
//go:embed assets/tray-icon-32.png
var trayIcon []byte

// trayTooltipBase 抄自 tray-badge.cjs:9 的默认 base。
const trayTooltipBase = "Chiron"

// normalizeUnread 对应 tray-badge.cjs:3-7：非有限值/非正数归 0，上限 999，向下取整。
func normalizeUnread(value float64) int {
	if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
		return 0
	}
	return int(math.Min(999, math.Floor(value)))
}

// trayTooltip 对应 tray-badge.cjs:9-12。
func trayTooltip(count int, base string) string {
	if base == "" {
		base = trayTooltipBase
	}
	n := normalizeUnread(float64(count))
	if n > 0 {
		return base + " · " + strconv.Itoa(n) + " 条未读通知"
	}
	return base
}

// showWindowLabel 对应 tray-badge.cjs:14-17。
func showWindowLabel(count int) string {
	n := normalizeUnread(float64(count))
	if n > 0 {
		return "显示主窗口（" + strconv.Itoa(n) + " 条未读）"
	}
	return "显示主窗口"
}

// startTray 对应 main.cjs:311-324 的 createTray()：只在 Windows 建托盘。
//
// Electron 在图标缺失时直接不建托盘；这里图标是内嵌资源，但仍保留一次判空。
// 注意：托盘句柄先建后登记，不能在持锁时调 buildTrayMenu（它会再取 trayMu）。
func (s *Service) startTray() {
	if runtime.GOOS != "windows" {
		return
	}
	if len(trayIcon) == 0 || s.app == nil {
		slog.Warn("托盘图标不可用，跳过托盘")
		return
	}

	s.trayMu.Lock()
	exists := s.tray != nil
	s.trayMu.Unlock()
	if exists {
		return
	}

	tray := s.app.SystemTray.New()
	tray.SetIcon(trayIcon)
	tray.SetTooltip(trayTooltip(s.trayUnreadCount(), trayTooltipBase))
	tray.OnClick(func() { s.showMainWindow() })
	tray.OnDoubleClick(func() { s.showMainWindow() })
	tray.SetMenu(s.buildTrayMenu())

	s.trayMu.Lock()
	if s.tray == nil {
		s.tray = tray
	}
	s.trayMu.Unlock()
}

// buildTrayMenu 对应 main.cjs:289-309。
func (s *Service) buildTrayMenu() *application.Menu {
	menu := s.app.NewMenu()

	show := menu.Add(showWindowLabel(s.trayUnreadCount()))
	show.OnClick(func(*application.Context) { s.showMainWindow() })

	quickAsk := menu.Add("快速提问")
	// Electron 用 accelerator 显示快捷键；Wails 的菜单加速键同样要翻译成它的写法。
	if accelerator, ok := wailsAccelerator(s.shortcutState().Binding); ok && accelerator != "" {
		quickAsk.SetAccelerator(accelerator)
	}
	quickAsk.OnClick(func(*application.Context) {
		if !s.showQuickAskWindow() {
			s.showMainWindow()
		}
	})

	menu.AddSeparator()

	quit := menu.Add("退出 Chiron")
	quit.OnClick(func(*application.Context) { s.quitApp() })

	return menu
}

// refreshTray 对应 main.cjs:2586-2587：托盘 tooltip 与菜单一起刷新。
func (s *Service) refreshTray() {
	s.trayMu.Lock()
	tray := s.tray
	count := s.trayUnread
	s.trayMu.Unlock()
	if tray == nil {
		return
	}
	tray.SetTooltip(trayTooltip(count, trayTooltipBase))
	tray.SetMenu(s.buildTrayMenu())
}

func (s *Service) hasTray() bool {
	s.trayMu.Lock()
	defer s.trayMu.Unlock()
	return s.tray != nil
}

func (s *Service) trayUnreadCount() int {
	s.trayMu.Lock()
	defer s.trayMu.Unlock()
	return s.trayUnread
}

// showTrayHintOnce 对应 main.cjs:326-339 的 showTrayHintOnce()：首次收进托盘给一次提示，
// 并在 config.json 里记 trayHintShown。
//
// Electron 用 tray.displayBalloon；Wails 的托盘没有气泡 API，这里改走原生通知（见 notify）。
func (s *Service) showTrayHintOnce() {
	s.trayMu.Lock()
	shown := s.trayHintShown
	s.trayMu.Unlock()
	if shown {
		return
	}
	s.trayMu.Lock()
	s.trayHintShown = true
	s.trayMu.Unlock()

	notifyNative(
		"Chiron 仍在后台运行",
		"窗口已收进托盘，Agent 会继续运行。要彻底退出，请右键托盘图标选择「退出 Chiron」。",
	)

	config := readConfigObject()
	if _, exists := config[trayHintKey]; exists {
		return
	}
	config[trayHintKey] = true
	if err := writeConfigObject(config); err != nil {
		slog.Warn("记录托盘提示标记失败", "err", err)
	}
}

// trayHintAlreadyShown 让进程重启后不重复提示（config.cjs 里 trayHintShown 的读法）。
func trayHintAlreadyShown() bool {
	config := readConfigObject()
	flag, ok := config[trayHintKey].(bool)
	return ok && flag
}

// quitApp 对应 main.cjs:302-306：托盘「退出 Chiron」= 置退出标记 + app.Quit()。
//
// Quit 必须**异步**派发：托盘菜单回调跑在 Wails 的事件循环线程上，直接调用
// Quit 会在同一条线程里重入退出流程，实测表现是"点了没有任何反应"。
// 放到 goroutine 里回调先返回，退出流程才能推进；quitting 标记在此之前已置位，
// 所以窗口关闭钩子不会再把窗口收进托盘。
func (s *Service) quitApp() {
	s.quitting.Store(true)
	if s.app == nil {
		slog.Warn("托盘退出：application 未初始化，无法推进退出流程")
		return
	}
	go s.app.Quit()
}

// shortcutState 供托盘菜单与日志使用，避免重复加锁逻辑。
func (s *Service) shortcutState() ShortcutState {
	s.shortcutMu.Lock()
	manager := s.shortcut
	s.shortcutMu.Unlock()
	if manager == nil {
		return ShortcutState{Status: "disabled"}
	}
	return manager.read()
}
