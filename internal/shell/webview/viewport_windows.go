//go:build windows

package webview

// Windows 视图后端：用「独立 Wails 窗口 + Win32 重挂为子窗口」替代 WebContentsView。
//
// Wails v3.1.0 没有子视图 API（pkg/application 里只有 CreateWindowEx 建顶层窗口，
// 没有 WS_CHILD 分支，也没有 SetParent / AddChildView 之类入口），因此只能：
//
//	1. 用 app.Window.NewWithOptions 建一个无边框、不进任务栏的普通窗口；
//	2. SetParent(viewHWND, mainHWND) + GWL_STYLE |= WS_CHILD，把它变成主窗口的真子窗口；
//	3. 用 MoveWindow 按客户区坐标摆放。
//
// 实测证据（_probe/PROBE_VISUAL=1，见 gaps.md G5）：重挂后远端页面真的画在主窗口客户区里、
// 被主窗口裁剪、随主窗口移动，主窗口自身渲染不受影响，Hide/Show 仍然有效，ExecJS 仍然可用。

import (
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"golang.org/x/sys/windows"
)

const (
	gwlStyle = uintptr(0xFFFFFFF0) // GWL_STYLE = -16
	wsChild  = 0x40000000
	wsPopup  = 0x80000000

	// defaultViewSize 是视图窗口的初始尺寸（attach 之前不可见，取 1x1 最小）。
	defaultViewSize = 1
)

var (
	user32             = windows.NewLazySystemDLL("user32.dll")
	procSetParent      = user32.NewProc("SetParent")
	procGetParent      = user32.NewProc("GetParent")
	procGetWindowLong  = user32.NewProc("GetWindowLongPtrW")
	procSetWindowLong  = user32.NewProc("SetWindowLongPtrW")
	procMoveWindow     = user32.NewProc("MoveWindow")
	procClientToScreen = user32.NewProc("ClientToScreen")
	procGetClientRect  = user32.NewProc("GetClientRect")
)

type pointT struct{ X, Y int32 }
type rectT struct{ Left, Top, Right, Bottom int32 }

func hwndOf(window application.Window) uintptr {
	if window == nil {
		return 0
	}
	return uintptr(window.NativeWindow())
}

// clientOrigin 返回窗口客户区左上角的屏幕坐标（物理像素）。
func clientOrigin(hwnd uintptr) ([2]int, bool) {
	var zero [2]int
	if hwnd == 0 {
		return zero, false
	}
	var client rectT
	if ok, _, _ := procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&client))); ok == 0 {
		return zero, false
	}
	var pt pointT
	_, _, _ = procClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
	return [2]int{int(pt.X), int(pt.Y)}, true
}

func windowStyle(hwnd uintptr) uintptr {
	value, _, _ := procGetWindowLong.Call(hwnd, gwlStyle)
	return value
}

type wailsViewport struct {
	deps   Deps
	hostID string
	name   string

	mu         sync.Mutex
	window     application.Window
	currentURL string
	attached   bool
	closed     bool
}

// newViewportFactory 返回平台工厂（Service 用它建 Host）。
func newViewportFactory(deps Deps) ViewportFactory {
	return func(hostID string) (Viewport, error) {
		if deps.Bridge == nil {
			return nil, errors.New("browser view requires a js bridge")
		}
		return &wailsViewport{
			deps:   deps,
			hostID: hostID,
			name:   ViewWindowName(hostID),
		}, nil
	}
}

func (v *wailsViewport) WindowID() uint {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.window == nil {
		return 0
	}
	return v.window.ID()
}

func (v *wailsViewport) CurrentURL() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.currentURL
}

// ensureWindow 建窗口并等哨兵握手。握手失败直接报错——静默继续只会得到「ExecJS 永不执行」。
func (v *wailsViewport) ensureWindow() (application.Window, error) {
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return nil, errors.New("browser view closed")
	}
	if v.window != nil {
		window := v.window
		v.mu.Unlock()
		return window, nil
	}
	v.mu.Unlock()

	app := v.deps.app()
	if app == nil {
		return nil, errors.New("no wails application")
	}

	opts := application.WebviewWindowOptions{
		Name:             v.name,
		Title:            "Chiron Browser View",
		Width:            defaultViewSize,
		Height:           defaultViewSize,
		Hidden:           true,
		Frameless:        true,
		DisableResize:    true,
		BackgroundType:   application.BackgroundTypeSolid,
		BackgroundColour: application.NewRGB(0xff, 0xff, 0xff),
		HTML:             v.deps.Bridge.SentinelHTML(v.name),
		Windows: application.WindowsWindow{
			HiddenOnTaskbar: true,
			DisableMenu:     true,
		},
	}
	window := app.Window.NewWithOptions(opts)
	if window == nil {
		return nil, errors.New("failed to create browser view window")
	}
	// 冗余快路径：窗口自己上报 runtime ready 时也能标记（OnCreate 那条路径见 Service）。
	window.OnWindowEvent(events.Common.WindowRuntimeReady, func(*application.WindowEvent) {
		v.deps.Bridge.MarkReady(v.name)
	})

	v.mu.Lock()
	v.window = window
	v.mu.Unlock()

	if err := v.deps.Bridge.AwaitReady(v.name, sentinelTimeout); err != nil {
		slog.Error("browser view sentinel handshake failed", "window", v.name, "err", err)
		v.Close()
		return nil, err
	}
	return window, nil
}

// Attach 把视图窗口重挂成主窗口的子窗口。
func (v *wailsViewport) Attach() error {
	window, err := v.ensureWindow()
	if err != nil {
		return err
	}
	main, ok := v.deps.app().Window.GetByName(v.deps.mainName())
	if !ok || main == nil {
		return errors.New("找不到可用于承载浏览器的窗口：main")
	}
	viewHWND := hwndOf(window)
	mainHWND := hwndOf(main)
	if viewHWND == 0 || mainHWND == 0 {
		return errors.New("browser view window has no native handle")
	}
	if parent, _, _ := procGetParent.Call(viewHWND); parent != mainHWND {
		_, _, _ = procSetParent.Call(viewHWND, mainHWND)
		style := windowStyle(viewHWND)
		_, _, _ = procSetWindowLong.Call(viewHWND, gwlStyle, style|wsChild&^wsPopup)
	}
	window.Show()
	v.mu.Lock()
	v.attached = true
	v.mu.Unlock()
	return nil
}

// Detach 把视图从主窗口摘下来（还原成隐藏的顶层窗口）。
func (v *wailsViewport) Detach() error {
	v.mu.Lock()
	window := v.window
	v.mu.Unlock()
	if window == nil {
		return nil
	}
	viewHWND := hwndOf(window)
	if viewHWND != 0 {
		_, _, _ = procSetParent.Call(viewHWND, 0)
		style := windowStyle(viewHWND)
		_, _, _ = procSetWindowLong.Call(viewHWND, gwlStyle, style&^wsChild|wsPopup)
	}
	window.Hide()
	v.mu.Lock()
	v.attached = false
	v.mu.Unlock()
	return nil
}

// SetBounds 按「相对主窗口客户区」的物理像素摆放。
//
// 关键细节（像素取证时踩到过）：子窗口的 MoveWindow 坐标**本身就是客户区相对**的，
// 再叠一次客户区屏幕原点就会整体偏移；而还没重挂时窗口是顶层窗口，坐标是屏幕绝对坐标。
// 两种状态分开算。
func (v *wailsViewport) SetBounds(bounds PhysicalRect) {
	v.mu.Lock()
	window := v.window
	attached := v.attached
	v.mu.Unlock()
	if window == nil {
		return
	}
	viewHWND := hwndOf(window)
	if viewHWND == 0 {
		return
	}
	x, y := bounds.X, bounds.Y
	if !attached {
		if origin, ok := clientOrigin(hwndOf(v.mainWindow())); ok {
			x += origin[0]
			y += origin[1]
		}
	}
	_, _, _ = procMoveWindow.Call(viewHWND, uintptr(x), uintptr(y),
		uintptr(maxInt(bounds.Width, 1)), uintptr(maxInt(bounds.Height, 1)), 1)
}

func (v *wailsViewport) mainWindow() application.Window {
	app := v.deps.app()
	if app == nil {
		return nil
	}
	main, ok := app.Window.GetByName(v.deps.mainName())
	if !ok {
		return nil
	}
	return main
}

// SetVisible 显隐视图（对 WS_CHILD 窗口同样有效，实测见 _probe/shot_1c_hidden.png）。
func (v *wailsViewport) SetVisible(visible bool) {
	v.mu.Lock()
	window := v.window
	v.mu.Unlock()
	if window == nil {
		return
	}
	if visible {
		window.Show()
		return
	}
	window.Hide()
}

// Navigate 导航并等导航完成事件。
func (v *wailsViewport) Navigate(rawURL string) error {
	if !IsAllowedNavigationURL(rawURL) {
		return fmt.Errorf("不允许导航到该地址：%s", truncate(rawURL, 120))
	}
	window, err := v.ensureWindow()
	if err != nil {
		return err
	}

	done := make(chan struct{}, 1)
	unhook := window.OnWindowEvent(events.Windows.WebViewNavigationCompleted, func(*application.WindowEvent) {
		select {
		case done <- struct{}{}:
		default:
		}
	})
	defer unhook()

	window.SetURL(rawURL)
	v.mu.Lock()
	v.currentURL = rawURL
	v.mu.Unlock()

	timer := time.NewTimer(navigationTimeout)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
		return fmt.Errorf("navigation timed out after %s: %s", navigationTimeout, truncate(rawURL, urlLogLimit))
	}
}

// ExecJS 只发不收。
func (v *wailsViewport) ExecJS(script string) error {
	v.mu.Lock()
	window := v.window
	closed := v.closed
	v.mu.Unlock()
	if closed {
		return errors.New("browser view closed")
	}
	if window == nil {
		return ErrViewNotFound
	}
	window.ExecJS(script)
	return nil
}

// Eval 执行 JS 并取回结果（G6：ExecJS 没有返回值，走 jsBridge）。
func (v *wailsViewport) Eval(script string) ([]byte, error) {
	window, err := v.ensureWindow()
	if err != nil {
		return nil, err
	}
	if !v.deps.Bridge.IsReady(v.name) {
		return nil, errors.New("browser view is not ready: sentinel handshake not completed")
	}
	return v.deps.Bridge.Eval(window, script, defaultEvalTimeout)
}

// Close 销毁窗口。
func (v *wailsViewport) Close() {
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return
	}
	v.closed = true
	window := v.window
	v.window = nil
	v.mu.Unlock()
	if window != nil {
		window.Close()
	}
	v.deps.Bridge.ResetReady(v.name)
}

func maxInt(value, floor int) int {
	if value < floor {
		return floor
	}
	return value
}
